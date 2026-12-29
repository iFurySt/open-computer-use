package main

// Window frames, stacking and activation on KDE Wayland. KWin has no D-Bus call that lists windows, but it runs
// scripts handed to its Scripting interface: a short script reads the workspace and sends it back with callDBus.

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"slices"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/jezek/xgb/xproto"
)

const (
	kwinDest      = "org.kde.KWin"
	kwinScripting = "org.kde.kwin.Scripting"
	kwinReplyName = "org.opencomputeruse.KWinReply"
	// kwinWait bounds a script's answer (measured 5 ms on Plasma 6.8).
	kwinWait = 2 * time.Second
)

// kwinWindow is one window of the workspace, in logical screen coordinates.
type kwinWindow struct {
	ID      string
	PID     int
	Title   string
	Active  bool
	Visible bool // on the current desktop, not minimized, not fully transparent
	Popup   bool // a menu, drop-down or tooltip
	// Frame takes in KWin's title bar, Client does not, and Buffer adds the shadow a client-side decorated window draws.
	Frame, Client, Buffer frame
}

// kwinDesktop is the workspace: windows bottom to top, and the frame of each screen.
type kwinDesktop struct {
	Windows []kwinWindow
	Screens []frame
}

const kwinReadScript = `
const rect = r => ({x: r.x, y: r.y, width: r.width, height: r.height});
const here = w => w.onAllDesktops || w.desktops.some(d => d.id === workspace.currentDesktop.id);
const now = w => w.activities.length === 0 || w.activities.includes(workspace.currentActivity);
reply(JSON.stringify({
	Windows: workspace.stackingOrder.map(w => ({
		ID: String(w.internalId), PID: w.pid, Title: w.caption, Active: w.active,
		Visible: !w.minimized && w.opacity > 0 && here(w) && now(w),
		Popup: w.popupWindow || w.tooltip,
		Frame: rect(w.frameGeometry), Client: rect(w.clientGeometry), Buffer: rect(w.bufferGeometry)})),
	Screens: workspace.screens.map(s => rect(s.geometry))}));
`

const kwinActivateScript = `
const w = workspace.stackingOrder.find(w => String(w.internalId) === %q);
if (w) { w.minimized = false; workspace.activeWindow = w; }
reply("");
`

type kwinReply chan string

func (r kwinReply) Reply(text string) *dbus.Error {
	select {
	case r <- text:
	default:
	}
	return nil
}

// runKWinScript runs body in KWin and returns what it passes to reply(). KWin reads a script from a file.
func runKWinScript(body string) (string, error) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return "", err
	}
	ctx, cancel := contextWithTimeout(kwinWait)
	defer cancel()
	var running bool
	if err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, kwinDest).Store(&running); err != nil {
		return "", err
	}
	if !running {
		return "", errors.New("KWin is not running")
	}

	name := portalToken()
	path := dbus.ObjectPath("/" + name)
	answer := make(kwinReply, 1)
	if err := conn.Export(answer, path, kwinReplyName); err != nil {
		return "", err
	}
	defer conn.Export(nil, path, kwinReplyName)

	file, err := os.CreateTemp(os.Getenv("XDG_RUNTIME_DIR"), "ocu-kwin-*.js")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	_, err = fmt.Fprintf(file, "const reply = text => callDBus(%q, %q, %q, \"Reply\", text);\n%s", conn.Names()[0], path, kwinReplyName, body)
	if err := errors.Join(err, file.Close()); err != nil {
		return "", err
	}

	scripting := conn.Object(kwinDest, "/Scripting")
	var id int32
	if err := scripting.CallWithContext(ctx, kwinScripting+".loadScript", 0, file.Name(), name).Store(&id); err != nil {
		return "", err
	}
	if id < 0 {
		return "", errors.New("KWin did not load the script")
	}
	defer scripting.Call(kwinScripting+".unloadScript", dbus.FlagNoReplyExpected, name)
	script := conn.Object(kwinDest, dbus.ObjectPath(fmt.Sprintf("/Scripting/Script%d", id)))
	if err := script.CallWithContext(ctx, "org.kde.kwin.Script.run", 0).Err; err != nil {
		return "", err
	}
	select {
	case text := <-answer:
		return text, nil
	case <-ctx.Done():
		return "", errors.New("the KWin script did not answer")
	}
}

func readKWin() (kwinDesktop, error) {
	var desktop kwinDesktop
	text, err := runKWinScript(kwinReadScript)
	if err != nil {
		return desktop, err
	}
	return desktop, json.Unmarshal([]byte(text), &desktop)
}

func activateKWin(id string) error {
	_, err := runKWinScript(fmt.Sprintf(kwinActivateScript, id))
	return err
}

func (d kwinDesktop) window(id string) (kwinWindow, bool) {
	i := slices.IndexFunc(d.Windows, func(w kwinWindow) bool { return w.ID == id })
	if i < 0 {
		return kwinWindow{}, false
	}
	return d.Windows[i], true
}

// stack is the windows that pickWindow and reaches read, numbered from 1 in stacking order.
func (d kwinDesktop) stack() []x11Window {
	out := make([]x11Window, len(d.Windows))
	for i, w := range d.Windows {
		out[i] = x11Window{ID: xproto.Window(i + 1), PID: w.PID, Title: w.Title, Bounds: w.Frame}
	}
	return out
}

// find is the KWin window that shows an AT-SPI window.
func (d kwinDesktop) find(pid int, title string, active bool) (kwinWindow, error) {
	facts := twinFacts{pid: pid, title: title, active: -1}
	var managed []x11Window
	var sameTitle []int
	known := false
	for i, w := range d.stack() {
		if d.Windows[i].Popup {
			continue
		}
		managed = append(managed, w)
		known = known || w.PID == pid
		if title != "" && w.Title == title {
			sameTitle = append(sameTitle, w.PID)
		}
		if active && d.Windows[i].Active {
			facts.active = int64(w.ID)
		}
	}
	// A Flatpak app is on the accessibility bus under its D-Bus proxy's pid, which owns no window.
	if !known && len(sameTitle) == 1 {
		facts.pid = sameTitle[0]
	}
	match, err := pickWindow(managed, facts)
	if err != nil {
		return kwinWindow{}, err
	}
	return d.Windows[match.ID-1], nil
}

// origin is the frame AT-SPI's window-relative positions start from: GTK3 counts from the shadow it draws, and its
// window has the buffer's size; Qt and GTK4 count from the client area.
func (w kwinWindow) origin(toolkit *frame) frame {
	if toolkit != nil && w.Buffer != w.Client &&
		math.Abs(toolkit.Width-w.Buffer.Width) < 1 && math.Abs(toolkit.Height-w.Buffer.Height) < 1 {
		return w.Buffer
	}
	return w.Client
}

// kwinWindowFor is the KWin window that shows the AT-SPI window, in the workspace as it is now.
func kwinWindowFor(window *accessible, pid int) (kwinWindow, error) {
	desktop, err := readKWin()
	if err != nil {
		return kwinWindow{}, err
	}
	return desktop.find(windowOwnerPID(window, pid), window.Name(), window.States().has(stateActive))
}

// reaches refuses a point outside bounds, or one that another window covers.
func (d kwinDesktop) reaches(id string, bounds frame, px, py int) error {
	var stack []x11Window
	var target xproto.Window
	for i, w := range d.stack() {
		if d.Windows[i].ID == id {
			target = w.ID
		} else if !d.Windows[i].Visible || d.Windows[i].Popup {
			continue
		}
		stack = append(stack, w)
	}
	if target == 0 {
		return refusal(codeStale, "the window has closed; read the app's state again (nothing was sent)")
	}
	return reaches(stack, target, bounds, px, py)
}

// shown is the top visible window whose origin is bounds, and the frames of the windows stacked over it.
func (d kwinDesktop) shown(bounds frame) (id string, covers []frame) {
	for i := len(d.Windows) - 1; i >= 0; i-- {
		w := d.Windows[i]
		if !w.Visible || w.Popup {
			continue
		}
		if w.Client == bounds || w.Buffer == bounds {
			return w.ID, covers
		}
		covers = append(covers, w.Frame)
	}
	return "", nil
}

// captureKWinWindow cuts the window out of the portal's picture of the screens, with what covers it blacked out: a
// covering window is never handed back as this one.
func (p *portalBackend) captureKWinWindow(desktop kwinDesktop, bounds frame) (*image.RGBA, error) {
	id, covers := desktop.shown(bounds)
	if id == "" {
		return nil, refusal(codeStateUnavailable, "the window is minimized or on another desktop")
	}
	picture, err := p.screenshot()
	if err != nil {
		return nil, err
	}
	after, err := readKWin()
	if err != nil {
		return nil, err
	}
	if idAfter, coversAfter := after.shown(bounds); idAfter != id || !slices.Equal(coversAfter, covers) || !slices.Equal(after.Screens, desktop.Screens) {
		return nil, refusal(codeStale, "the windows moved while the screenshot was taken; capture again")
	}
	window, err := cutWindow(picture, desktop.Screens, bounds, covers)
	if err == nil && len(covers) > 0 && imageLooksBlank(window) {
		return nil, refusal(codeStateUnavailable, "other windows cover this one; an action on the app, such as a click on an element, brings it to the front")
	}
	return window, err
}

// cutWindow is the window's part of a picture of all screens, at one pixel per logical point whatever the screens'
// scale, since click coordinates are read off it. What is covered or off the screens is black.
func cutWindow(picture image.Image, screens []frame, bounds frame, covers []frame) (*image.RGBA, error) {
	if len(screens) == 0 {
		return nil, errors.New("KWin reports no screens")
	}
	left, top, right, bottom := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, s := range screens {
		left, top = math.Min(left, s.X), math.Min(top, s.Y)
		right, bottom = math.Max(right, s.X+s.Width), math.Max(bottom, s.Y+s.Height)
	}
	size := picture.Bounds().Size()
	scale := float64(size.X) / (right - left)
	if math.Abs(scale*(bottom-top)-float64(size.Y)) > 1 {
		return nil, refusal(codeNotSupported, "the screenshot does not match KWin's screen layout, so the window's place in it is not known")
	}
	out := image.NewRGBA(image.Rect(0, 0, int(math.Round(bounds.Width)), int(math.Round(bounds.Height))))
	for y := range out.Rect.Dy() {
		for x := range out.Rect.Dx() {
			sx, sy := bounds.X+float64(x), bounds.Y+float64(y)
			pixel := color.RGBA{A: 255}
			if !slices.ContainsFunc(covers, func(c frame) bool { return c.holds(sx+0.5, sy+0.5) }) {
				area := image.Rect(int(math.Round((sx-left)*scale)), int(math.Round((sy-top)*scale)),
					int(math.Round((sx+1-left)*scale)), int(math.Round((sy+1-top)*scale)))
				pixel = averageColor(picture, area.Add(picture.Bounds().Min))
			}
			out.SetRGBA(x, y, pixel)
		}
	}
	return out, nil
}

func (f frame) holds(x, y float64) bool {
	return x >= f.X && x < f.X+f.Width && y >= f.Y && y < f.Y+f.Height
}

// averageColor is the mean color of the picture's pixels in area, black where the picture has none.
func averageColor(picture image.Image, area image.Rectangle) color.RGBA {
	area = area.Intersect(picture.Bounds())
	var r, g, b, n uint32
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			pr, pg, pb, _ := picture.At(x, y).RGBA()
			r, g, b, n = r+pr>>8, g+pg>>8, b+pb>>8, n+1
		}
	}
	if n == 0 {
		return color.RGBA{A: 255}
	}
	return color.RGBA{uint8(r / n), uint8(g / n), uint8(b / n), 255}
}

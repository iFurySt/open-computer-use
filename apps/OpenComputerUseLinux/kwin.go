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

// errNoKWin is a session another compositor runs: KWin has nothing to say about its windows.
var errNoKWin = errors.New("KWin is not running")

type kwinReply chan string

func (r kwinReply) Reply(text string) *dbus.Error {
	select {
	case r <- text:
	default:
	}
	return nil
}

// kwinScript runs a script in KWin; a test answers in its place.
var kwinScript = runKWinScript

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
		return "", errNoKWin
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
	text, err := kwinScript(kwinReadScript)
	if err != nil {
		return desktop, err
	}
	return desktop, json.Unmarshal([]byte(text), &desktop)
}

func activateKWin(id string) error {
	_, err := kwinScript(fmt.Sprintf(kwinActivateScript, id))
	return err
}

// index is the window's place in the stack, -1 once it has closed.
func (d kwinDesktop) index(id string) int {
	return slices.IndexFunc(d.Windows, func(w kwinWindow) bool { return w.ID == id })
}

// stack is the windows as pickWindow reads them, numbered from 1 in stacking order.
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
	// A Flatpak app is on the accessibility bus under its D-Bus proxy's pid, which owns no window: the one window
	// with its title stands for it.
	if !known {
		if len(sameTitle) != 1 {
			return kwinWindow{}, refusalf(codeStateUnavailable, "KWin lists no window of process %d and %d titled %q", pid, len(sameTitle), title)
		}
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

// windowOf is the KWin window that shows the AT-SPI window.
func (d kwinDesktop) windowOf(window *accessible, pid int) (kwinWindow, error) {
	return d.find(windowOwnerPID(window, pid), window.Name(), window.States().has(stateActive))
}

// kwinWindowFor is windowOf in the workspace as it is now.
func kwinWindowFor(window *accessible, pid int) (kwinWindow, error) {
	desktop, err := readKWin()
	if err != nil {
		return kwinWindow{}, err
	}
	return desktop.windowOf(window, pid)
}

// placed is the window's place in the stack while it is on the screen at bounds, the rectangle its positions were
// counted from when it was read. A point or a picture taken from bounds is the window's only then.
func (d kwinDesktop) placed(id string, bounds frame) (int, error) {
	i := d.index(id)
	switch {
	case i < 0:
		return i, refusal(codeStale, "the window has closed; read the app's state again")
	case !d.Windows[i].Visible:
		return i, refusal(codeStateUnavailable, "the window is minimized or on another desktop")
	case bounds != d.Windows[i].Client && bounds != d.Windows[i].Buffer:
		return i, refusal(codeStale, "the window is not where it was when it was read (it moved or was resized, or another of the app's windows is in front now); read the app's state again")
	}
	return i, nil
}

// own is whether window i is a menu, drop-down or tooltip of the target's process: the target shows it, and a click
// meant for the target may land on it.
func (d kwinDesktop) own(i, target int) bool {
	w := d.Windows[i]
	return w.Popup && w.PID > 0 && w.PID == d.Windows[target].PID
}

// reaches refuses a click at a screen point the window would not get: the point is outside it, or the top window
// there is another one. The frame is asked as well as bounds, which for a GTK3 window take in the shadow around it.
func (d kwinDesktop) reaches(id string, bounds frame, px, py int) error {
	target, err := d.placed(id, bounds)
	if err != nil {
		return err
	}
	if x, y := float64(px), float64(py); bounds.holds(x, y) {
		for i := len(d.Windows) - 1; i >= target; i-- {
			w := d.Windows[i]
			if !w.Visible || !w.Frame.holds(x, y) {
				continue
			}
			if i == target || d.own(i, target) {
				return nil
			}
			return refusalf(codeStateUnavailable, "the window %q covers the point (%d, %d), so nothing was clicked", w.Title, px, py)
		}
	}
	return refusalf(codeStateUnavailable, "the point (%d, %d) is outside the window, so nothing was clicked", px, py)
}

// part is a rectangle of the screen, and whether a picture of the window shows what is there.
type part struct {
	frame
	Shows bool
}

// parts is what a picture of the window at bounds takes from the screen, bottom to top: the window's frame, then each
// window over it, of which its own menus show and any other hides what is under it.
func (d kwinDesktop) parts(id string, bounds frame) ([]part, error) {
	target, err := d.placed(id, bounds)
	if err != nil {
		return nil, err
	}
	parts := []part{{d.Windows[target].Frame, true}}
	for i := target + 1; i < len(d.Windows); i++ {
		if w := d.Windows[i]; w.Visible && framesIntersect(&w.Frame, &bounds) {
			parts = append(parts, part{w.Frame, d.own(i, target)})
		}
	}
	return parts, nil
}

// shows is whether the top part at a point shows it. A point in no part (the shadow around the window) does not.
func shows(parts []part, x, y float64) bool {
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i].holds(x, y) {
			return parts[i].Shows
		}
	}
	return false
}

// captureKWinWindow cuts the window out of the portal's picture of the screens. The window is named by its id, not by
// its rectangle (two maximized windows share one), and only what parts shows is copied: a window stacked over this
// one is black in the picture, not part of it. The stack is KWin's before and after the picture; what an effect
// still draws of a window just minimized is not in it.
func (p *portalBackend) captureKWinWindow(desktop kwinDesktop, id string, bounds frame) (*image.RGBA, error) {
	parts, err := desktop.parts(id, bounds)
	if err != nil {
		return nil, err
	}
	picture, err := p.screenshot()
	if err != nil {
		return nil, err
	}
	after, err := readKWin()
	if err != nil {
		return nil, err
	}
	if partsAfter, err := after.parts(id, bounds); err != nil || !slices.Equal(partsAfter, parts) || !slices.Equal(after.Screens, desktop.Screens) {
		return nil, refusal(codeStale, "the windows moved while the screenshot was taken; capture again")
	}
	window, err := cutWindow(picture, desktop.Screens, bounds, parts)
	if err == nil && len(parts) > 1 && imageLooksBlank(window) {
		return nil, refusal(codeStateUnavailable, "other windows cover this one; an action on the app, such as a click on an element, brings it to the front")
	}
	return window, err
}

// cutWindow is the rectangle bounds of a picture of all screens, at one pixel per logical point whatever the screens'
// scale, since click coordinates are read off it. What parts does not show, or is off the screens, is black.
func cutWindow(picture image.Image, screens []frame, bounds frame, parts []part) (*image.RGBA, error) {
	left, top, right, bottom := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, s := range screens {
		left, top = math.Min(left, s.X), math.Min(top, s.Y)
		right, bottom = math.Max(right, s.X+s.Width), math.Max(bottom, s.Y+s.Height)
	}
	if !(right > left && bottom > top) {
		return nil, errors.New("KWin reports no screens")
	}
	if bounds.Width*bounds.Height > portalFileLimit/4 {
		return nil, refusal(codeNotSupported, "the window is larger than any picture this runtime takes")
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
			if shows(parts, sx+0.5, sy+0.5) {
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

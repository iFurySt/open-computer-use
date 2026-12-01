package main

// Pictures on Wayland through the Screenshot portal. The portal gives the whole screen as a file it names; the file
// is read only when it is a regular file of ours, made for this request, in one of our own directories, and it is
// removed after. A window is cut from that picture only where its place is proven: the
// frame GNOME Shell reports for it, inside a monitor layout that maps onto the picture exactly. An unproven crop is
// refused, never the whole screen handed back as the window.

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	_ "image/png"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	// portalFileLimit is the largest screenshot read: an 8K (7680x4320) RGBA picture is 133 MB before compression.
	portalFileLimit = 256 << 20
	// portalFileSlack allows for file times kept to the whole second.
	portalFileSlack = 2 * time.Second
	// cropTolerance is how far from a whole pixel a scaled monitor edge may fall.
	cropTolerance = 0.01
)

func portalFileError(reason string) error {
	return refusal(codeActionFailed, "the screenshot file the portal named was not used: "+reason)
}

// screenshot is the whole screen through the Screenshot portal (no dialog when interactive is false and the app is
// allowed).
func (p *portalBackend) screenshot() (image.Image, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	started := time.Now()
	results, err := p.request(portalScreenshot, "Screenshot", func(token string) []any {
		return []any{"", map[string]dbus.Variant{"handle_token": dbus.MakeVariant(token), "interactive": dbus.MakeVariant(false)}}
	})
	if err != nil {
		return nil, err
	}
	uri, _ := results["uri"].Value().(string)
	if uri == "" {
		return nil, refusal(codeActionFailed, "the Screenshot portal allowed the picture but named no file")
	}
	path, err := portalFilePath(uri)
	if err != nil {
		return nil, err
	}
	data, err := takePortalFile(path, portalFileRoots(), os.Getuid(), started)
	if err != nil {
		return nil, err
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, portalFileError("it is not a picture this runtime reads")
	}
	return decoded, nil
}

// CaptureWindow is the part of the screen a window covers, when its place in the picture is proven.
func (p *portalBackend) CaptureWindow(bounds frame) (*image.RGBA, error) {
	unproven := refusal(codeNotSupported, "the window's place in the Wayland screenshot cannot be proven (GNOME Shell does not report window frames to other programs, or the monitor layout does not map onto the picture); read the window without a picture")
	frames, err := gnomeShellWindows()
	if err != nil || !hasFrame(frames, bounds) {
		return nil, unproven
	}
	monitors, err := mutterMonitors()
	if err != nil {
		return nil, unproven
	}
	decoded, err := p.screenshot()
	if err != nil {
		return nil, err
	}
	if after, err := mutterMonitors(); err != nil || !sameMonitors(after, monitors) {
		return nil, refusal(codeStale, "the monitor layout changed while the screenshot was taken; capture again")
	}
	rect, ok := waylandCrop(bounds, monitors, decoded.Bounds().Size())
	if !ok {
		return nil, unproven
	}
	return cropRGBA(decoded, rect.Add(decoded.Bounds().Min)), nil
}

func hasFrame(frames map[int]frame, bounds frame) bool {
	for _, f := range frames {
		if f == bounds {
			return true
		}
	}
	return false
}

func cropRGBA(src image.Image, rect image.Rectangle) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(out, out.Bounds(), src, rect.Min, draw.Src)
	return out
}

// portalFilePath is the absolute local path a file URI names; another host, a relative path, a NUL or a ".."
// component is refused.
func portalFilePath(uri string) (string, error) {
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "file" {
		return "", portalFileError("it is not a file URI")
	}
	if (parsed.Host != "" && parsed.Host != "localhost") || !strings.HasPrefix(parsed.Path, "/") {
		return "", portalFileError("it names another host or a relative path")
	}
	if strings.ContainsRune(parsed.Path, 0) {
		return "", portalFileError("its name is not valid")
	}
	for _, part := range strings.Split(parsed.Path, "/") {
		if part == ".." {
			return "", portalFileError("its name climbs out of its directory")
		}
	}
	return parsed.Path, nil
}

// portalFileRoots are the directories a screenshot of ours may be in: the temporary directory, the runtime directory
// and the home directory (the portal saves into Pictures).
func portalFileRoots() []string {
	roots := []string{os.TempDir()}
	for _, name := range []string{"XDG_RUNTIME_DIR", "HOME"} {
		if dir := os.Getenv(name); dir != "" {
			roots = append(roots, dir)
		}
	}
	return roots
}

// takePortalFile reads the file without following a link, once portalFileOK has proven it, then removes it (only that
// same file: the portal saved it into the person's folder, and this picture is ours).
func takePortalFile(path string, roots []string, uid int, notBefore time.Time) ([]byte, error) {
	info, err := portalFileOK(path, roots, uid, notBefore)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, portalFileError("it could not be opened")
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, portalFileError("it was replaced while it was opened")
	}
	data, err := io.ReadAll(io.LimitReader(file, portalFileLimit+1))
	if now, lerr := os.Lstat(path); lerr == nil && os.SameFile(now, opened) {
		_ = os.Remove(path)
	}
	if err != nil {
		return nil, portalFileError("it could not be read")
	}
	if len(data) > portalFileLimit {
		return nil, portalFileError("it is larger than the size limit")
	}
	return data, nil
}

// portalFileOK proves path a regular file (not a link) of uid, made no earlier than notBefore, under one of roots.
func portalFileOK(path string, roots []string, uid int, notBefore time.Time) (os.FileInfo, error) {
	if !underRoots(filepath.Dir(path), roots) {
		return nil, portalFileError("it is outside this user's own directories")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, portalFileError("it could not be found")
	}
	if !info.Mode().IsRegular() {
		return nil, portalFileError("it is not a regular file")
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || int(stat.Uid) != uid {
		return nil, portalFileError("it belongs to another user")
	}
	if info.ModTime().Add(portalFileSlack).Before(notBefore) {
		return nil, portalFileError("it was not made for this request")
	}
	return info, nil
}

func underRoots(dir string, roots []string) bool {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	for _, root := range roots {
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			if real == resolved || strings.HasPrefix(real, strings.TrimSuffix(resolved, "/")+"/") {
				return true
			}
		}
	}
	return false
}

// logicalMonitor is one monitor of the compositor's layout, in logical screen coordinates.
type logicalMonitor struct {
	x, y, width, height int
	scale               float64
}

func sameMonitors(a, b []logicalMonitor) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// waylandCrop is where bounds (logical screen coordinates) lie in a whole-screen picture of size. The monitors'
// union maps onto the picture at factor 1 (a picture in logical pixels) or at the one scale every monitor shares; a
// factor under which the union is not exactly the picture is no proof, and neither is a crop not wholly inside it.
func waylandCrop(bounds frame, monitors []logicalMonitor, size image.Point) (image.Rectangle, bool) {
	union, uniform, ok := monitorUnion(monitors)
	if !ok {
		return image.Rectangle{}, false
	}
	for _, factor := range []float64{1, uniform} {
		w, wok := wholePixels(float64(union.Dx()) * factor)
		h, hok := wholePixels(float64(union.Dy()) * factor)
		if factor <= 0 || !wok || !hok || w != size.X || h != size.Y {
			continue
		}
		edges := [4]float64{bounds.X - float64(union.Min.X), bounds.Y - float64(union.Min.Y),
			bounds.X + bounds.Width - float64(union.Min.X), bounds.Y + bounds.Height - float64(union.Min.Y)}
		var px [4]int
		whole := true
		for i, edge := range edges {
			var ok bool
			px[i], ok = wholePixels(edge * factor)
			whole = whole && ok
		}
		if rect := image.Rect(px[0], px[1], px[2], px[3]); whole && !rect.Empty() && rect.In(image.Rect(0, 0, size.X, size.Y)) {
			return rect, true
		}
	}
	return image.Rectangle{}, false
}

// monitorUnion is the rectangle all monitors span, and the scale they share (0 when they differ).
func monitorUnion(monitors []logicalMonitor) (image.Rectangle, float64, bool) {
	if len(monitors) == 0 {
		return image.Rectangle{}, 0, false
	}
	var union image.Rectangle
	uniform := monitors[0].scale
	for _, m := range monitors {
		union = union.Union(image.Rect(m.x, m.y, m.x+m.width, m.y+m.height))
		if m.scale != uniform {
			uniform = 0
		}
	}
	return union, uniform, true
}

func wholePixels(value float64) (int, bool) {
	rounded := math.Round(value)
	return int(rounded), math.Abs(rounded-value) < cropTolerance
}

type mutterSpec struct{ Connector, Vendor, Product, Serial string }

type mutterMode struct {
	ID                 string
	Width, Height      int32
	Refresh, Preferred float64
	Scales             []float64
	Props              map[string]dbus.Variant
}

type mutterMonitor struct {
	Spec  mutterSpec
	Modes []mutterMode
	Props map[string]dbus.Variant
}

type mutterLogical struct {
	X, Y      int32
	Scale     float64
	Transform uint32
	Primary   bool
	Monitors  []mutterSpec
	Props     map[string]dbus.Variant
}

// mutterMonitors is GNOME's logical monitor layout (org.gnome.Mutter.DisplayConfig GetCurrentState).
func mutterMonitors() ([]logicalMonitor, error) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return nil, err
	}
	var serial uint32
	var monitors []mutterMonitor
	var logicals []mutterLogical
	var props map[string]dbus.Variant
	ctx, cancel := contextWithTimeout(connectTimeout)
	defer cancel()
	call := conn.Object("org.gnome.Mutter.DisplayConfig", "/org/gnome/Mutter/DisplayConfig").CallWithContext(ctx, "org.gnome.Mutter.DisplayConfig.GetCurrentState", 0)
	if err := call.Store(&serial, &monitors, &logicals, &props); err != nil {
		return nil, err
	}
	layoutMode, _ := props["layout-mode"].Value().(uint32)
	out := make([]logicalMonitor, 0, len(logicals))
	for _, l := range logicals {
		width, height := logicalSize(l, monitors, layoutMode == 1)
		if width <= 0 || height <= 0 {
			return nil, errors.New("a monitor of the layout has no current mode")
		}
		out = append(out, logicalMonitor{x: int(l.X), y: int(l.Y), width: width, height: height, scale: l.Scale})
	}
	return out, nil
}

// logicalSize is a logical monitor's size: its first monitor's current mode, turned for a quarter-turn transform,
// divided by its scale in a logical layout (the reply carries no size of its own).
func logicalSize(l mutterLogical, monitors []mutterMonitor, logicalLayout bool) (int, int) {
	width, height := 0, 0
	for _, m := range monitors {
		for _, md := range m.Modes {
			if current, _ := md.Props["is-current"].Value().(bool); current && len(l.Monitors) > 0 && m.Spec == l.Monitors[0] {
				width, height = int(md.Width), int(md.Height)
			}
		}
	}
	if l.Transform%2 == 1 {
		width, height = height, width
	}
	if logicalLayout && l.Scale > 0 {
		width, height = int(math.Round(float64(width)/l.Scale)), int(math.Round(float64(height)/l.Scale))
	}
	return width, height
}

// gnomeShellWindows asks GNOME Shell's Introspect interface for window frames.
// It is only open to allowlisted callers, so an error is normal and callers fall
// back to AT-SPI extents.
func gnomeShellWindows() (map[int]frame, error) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return nil, err
	}
	ctx, cancel := contextWithTimeout(connectTimeout)
	defer cancel()
	var windows map[uint64]map[string]dbus.Variant
	call := conn.Object("org.gnome.Shell.Introspect", "/org/gnome/Shell/Introspect").CallWithContext(ctx, "org.gnome.Shell.Introspect.GetWindows", 0)
	if err := call.Store(&windows); err != nil {
		return nil, err
	}
	frames := map[int]frame{}
	for _, props := range windows {
		pid, _ := props["pid"].Value().(uint32)
		x, _ := props["x"].Value().(int32)
		y, _ := props["y"].Value().(int32)
		w, _ := props["width"].Value().(int32)
		h, _ := props["height"].Value().(int32)
		if pid != 0 && w > 0 && h > 0 {
			frames[int(pid)] = frame{X: float64(x), Y: float64(y), Width: float64(w), Height: float64(h)}
		}
	}
	return frames, nil
}

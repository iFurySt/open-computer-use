package main

// EWMH window lookup over the X connection: atoms and properties, the managed windows with their pid, title, class
// and visible frame, the active window, activation and closing.

import (
	"math"
	"strings"

	"github.com/jezek/xgb/xproto"
)

func (x *x11Backend) atom(name string) xproto.Atom {
	if atom, ok := x.atoms[name]; ok {
		return atom
	}
	reply, err := xproto.InternAtom(x.conn, false, uint16(len(name)), name).Reply()
	if err != nil {
		return 0
	}
	x.atoms[name] = reply.Atom
	return reply.Atom
}

// getProperty asks for a property without waiting for it, so the requests for many windows share one round trip.
func (x *x11Backend) getProperty(window xproto.Window, name string, length uint32) xproto.GetPropertyCookie {
	return xproto.GetProperty(x.conn, false, window, x.atom(name), xproto.GetPropertyTypeAny, 0, length)
}

func propertyValue(cookie xproto.GetPropertyCookie) []byte {
	reply, err := cookie.Reply()
	if err != nil || reply == nil {
		return nil
	}
	return reply.Value
}

func (x *x11Backend) property(window xproto.Window, name string, length uint32) []byte {
	return propertyValue(x.getProperty(window, name, length))
}

func decodeCardinals(value []byte) []uint32 {
	out := make([]uint32, 0, len(value)/4)
	for i := 0; i+3 < len(value); i += 4 {
		out = append(out, uint32(value[i])|uint32(value[i+1])<<8|uint32(value[i+2])<<16|uint32(value[i+3])<<24)
	}
	return out
}

func (x *x11Backend) cardinals(window xproto.Window, name string) []uint32 {
	return decodeCardinals(x.property(window, name, 1<<16))
}

type x11Window struct {
	ID    xproto.Window
	PID   int
	Title string
	// Bounds is the visible frame on the screen: the client window less the shadow GTK draws inside it.
	Bounds frame
	// Shadow is _GTK_FRAME_EXTENTS (left, right, top, bottom), zero for a window without client-side shadows.
	Shadow [4]float64
	// TransientFor is the window a dialog belongs to (WM_TRANSIENT_FOR), 0 if none.
	TransientFor xproto.Window
	// Class is WM_CLASS: the instance and class names (a desktop entry's StartupWMClass).
	Class []string
}

// visibleFrame is a client rectangle less the shadow GTK draws in it (_GTK_FRAME_EXTENTS, 26-61 px a side under
// mutter:. GTK4 measures its window coordinates from inside the shadow, and the shadow is not the
// window a person sees, so clicks, bounds and pictures use this rectangle.
func visibleFrame(client frame, shadow [4]float64) frame {
	return frame{X: client.X + shadow[0], Y: client.Y + shadow[2],
		Width: client.Width - shadow[0] - shadow[1], Height: client.Height - shadow[2] - shadow[3]}
}

func shadowOf(value []byte) [4]float64 {
	var shadow [4]float64
	if values := decodeCardinals(value); len(values) == 4 {
		for i, v := range values {
			shadow[i] = float64(v)
		}
	}
	return shadow
}

// windowAsk is one window's requests, sent together with every other window's before any reply is read.
type windowAsk struct {
	pid, name, legacyName, class, owner, shadow xproto.GetPropertyCookie
	geometry                                    xproto.GetGeometryCookie
	origin                                      xproto.TranslateCoordinatesCookie
}

// unmanagedTopLevels are the root's mapped children that name their process, bottom to top, on a display with no
// window manager (a bare Xvfb): no EWMH list exists there, and a client's top-level window is the root's child itself.
func (x *x11Backend) unmanagedTopLevels() []uint32 {
	tree, err := xproto.QueryTree(x.conn, x.root).Reply()
	if err != nil {
		return nil
	}
	var ids []uint32
	for _, w := range tree.Children {
		if isCursorOverlayWindow(w) {
			continue
		}
		attributes, err := xproto.GetWindowAttributes(x.conn, w).Reply()
		if err != nil || attributes.MapState != xproto.MapStateViewable || attributes.OverrideRedirect {
			continue
		}
		if len(x.cardinals(w, "_NET_WM_PID")) > 0 {
			ids = append(ids, uint32(w))
		}
	}
	return ids
}

// Windows lists managed top-level windows (EWMH _NET_CLIENT_LIST_STACKING, bottom to top) with their pid, title and
// visible frame. Every window's requests go out before the first reply is read: one round trip for the list instead
// of seven per window.
func (x *x11Backend) Windows() []x11Window {
	defer x.lock()()
	ids := x.cardinals(x.root, "_NET_CLIENT_LIST_STACKING")
	if len(ids) == 0 {
		ids = x.cardinals(x.root, "_NET_CLIENT_LIST")
	}
	if len(ids) == 0 {
		ids = x.unmanagedTopLevels()
	}
	asks := make([]windowAsk, len(ids))
	for i, id := range ids {
		w := xproto.Window(id)
		asks[i] = windowAsk{x.getProperty(w, "_NET_WM_PID", 1), x.getProperty(w, "_NET_WM_NAME", 4096),
			x.getProperty(w, "WM_NAME", 4096), x.getProperty(w, "WM_CLASS", 1024), x.getProperty(w, "WM_TRANSIENT_FOR", 1),
			x.getProperty(w, "_GTK_FRAME_EXTENTS", 4), xproto.GetGeometry(x.conn, xproto.Drawable(w)),
			xproto.TranslateCoordinates(x.conn, w, x.root, 0, 0)}
	}
	windows := make([]x11Window, 0, len(ids))
	for i, id := range ids {
		w := xproto.Window(id)
		if isCursorOverlayWindow(w) {
			continue
		}
		windows = append(windows, asks[i].window(w))
	}
	return windows
}

func (a windowAsk) window(id xproto.Window) x11Window {
	item := x11Window{ID: id}
	if pids := decodeCardinals(propertyValue(a.pid)); len(pids) > 0 {
		item.PID = int(pids[0])
	}
	item.Title = string(propertyValue(a.name))
	if legacy := string(propertyValue(a.legacyName)); item.Title == "" {
		item.Title = legacy
	}
	if class := strings.TrimRight(string(propertyValue(a.class)), "\x00"); class != "" {
		item.Class = strings.Split(class, "\x00")
	}
	if owner := decodeCardinals(propertyValue(a.owner)); len(owner) > 0 {
		item.TransientFor = xproto.Window(owner[0])
	}
	item.Shadow = shadowOf(propertyValue(a.shadow))
	geometry, gerr := a.geometry.Reply()
	translated, terr := a.origin.Reply()
	if gerr == nil && terr == nil {
		client := frame{X: float64(translated.DstX), Y: float64(translated.DstY), Width: float64(geometry.Width), Height: float64(geometry.Height)}
		item.Bounds = visibleFrame(client, item.Shadow)
	}
	return item
}

// ActiveWindow is the window the window manager names active. A display with no EWMH window manager (a bare Xvfb)
// names none; there the top-level window holding the X input focus is where keys go, so it is that one.
func (x *x11Backend) ActiveWindow() xproto.Window {
	defer x.lock()()
	if values := x.cardinals(x.root, "_NET_ACTIVE_WINDOW"); len(values) > 0 {
		return xproto.Window(values[0])
	}
	if x.managed() {
		return 0
	}
	return x.focusedTopLevel()
}

// managed is whether a window manager that speaks EWMH runs on the display.
func (x *x11Backend) managed() bool {
	return len(x.cardinals(x.root, "_NET_SUPPORTING_WM_CHECK")) > 0
}

// focusedTopLevel is the root's child that holds, or holds the window that holds, the X input focus; 0 for none.
func (x *x11Backend) focusedTopLevel() xproto.Window {
	focus, err := xproto.GetInputFocus(x.conn).Reply()
	if err != nil || focus.Focus <= xproto.InputFocusPointerRoot {
		return 0
	}
	for window := focus.Focus; ; {
		tree, err := xproto.QueryTree(x.conn, window).Reply()
		if err != nil {
			return 0
		}
		if tree.Parent == x.root || tree.Parent == 0 {
			return window
		}
		window = tree.Parent
	}
}

// Activate asks the window manager to raise and focus a window; with none on the display it raises the window and
// gives it the input focus itself.
func (x *x11Backend) Activate(window xproto.Window) {
	defer x.lock()()
	if !x.managed() {
		_ = xproto.MapWindowChecked(x.conn, window).Check()
		_ = xproto.ConfigureWindowChecked(x.conn, window, xproto.ConfigWindowStackMode, []uint32{xproto.StackModeAbove}).Check()
		_ = xproto.SetInputFocusChecked(x.conn, xproto.InputFocusParent, window, xproto.TimeCurrentTime).Check()
		_ = x.sync()
		return
	}
	atom := x.atom("_NET_ACTIVE_WINDOW")
	event := xproto.ClientMessageEvent{
		Format: 32,
		Window: window,
		Type:   atom,
		Data:   xproto.ClientMessageDataUnionData32New([]uint32{2, uint32(xproto.TimeCurrentTime), 0, 0, 0}),
	}
	_ = xproto.SendEventChecked(x.conn, false, x.root,
		xproto.EventMaskSubstructureRedirect|xproto.EventMaskSubstructureNotify, string(event.Bytes())).Check()
	_ = xproto.MapWindowChecked(x.conn, window).Check()
	_ = x.sync()
}

func (x *x11Backend) ScreenSize() (int, int) { return x.screenW, x.screenH }

// x11AccessibilityBusAddress reads the AT_SPI_BUS root window property, which
// at-spi-bus-launcher sets on X11 sessions.
func x11AccessibilityBusAddress() string {
	backend, err := sharedX11()
	if err != nil {
		return ""
	}
	defer backend.lock()()
	return strings.TrimRight(string(backend.property(backend.root, "AT_SPI_BUS", 4096)), "\x00")
}

// windowForBounds is the managed client window whose screen frame is bounds.
func (x *x11Backend) windowForBounds(bounds frame) (xproto.Window, bool) {
	for _, window := range x.Windows() {
		b := window.Bounds
		if math.Abs(b.X-bounds.X) <= 2 && math.Abs(b.Y-bounds.Y) <= 2 {
			return window.ID, true
		}
	}
	return 0, false
}

// isWindow tells whether id is a managed client window now.
func (x *x11Backend) isWindow(id xproto.Window) bool {
	for _, window := range x.Windows() {
		if window.ID == id {
			return true
		}
	}
	return false
}

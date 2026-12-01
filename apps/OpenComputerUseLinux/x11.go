package main

// X11 backend: XTest input and the keyboard mapping, spoken over the X protocol in pure Go (no libX11/xdotool).
// Window lookup is in x11windows.go, pictures in x11capture.go, the connection itself in x11conn.go.

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/composite"
	"github.com/jezek/xgb/damage"
	"github.com/jezek/xgb/xfixes"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
)

type x11Backend struct {
	mu        sync.Mutex
	composite bool
	damage    bool
	conn      *xgb.Conn
	sock      *xSocket
	root      xproto.Window
	minCode   xproto.Keycode
	maxCode   xproto.Keycode
	perCode   int
	keysyms   []xproto.Keysym
	spares    []xproto.Keycode
	remapped  map[xproto.Keycode]bool
	atoms     map[string]xproto.Atom
	modCodes  map[uint32]xproto.Keycode
	screenW   int
	screenH   int
	rootDepth byte
	held      heldInput
	// harmlessMods are the modifier bits whose keys carry only Num Lock or Scroll Lock (typingState).
	harmlessMods uint16
	// mappingChanged: a MappingNotify came since the keyboard mapping was read.
	mappingChanged bool
	// dndSelection is XdndSelection, which every drag-and-drop source takes as its drag starts; dndStarts counts the
	// times it was taken (XFixes), 0 forever without XFixes.
	dndSelection xproto.Atom
	dndStarts    int
}

// The shared backend. A failure is never kept, and a connection that closed (the server went away, or the watch
// closed it) is dialled again by the next caller.
var x11Shared struct {
	sync.Mutex
	backend *x11Backend
}

func sharedX11() (*x11Backend, error) {
	x11Shared.Lock()
	defer x11Shared.Unlock()
	if b := x11Shared.backend; b != nil && !b.sock.closed.Load() {
		return b, nil
	}
	backend, err := connectX11()
	if err != nil {
		return nil, err
	}
	x11Shared.backend = backend
	releaseHeldOnSignal()
	return backend, nil
}

func connectX11() (*x11Backend, error) {
	display := strings.TrimSpace(os.Getenv("DISPLAY"))
	if display == "" {
		return nil, errors.New("DISPLAY is not set")
	}
	conn, sock, err := dialX(display, connectTimeout)
	if err != nil {
		return nil, err
	}
	stop := sock.watch(connectTimeout)
	defer stop()
	if err := xtest.Init(conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("the X server has no XTEST extension: %w", err)
	}
	setup := xproto.Setup(conn)
	screen := setup.DefaultScreen(conn)
	backend := &x11Backend{conn: conn, sock: sock, root: screen.Root, minCode: setup.MinKeycode, maxCode: setup.MaxKeycode,
		remapped: map[xproto.Keycode]bool{}, atoms: map[string]xproto.Atom{}, screenW: int(screen.WidthInPixels),
		screenH: int(screen.HeightInPixels), rootDepth: screen.RootDepth}
	backend.initCapture()
	if err := backend.loadKeyboardMapping(); err != nil {
		conn.Close()
		return nil, err
	}
	return backend, nil
}

// initCapture announces the Composite and Damage versions the window pictures use (x11capture.go), and listens for
// drag-and-drop starts (Drag's dwell).
func (x *x11Backend) initCapture() {
	if composite.Init(x.conn) == nil {
		_, err := composite.QueryVersion(x.conn, 0, 4).Reply()
		x.composite = err == nil
	}
	if damage.Init(x.conn) == nil {
		_, err := damage.QueryVersion(x.conn, 1, 1).Reply()
		x.damage = err == nil
	}
	if xfixes.Init(x.conn) == nil {
		if _, err := xfixes.QueryVersion(x.conn, 5, 0).Reply(); err == nil {
			x.dndSelection = x.atom("XdndSelection")
			xfixes.SelectSelectionInput(x.conn, x.root, x.dndSelection, xfixes.SelectionEventMaskSetSelectionOwner)
		}
	}
}

// lock takes the connection for one operation under the socket's watch (x11conn.go), after dropping the events and
// errors nobody reads (xgb queues them, and a full queue stops every reply). A keyboard mapping that changed since
// the last operation (a layout switch, setxkbmap) is read again first, so keys are found on the layout in use.
func (x *x11Backend) lock() func() {
	x.mu.Lock()
	stop := x.sock.watch(connectTimeout)
	x.drainEvents()
	if x.mappingChanged {
		x.mappingChanged = x.loadKeyboardMapping() != nil
	}
	return func() {
		stop()
		x.mu.Unlock()
	}
}

func (x *x11Backend) drainEvents() {
	for {
		event, err := x.conn.PollForEvent()
		if event == nil && err == nil {
			return
		}
		x.noteEvent(event)
	}
}

// noteEvent keeps what an event read anywhere says about the connection's state: MappingNotify goes to every
// client when the keyboard mapping changes.
func (x *x11Backend) noteEvent(event any) {
	switch e := event.(type) {
	case xproto.MappingNotifyEvent:
		x.mappingChanged = true
	case xfixes.SelectionNotifyEvent:
		if e.Selection == x.dndSelection {
			x.dndStarts++
		}
	}
}

func (x *x11Backend) loadKeyboardMapping() error {
	count := byte(int(x.maxCode) - int(x.minCode) + 1)
	reply, err := xproto.GetKeyboardMapping(x.conn, x.minCode, count).Reply()
	if err != nil {
		return fmt.Errorf("cannot read the X keyboard mapping: %w", err)
	}
	x.perCode = int(reply.KeysymsPerKeycode)
	x.keysyms = reply.Keysyms
	x.spares = x.spares[:0]
	x.modCodes = map[uint32]xproto.Keycode{}
	for code := int(x.maxCode); code >= int(x.minCode); code-- {
		empty := true
		for level := 0; level < x.perCode; level++ {
			if x.keysymAt(xproto.Keycode(code), level) != 0 {
				empty = false
				break
			}
		}
		if empty {
			x.spares = append(x.spares, xproto.Keycode(code))
		}
	}
	return x.loadModifierMapping()
}

// loadModifierMapping finds the modifier rows (Shift, Lock, Control, Mod1-Mod5) whose keys all carry only Num Lock
// or Scroll Lock: their bits in the keyboard state change no key typing uses.
func (x *x11Backend) loadModifierMapping() error {
	reply, err := xproto.GetModifierMapping(x.conn).Reply()
	if err != nil {
		return fmt.Errorf("cannot read the X modifier mapping: %w", err)
	}
	width := int(reply.KeycodesPerModifier)
	x.harmlessMods = 0
	for row := 0; row < 8 && (row+1)*width <= len(reply.Keycodes); row++ {
		locks, others := 0, 0
		for _, code := range reply.Keycodes[row*width : (row+1)*width] {
			for level := 0; code != 0 && level < x.perCode; level++ {
				switch keysym := uint32(x.keysymAt(code, level)); keysym {
				case 0:
				case 0xff7f, 0xff14: // Num_Lock, Scroll_Lock
					locks++
				default:
					others++
				}
			}
		}
		if locks > 0 && others == 0 {
			x.harmlessMods |= 1 << row
		}
	}
	return nil
}

func (x *x11Backend) keysymAt(code xproto.Keycode, level int) xproto.Keysym {
	index := (int(code)-int(x.minCode))*x.perCode + level
	if index < 0 || index >= len(x.keysyms) {
		return 0
	}
	return x.keysyms[index]
}

// keyFor finds a keycode producing keysym and the shift level it needs:
// 0 plain, 1 Shift, 2 AltGr, 3 AltGr+Shift.
func (x *x11Backend) keyFor(keysym uint32) (xproto.Keycode, int, bool) {
	for level := 0; level < x.perCode && level < 4; level++ {
		for code := int(x.minCode); code <= int(x.maxCode); code++ {
			if x.remapped[xproto.Keycode(code)] {
				continue
			}
			if uint32(x.keysymAt(xproto.Keycode(code), level)) == keysym {
				return xproto.Keycode(code), level, true
			}
		}
	}
	// Lower-case letters are often only listed in upper case on level 0.
	if keysym >= 'a' && keysym <= 'z' {
		if code, level, ok := x.keyFor(keysym - 32); ok && level == 0 {
			return code, 0, true
		}
	}
	return 0, 0, false
}

func (x *x11Backend) modifierCode(keysym uint32) (xproto.Keycode, bool) {
	if code, ok := x.modCodes[keysym]; ok {
		return code, true
	}
	code, _, ok := x.keyFor(keysym)
	if !ok && keysym == 0xffeb { // Super_L missing: try Meta / Hyper
		for _, alt := range []uint32{0xffec, 0xffe7, 0xffed} {
			if code, _, ok = x.keyFor(alt); ok {
				break
			}
		}
	}
	if ok {
		x.modCodes[keysym] = code
	}
	return code, ok
}

// spareFor maps keysym onto a free keycode so characters missing from the layout
// can still be typed. Each distinct character in one burst gets its own keycode,
// so a client never sees a keycode change meaning while its events are queued
// (remapping one keycode per character is what garbles text in libatspi/xdotool).
func (x *x11Backend) spareFor(keysym uint32, used map[uint32]xproto.Keycode) (xproto.Keycode, bool) {
	if code, ok := used[keysym]; ok {
		return code, true
	}
	if len(used) >= len(x.spares) || len(x.spares) == 0 {
		return 0, false
	}
	code := x.spares[len(used)]
	syms := make([]xproto.Keysym, x.perCode)
	syms[0] = xproto.Keysym(keysym)
	if x.perCode > 1 {
		syms[1] = xproto.Keysym(keysym)
	}
	if err := xproto.ChangeKeyboardMappingChecked(x.conn, 1, code, byte(x.perCode), syms).Check(); err != nil {
		return 0, false
	}
	x.remapped[code] = true
	used[keysym] = code
	return code, true
}

func (x *x11Backend) restoreSpares(used map[uint32]xproto.Keycode) {
	if len(used) == 0 {
		return
	}
	time.Sleep(spareSettle)
	empty := make([]xproto.Keysym, x.perCode)
	for _, code := range used {
		_ = xproto.ChangeKeyboardMappingChecked(x.conn, 1, code, byte(x.perCode), empty).Check()
		delete(x.remapped, code)
	}
	_ = x.sync()
}

func minIntValue(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxIntValue(a, b int) int {
	if a > b {
		return a
	}
	return b
}

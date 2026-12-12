package main

// Pure-Go X11 click-through visual cursor surface over a dedicated xgb connection.
// Uses a 32-bit ARGB TrueColor OverrideRedirect window when the X server offers
// a 32-bit visual and a compositing manager (_NET_WM_CM_S0) is active, with
// automatic fallback to the root visual + 1-bit XShape bounding mask on bare
// uncomposited servers (e.g., Xvfb). Always sets an empty XShape SkInput region
// so pointer events pass straight through to windows underneath.

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/shape"
	"github.com/jezek/xgb/xproto"
)

// activeCursorOverlayXID tracks the currently created X11 cursor overlay window
// so x11windows.go and x11capture.go never treat our own overlay as an occluding
// or managed application window.
var activeCursorOverlayXID atomic.Uint32

func isCursorOverlayWindow(w xproto.Window) bool {
	id := activeCursorOverlayXID.Load()
	return id != 0 && uint32(w) == id
}

// cursorSurface is the platform display backend that shows, moves, paints, and
// hides the 126x126 software cursor overlay.
type cursorSurface interface {
	ScreenSize() (int, int)
	Present(originX, originY int, bgra []byte, raise bool) error
	UsesPremultipliedAlpha() bool
	Hide()
	Close()
}

type x11CursorSurface struct {
	mu           sync.Mutex
	conn         *xgb.Conn
	sock         *xSocket
	root         xproto.Window
	win          xproto.Window
	colormap     xproto.Colormap
	gc           xproto.Gcontext
	maskPix      xproto.Pixmap
	maskGC       xproto.Gcontext
	depth        byte
	hasAlpha     bool
	hasShape     bool
	mapped       bool
	screenW      int
	screenH      int
	lastX        int
	lastY        int
	hasPos       bool
	scanlinePad  int
	msbBitOrder  bool
	atoms        map[string]xproto.Atom
}

func openX11CursorSurface() (*x11CursorSurface, error) {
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

	setup := xproto.Setup(conn)
	screen := setup.DefaultScreen(conn)
	s := &x11CursorSurface{
		conn:        conn,
		sock:        sock,
		root:        screen.Root,
		screenW:     int(screen.WidthInPixels),
		screenH:     int(screen.HeightInPixels),
		scanlinePad: maxIntValue(int(setup.BitmapFormatScanlinePad)/8, 1),
		msbBitOrder: setup.BitmapFormatBitOrder == xproto.ImageOrderMSBFirst,
		atoms:       map[string]xproto.Atom{},
	}

	if shape.Init(conn) == nil {
		if _, err := shape.QueryVersion(conn).Reply(); err == nil {
			s.hasShape = true
		}
	}

	visualID := screen.RootVisual
	depth := screen.RootDepth
	hasAlpha := false

	// Prefer 32-bit ARGB TrueColor when available AND a compositing manager is
	// running (_NET_WM_CM_S<screen>), so alpha blends smoothly over windows.
	// Without a compositor, an ARGB window either shows black garbage or isn't
	// blended, so we fall back to the root depth + 1-bit XShape bounding mask.
	if cmAtom := s.atom(fmt.Sprintf("_NET_WM_CM_S%d", conn.DefaultScreen)); cmAtom != 0 {
		if owner, err := xproto.GetSelectionOwner(conn, cmAtom).Reply(); err == nil && owner.Owner != 0 {
			if argbVisual, ok := findARGB32Visual(screen); ok {
				visualID = argbVisual
				depth = 32
				hasAlpha = true
			}
		}
	}
	s.depth = depth
	s.hasAlpha = hasAlpha

	win, err := xproto.NewWindowId(conn)
	if err != nil {
		s.Close()
		return nil, err
	}
	s.win = win

	valueMask := uint32(xproto.CwBackPixel | xproto.CwBorderPixel | xproto.CwOverrideRedirect)
	valueList := []uint32{0, 0, 1}
	if hasAlpha {
		cmap, err := xproto.NewColormapId(conn)
		if err != nil {
			s.Close()
			return nil, err
		}
		if err := xproto.CreateColormapChecked(conn, xproto.ColormapAllocNone, cmap, screen.Root, visualID).Check(); err != nil {
			s.Close()
			return nil, err
		}
		s.colormap = cmap
		// Values in CreateWindow must be ordered by ascending mask bit:
		// BackPixel (1<<1), BorderPixel (1<<3), OverrideRedirect (1<<9), Colormap (1<<13).
		valueMask |= xproto.CwColormap
		valueList = append(valueList, uint32(cmap))
	}

	if err := xproto.CreateWindowChecked(
		conn,
		depth,
		win,
		screen.Root,
		-cursorWindowSize,
		-cursorWindowSize,
		cursorWindowSize,
		cursorWindowSize,
		0,
		xproto.WindowClassInputOutput,
		visualID,
		valueMask,
		valueList,
	).Check(); err != nil {
		s.Close()
		return nil, fmt.Errorf("cannot create X11 cursor overlay window: %w", err)
	}

	gc, err := xproto.NewGcontextId(conn)
	if err != nil {
		s.Close()
		return nil, err
	}
	if err := xproto.CreateGCChecked(conn, gc, xproto.Drawable(win), 0, nil).Check(); err != nil {
		s.Close()
		return nil, err
	}
	s.gc = gc

	// Pre-allocate 1-bit bounding mask pixmap for uncomposited fallback.
	if !hasAlpha && s.hasShape {
		pix, err := xproto.NewPixmapId(conn)
		if err == nil {
			if xproto.CreatePixmapChecked(conn, 1, pix, xproto.Drawable(win), cursorWindowSize, cursorWindowSize).Check() == nil {
				mgc, err := xproto.NewGcontextId(conn)
				if err == nil && xproto.CreateGCChecked(conn, mgc, xproto.Drawable(pix), 0, nil).Check() == nil {
					s.maskPix = pix
					s.maskGC = mgc
				} else {
					xproto.FreePixmap(conn, pix)
				}
			}
		}
	}

	s.configureWindowProperties()
	if s.hasShape {
		// Empty SkInput shape makes the overlay 100% click-through to windows below.
		shape.Rectangles(conn, shape.SoSet, shape.SkInput, 0, win, 0, 0, nil)
	}
	activeCursorOverlayXID.Store(uint32(win))
	_, _ = xproto.GetInputFocus(conn).Reply() // flush setup
	return s, nil
}

func findARGB32Visual(screen *xproto.ScreenInfo) (xproto.Visualid, bool) {
	for _, d := range screen.AllowedDepths {
		if d.Depth != 32 {
			continue
		}
		for _, v := range d.Visuals {
			if v.Class == xproto.VisualClassTrueColor {
				return v.VisualId, true
			}
		}
	}
	return 0, false
}

func (s *x11CursorSurface) atom(name string) xproto.Atom {
	if a, ok := s.atoms[name]; ok {
		return a
	}
	reply, err := xproto.InternAtom(s.conn, false, uint16(len(name)), name).Reply()
	if err != nil {
		return 0
	}
	s.atoms[name] = reply.Atom
	return reply.Atom
}

func (s *x11CursorSurface) configureWindowProperties() {
	const title = "Open Computer Use agent cursor"
	if utf8 := s.atom("UTF8_STRING"); utf8 != 0 {
		if netName := s.atom("_NET_WM_NAME"); netName != 0 {
			xproto.ChangeProperty(s.conn, xproto.PropModeReplace, s.win, netName, utf8, 8, uint32(len(title)), []byte(title))
		}
	}
	xproto.ChangeProperty(s.conn, xproto.PropModeReplace, s.win, xproto.AtomWmName, xproto.AtomString, 8, uint32(len(title)), []byte(title))

	if wt := s.atom("_NET_WM_WINDOW_TYPE"); wt != 0 {
		if tooltip := s.atom("_NET_WM_WINDOW_TYPE_TOOLTIP"); tooltip != 0 {
			buf := make([]byte, 4)
			binary.LittleEndian.PutUint32(buf, uint32(tooltip))
			xproto.ChangeProperty(s.conn, xproto.PropModeReplace, s.win, wt, xproto.AtomAtom, 32, 1, buf)
		}
	}
	if state := s.atom("_NET_WM_STATE"); state != 0 {
		names := []string{"_NET_WM_STATE_ABOVE", "_NET_WM_STATE_SKIP_TASKBAR", "_NET_WM_STATE_SKIP_PAGER", "_NET_WM_STATE_STICKY"}
		var atoms []byte
		for _, n := range names {
			if a := s.atom(n); a != 0 {
				var b [4]byte
				binary.LittleEndian.PutUint32(b[:], uint32(a))
				atoms = append(atoms, b[:]...)
			}
		}
		if len(atoms) > 0 {
			xproto.ChangeProperty(s.conn, xproto.PropModeReplace, s.win, state, xproto.AtomAtom, 32, uint32(len(atoms)/4), atoms)
		}
	}
	if bypass := s.atom("_NET_WM_BYPASS_COMPOSITOR"); bypass != 0 {
		var zero [4]byte
		xproto.ChangeProperty(s.conn, xproto.PropModeReplace, s.win, bypass, xproto.AtomCardinal, 32, 1, zero[:])
	}
}

func (s *x11CursorSurface) ScreenSize() (int, int) {
	return s.screenW, s.screenH
}

func (s *x11CursorSurface) UsesPremultipliedAlpha() bool {
	return s.hasAlpha
}

func (s *x11CursorSurface) Present(originX, originY int, bgra []byte, raise bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil || s.sock.closed.Load() {
		return errors.New("X11 cursor connection closed")
	}
	stop := s.sock.watch(connectTimeout)
	defer stop()
	s.drainEvents()

	var cfgMask uint16
	var cfgVals []uint32
	if !s.hasPos || s.lastX != originX {
		cfgMask |= xproto.ConfigWindowX
		cfgVals = append(cfgVals, uint32(int32(originX)))
		s.lastX = originX
	}
	if !s.hasPos || s.lastY != originY {
		cfgMask |= xproto.ConfigWindowY
		cfgVals = append(cfgVals, uint32(int32(originY)))
		s.lastY = originY
	}
	if raise || !s.mapped {
		cfgMask |= xproto.ConfigWindowStackMode
		cfgVals = append(cfgVals, xproto.StackModeAbove)
	}
	s.hasPos = true
	if cfgMask != 0 {
		xproto.ConfigureWindow(s.conn, s.win, cfgMask, cfgVals)
	}
	if !s.mapped {
		xproto.MapWindow(s.conn, s.win)
		s.mapped = true
	}

	// Update 1-bit bounding mask when uncomposited so the cursor has no opaque square box.
	if !s.hasAlpha && s.maskPix != 0 {
		mask := buildPaddedX11BitmapMask(bgra, 28, s.scanlinePad, s.msbBitOrder)
		xproto.PutImage(s.conn, xproto.ImageFormatZPixmap, xproto.Drawable(s.maskPix), s.maskGC,
			cursorWindowSize, cursorWindowSize, 0, 0, 0, 1, mask)
		shape.Mask(s.conn, shape.SoSet, shape.SkBounding, s.win, 0, 0, s.maskPix)
	}

	// Upload 126x126 BGRA frame (63.5 KiB fits well within a single X11 PutImage request).
	xproto.PutImage(s.conn, xproto.ImageFormatZPixmap, xproto.Drawable(s.win), s.gc,
		cursorWindowSize, cursorWindowSize, 0, 0, 0, s.depth, bgra)

	// Flush without waiting for a full round trip on every frame unless needed;
	// xgb writes requests directly to the socket when sent.
	return nil
}

func (s *x11CursorSurface) Hide() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil || s.sock.closed.Load() || !s.mapped {
		return
	}
	stop := s.sock.watch(connectTimeout)
	defer stop()
	xproto.UnmapWindow(s.conn, s.win)
	_, _ = xproto.GetInputFocus(s.conn).Reply() // synchronous flush so uncomposited capture sees it gone
	s.mapped = false
	s.hasPos = false
}

func (s *x11CursorSurface) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.win != 0 && activeCursorOverlayXID.Load() == uint32(s.win) {
		activeCursorOverlayXID.Store(0)
	}
	if s.conn != nil {
		if s.maskGC != 0 {
			xproto.FreeGC(s.conn, s.maskGC)
		}
		if s.maskPix != 0 {
			xproto.FreePixmap(s.conn, s.maskPix)
		}
		if s.gc != 0 {
			xproto.FreeGC(s.conn, s.gc)
		}
		if s.win != 0 {
			xproto.DestroyWindow(s.conn, s.win)
		}
		if s.colormap != 0 {
			xproto.FreeColormap(s.conn, s.colormap)
		}
		s.conn.Close()
		s.conn = nil
	}
	s.win = 0
	s.mapped = false
}

func (s *x11CursorSurface) drainEvents() {
	for {
		ev, err := s.conn.PollForEvent()
		if ev == nil && err == nil {
			return
		}
	}
}

// buildPaddedX11BitmapMask packs a 1-bit alpha mask with the X server's
// scanline pad and bit order for depth-1 PutImage.
func buildPaddedX11BitmapMask(bgra []byte, alphaThreshold uint8, scanlinePadBytes int, msbFirst bool) []byte {
	const size = cursorWindowSize
	rawRow := (size + 7) / 8
	if scanlinePadBytes < 1 {
		scanlinePadBytes = 4
	}
	rowBytes := ((rawRow + scanlinePadBytes - 1) / scanlinePadBytes) * scanlinePadBytes
	mask := make([]byte, rowBytes*size)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if bgra[(y*size+x)*4+3] >= alphaThreshold {
				bit := uint(x & 7)
				if msbFirst {
					bit = 7 - bit
				}
				mask[y*rowBytes+x/8] |= 1 << bit
			}
		}
	}
	return mask
}

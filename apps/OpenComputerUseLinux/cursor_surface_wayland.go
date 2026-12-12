package main

// Pure-Go Wayland wlr-layer-shell click-through overlay surface (zero CGO).
// Speaks the standard Wayland binary wire protocol over $XDG_RUNTIME_DIR/$WAYLAND_DISPLAY
// to bind wl_compositor, wl_shm, and zwlr_layer_shell_v1 (supported by Sway,
// Hyprland, wlroots, KDE Plasma, COSMIC). On compositors that do not expose
// zwlr_layer_shell_v1 (e.g., GNOME Mutter), openWaylandCursorSurface returns an
// error and the controller cleanly falls back to X11/XWayland or no-op.

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const (
	wlDisplayID       uint32 = 1
	wlDisplaySync     uint16 = 0
	wlDisplayRegistry uint16 = 1

	wlRegistryBind uint16 = 0

	wlCompositorCreateSurface uint16 = 0
	wlCompositorCreateRegion  uint16 = 1

	wlShmCreatePool   uint16 = 0
	wlShmPoolCreate   uint16 = 0
	wlShmPoolDestroy  uint16 = 1
	wlShmFormatARGB32 uint32 = 0

	wlSurfaceDestroy      uint16 = 0
	wlSurfaceAttach       uint16 = 1
	wlSurfaceDamageBuffer uint16 = 9
	wlSurfaceDamage       uint16 = 2
	wlSurfaceInputRegion  uint16 = 5
	wlSurfaceCommit       uint16 = 6

	wlRegionDestroy uint16 = 0
	wlBufferDestroy uint16 = 0

	zwlrLayerShellGetLayerSurface uint16 = 0
	zwlrLayerOverlay              uint32 = 3

	zwlrLayerSurfaceSetSize         uint16 = 0
	zwlrLayerSurfaceSetAnchor       uint16 = 1
	zwlrLayerSurfaceSetExclusive    uint16 = 2
	zwlrLayerSurfaceSetMargin       uint16 = 3
	zwlrLayerSurfaceSetKeyboard     uint16 = 4
	zwlrLayerSurfaceAckConfigure    uint16 = 6
	zwlrLayerSurfaceDestroy         uint16 = 7
	zwlrLayerAnchorTopLeft          uint32 = 1 | 4 // TOP (1) | LEFT (4)
	zwlrLayerKeyboardInteractivity0 uint32 = 0
)

type waylandCursorSurface struct {
	mu           sync.Mutex
	conn         *net.UnixConn
	nextID       uint32
	compositorID uint32
	shmID        uint32
	layerShellID uint32
	surfaceID    uint32
	layerSurfID  uint32
	poolID       uint32
	bufferIDs    [2]uint32
	bufIndex     int
	shmFile      *os.File
	shmData      []byte
	frameBytes   int
	screenW      int
	screenH      int
	configured   bool
	mapped       bool
	closed       bool
}

func waylandSocketPath() string {
	display := os.Getenv("WAYLAND_DISPLAY")
	if display == "" {
		return ""
	}
	if filepath.IsAbs(display) {
		return display
	}
	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		return ""
	}
	return filepath.Join(runtimeDir, display)
}

func openWaylandCursorSurface() (*waylandCursorSurface, error) {
	sockPath := waylandSocketPath()
	if sockPath == "" {
		return nil, errors.New("WAYLAND_DISPLAY is not set")
	}
	addr := &net.UnixAddr{Name: sockPath, Net: "unix"}
	conn, err := net.DialUnix("unix", nil, addr)
	if err != nil {
		return nil, fmt.Errorf("cannot dial Wayland socket %s: %w", sockPath, err)
	}
	w := &waylandCursorSurface{
		conn:       conn,
		nextID:     2,
		frameBytes: cursorWindowSize * cursorWindowSize * 4,
		screenW:    1920,
		screenH:    1080,
	}

	if err := w.discoverGlobals(); err != nil {
		w.Close()
		return nil, err
	}
	if err := w.setupOverlay(); err != nil {
		w.Close()
		return nil, err
	}
	return w, nil
}

func (w *waylandCursorSurface) allocID() uint32 {
	id := w.nextID
	w.nextID++
	return id
}

func (w *waylandCursorSurface) sendMsg(objID uint32, opcode uint16, payload []byte, fds ...int) error {
	totalLen := 8 + len(payload)
	msg := make([]byte, totalLen)
	binary.LittleEndian.PutUint32(msg[0:4], objID)
	binary.LittleEndian.PutUint32(msg[4:8], uint32(totalLen)<<16|uint32(opcode))
	copy(msg[8:], payload)

	var oob []byte
	if len(fds) > 0 {
		oob = syscall.UnixRights(fds...)
	}
	_, _, err := w.conn.WriteMsgUnix(msg, oob, nil)
	return err
}

func (w *waylandCursorSurface) readEvent(deadline time.Time) (objID uint32, opcode uint16, payload []byte, err error) {
	_ = w.conn.SetReadDeadline(deadline)
	var hdr [8]byte
	if _, err = io.ReadFull(w.conn, hdr[:]); err != nil {
		return 0, 0, nil, err
	}
	objID = binary.LittleEndian.Uint32(hdr[0:4])
	sizeAndOp := binary.LittleEndian.Uint32(hdr[4:8])
	opcode = uint16(sizeAndOp & 0xffff)
	msgLen := int(sizeAndOp >> 16)
	if msgLen < 8 || msgLen > 1<<20 {
		return 0, 0, nil, fmt.Errorf("invalid Wayland message length %d", msgLen)
	}
	payload = make([]byte, msgLen-8)
	if len(payload) > 0 {
		if _, err = io.ReadFull(w.conn, payload); err != nil {
			return 0, 0, nil, err
		}
	}
	return objID, opcode, payload, nil
}

func (w *waylandCursorSurface) discoverGlobals() error {
	regID := w.allocID()
	syncID := w.allocID()

	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], regID)
	if err := w.sendMsg(wlDisplayID, wlDisplayRegistry, buf[:]); err != nil {
		return err
	}
	binary.LittleEndian.PutUint32(buf[:], syncID)
	if err := w.sendMsg(wlDisplayID, wlDisplaySync, buf[:]); err != nil {
		return err
	}

	type globalEntry struct {
		name, version uint32
	}
	globals := map[string]globalEntry{}
	deadline := time.Now().Add(connectTimeout)
	for {
		objID, op, payload, err := w.readEvent(deadline)
		if err != nil {
			return err
		}
		if objID == regID && op == 0 && len(payload) >= 12 {
			name := binary.LittleEndian.Uint32(payload[0:4])
			strLen := int(binary.LittleEndian.Uint32(payload[4:8]))
			padded := ((strLen + 3) / 4) * 4
			if 8+padded+4 <= len(payload) && strLen > 0 {
				iface := string(payload[8 : 8+strLen-1])
				ver := binary.LittleEndian.Uint32(payload[8+padded : 12+padded])
				globals[iface] = globalEntry{name: name, version: ver}
			}
		} else if objID == syncID && op == 0 {
			break
		}
	}

	bind := func(iface string, maxVer uint32) (uint32, bool) {
		g, ok := globals[iface]
		if !ok {
			return 0, false
		}
		ver := g.version
		if ver > maxVer {
			ver = maxVer
		}
		id := w.allocID()
		payload := encodeWaylandBind(g.name, iface, ver, id)
		if err := w.sendMsg(regID, wlRegistryBind, payload); err != nil {
			return 0, false
		}
		return id, true
	}

	var ok bool
	if w.compositorID, ok = bind("wl_compositor", 4); !ok {
		return errors.New("Wayland compositor missing wl_compositor")
	}
	if w.shmID, ok = bind("wl_shm", 1); !ok {
		return errors.New("Wayland compositor missing wl_shm")
	}
	if w.layerShellID, ok = bind("zwlr_layer_shell_v1", 4); !ok {
		return errors.New("Wayland compositor does not advertise zwlr_layer_shell_v1")
	}
	return nil
}

func (w *waylandCursorSurface) setupOverlay() error {
	// Create double-buffered shared memory file (2 * 126 * 126 * 4 bytes).
	totalSize := w.frameBytes * 2
	f, err := os.CreateTemp(os.Getenv("XDG_RUNTIME_DIR"), "ocu-cursor-shm-*")
	if err != nil {
		return err
	}
	_ = os.Remove(f.Name())
	if err := f.Truncate(int64(totalSize)); err != nil {
		f.Close()
		return err
	}
	data, err := syscall.Mmap(int(f.Fd()), 0, totalSize, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		f.Close()
		return err
	}
	w.shmFile = f
	w.shmData = data

	// wl_shm.create_pool(id, fd, size)
	w.poolID = w.allocID()
	var poolPayload [8]byte
	binary.LittleEndian.PutUint32(poolPayload[0:4], w.poolID)
	binary.LittleEndian.PutUint32(poolPayload[4:8], uint32(totalSize))
	if err := w.sendMsg(w.shmID, wlShmCreatePool, poolPayload[:], int(f.Fd())); err != nil {
		return err
	}

	// Create two ARGB8888 wl_buffers in the pool.
	for i := 0; i < 2; i++ {
		w.bufferIDs[i] = w.allocID()
		var bp [24]byte
		binary.LittleEndian.PutUint32(bp[0:4], w.bufferIDs[i])
		binary.LittleEndian.PutUint32(bp[4:8], uint32(i*w.frameBytes))
		binary.LittleEndian.PutUint32(bp[8:12], cursorWindowSize)
		binary.LittleEndian.PutUint32(bp[12:16], cursorWindowSize)
		binary.LittleEndian.PutUint32(bp[16:20], cursorWindowSize*4)
		binary.LittleEndian.PutUint32(bp[20:24], wlShmFormatARGB32)
		if err := w.sendMsg(w.poolID, wlShmPoolCreate, bp[:]); err != nil {
			return err
		}
	}

	// wl_compositor.create_surface + empty wl_region for click-through input.
	w.surfaceID = w.allocID()
	var idBuf [4]byte
	binary.LittleEndian.PutUint32(idBuf[:], w.surfaceID)
	if err := w.sendMsg(w.compositorID, wlCompositorCreateSurface, idBuf[:]); err != nil {
		return err
	}

	regionID := w.allocID()
	binary.LittleEndian.PutUint32(idBuf[:], regionID)
	if err := w.sendMsg(w.compositorID, wlCompositorCreateRegion, idBuf[:]); err != nil {
		return err
	}
	if err := w.sendMsg(w.surfaceID, wlSurfaceInputRegion, idBuf[:]); err != nil {
		return err
	}
	_ = w.sendMsg(regionID, wlRegionDestroy, nil)

	// zwlr_layer_shell_v1.get_layer_surface(id, surface, output=0, layer=OVERLAY, namespace)
	w.layerSurfID = w.allocID()
	const ns = "open-computer-use-cursor"
	lsPayload := encodeGetLayerSurface(w.layerSurfID, w.surfaceID, 0, zwlrLayerOverlay, ns)
	if err := w.sendMsg(w.layerShellID, zwlrLayerShellGetLayerSurface, lsPayload); err != nil {
		return err
	}

	// Configure size, top-left anchor, exclusive_zone=-1 (ignore panels), no keyboard focus.
	var sz [8]byte
	binary.LittleEndian.PutUint32(sz[0:4], cursorWindowSize)
	binary.LittleEndian.PutUint32(sz[4:8], cursorWindowSize)
	_ = w.sendMsg(w.layerSurfID, zwlrLayerSurfaceSetSize, sz[:])

	var u32 [4]byte
	binary.LittleEndian.PutUint32(u32[:], zwlrLayerAnchorTopLeft)
	_ = w.sendMsg(w.layerSurfID, zwlrLayerSurfaceSetAnchor, u32[:])

	binary.LittleEndian.PutUint32(u32[:], uint32(0xffffffff)) // -1
	_ = w.sendMsg(w.layerSurfID, zwlrLayerSurfaceSetExclusive, u32[:])

	binary.LittleEndian.PutUint32(u32[:], zwlrLayerKeyboardInteractivity0)
	_ = w.sendMsg(w.layerSurfID, zwlrLayerSurfaceSetKeyboard, u32[:])

	// Initial empty commit to receive zwlr_layer_surface_v1.configure.
	if err := w.sendMsg(w.surfaceID, wlSurfaceCommit, nil); err != nil {
		return err
	}

	syncID := w.allocID()
	binary.LittleEndian.PutUint32(u32[:], syncID)
	if err := w.sendMsg(wlDisplayID, wlDisplaySync, u32[:]); err != nil {
		return err
	}
	deadline := time.Now().Add(connectTimeout)
	for {
		objID, op, payload, err := w.readEvent(deadline)
		if err != nil {
			return err
		}
		if objID == w.layerSurfID && op == 0 && len(payload) >= 12 {
			serial := binary.LittleEndian.Uint32(payload[0:4])
			binary.LittleEndian.PutUint32(u32[:], serial)
			_ = w.sendMsg(w.layerSurfID, zwlrLayerSurfaceAckConfigure, u32[:])
			w.configured = true
		} else if objID == syncID && op == 0 {
			break
		}
	}
	if !w.configured {
		return errors.New("Wayland layer surface did not receive configure event")
	}
	return nil
}

func (w *waylandCursorSurface) ScreenSize() (int, int) {
	return w.screenW, w.screenH
}

func (w *waylandCursorSurface) UsesPremultipliedAlpha() bool {
	return true
}

func (w *waylandCursorSurface) Present(originX, originY int, bgra []byte, _ bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.conn == nil {
		return errors.New("Wayland cursor surface closed")
	}
	w.drainPendingEvents()

	idx := w.bufIndex
	w.bufIndex = 1 - w.bufIndex
	off := idx * w.frameBytes
	copy(w.shmData[off:off+w.frameBytes], bgra[:w.frameBytes])

	// zwlr_layer_surface_v1.set_margin(top, right, bottom, left)
	var margins [16]byte
	binary.LittleEndian.PutUint32(margins[0:4], uint32(int32(originY)))
	binary.LittleEndian.PutUint32(margins[4:8], 0)
	binary.LittleEndian.PutUint32(margins[8:12], 0)
	binary.LittleEndian.PutUint32(margins[12:16], uint32(int32(originX)))
	if err := w.sendMsg(w.layerSurfID, zwlrLayerSurfaceSetMargin, margins[:]); err != nil {
		return err
	}

	var attach [12]byte
	binary.LittleEndian.PutUint32(attach[0:4], w.bufferIDs[idx])
	if err := w.sendMsg(w.surfaceID, wlSurfaceAttach, attach[:]); err != nil {
		return err
	}

	var dmg [16]byte
	binary.LittleEndian.PutUint32(dmg[8:12], cursorWindowSize)
	binary.LittleEndian.PutUint32(dmg[12:16], cursorWindowSize)
	_ = w.sendMsg(w.surfaceID, wlSurfaceDamage, dmg[:])

	if err := w.sendMsg(w.surfaceID, wlSurfaceCommit, nil); err != nil {
		return err
	}
	w.mapped = true
	return nil
}

func (w *waylandCursorSurface) Hide() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.conn == nil || !w.mapped {
		return
	}
	var attach [12]byte // buffer = 0 detaches and unmaps the layer surface
	_ = w.sendMsg(w.surfaceID, wlSurfaceAttach, attach[:])
	_ = w.sendMsg(w.surfaceID, wlSurfaceCommit, nil)
	w.mapped = false
}

func (w *waylandCursorSurface) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	w.closed = true
	if w.conn != nil {
		if w.layerSurfID != 0 {
			_ = w.sendMsg(w.layerSurfID, zwlrLayerSurfaceDestroy, nil)
		}
		if w.surfaceID != 0 {
			_ = w.sendMsg(w.surfaceID, wlSurfaceDestroy, nil)
		}
		for _, id := range w.bufferIDs {
			if id != 0 {
				_ = w.sendMsg(id, wlBufferDestroy, nil)
			}
		}
		if w.poolID != 0 {
			_ = w.sendMsg(w.poolID, wlShmPoolDestroy, nil)
		}
		_ = w.conn.Close()
		w.conn = nil
	}
	if w.shmData != nil {
		_ = syscall.Munmap(w.shmData)
		w.shmData = nil
	}
	if w.shmFile != nil {
		_ = w.shmFile.Close()
		w.shmFile = nil
	}
}

func (w *waylandCursorSurface) drainPendingEvents() {
	for i := 0; i < 16; i++ {
		objID, op, payload, err := w.readEvent(time.Now().Add(time.Millisecond))
		if err != nil {
			return
		}
		if objID == w.layerSurfID && op == 0 && len(payload) >= 4 {
			var u32 [4]byte
			binary.LittleEndian.PutUint32(u32[:], binary.LittleEndian.Uint32(payload[0:4]))
			_ = w.sendMsg(w.layerSurfID, zwlrLayerSurfaceAckConfigure, u32[:])
		}
	}
}

func encodeWaylandString(s string) []byte {
	n := len(s) + 1
	padded := ((n + 3) / 4) * 4
	out := make([]byte, 4+padded)
	binary.LittleEndian.PutUint32(out[0:4], uint32(n))
	copy(out[4:], s)
	return out
}

func encodeWaylandBind(name uint32, iface string, version, newID uint32) []byte {
	s := encodeWaylandString(iface)
	out := make([]byte, 4+len(s)+8)
	binary.LittleEndian.PutUint32(out[0:4], name)
	copy(out[4:], s)
	binary.LittleEndian.PutUint32(out[4+len(s):8+len(s)], version)
	binary.LittleEndian.PutUint32(out[8+len(s):12+len(s)], newID)
	return out
}

func encodeGetLayerSurface(newID, surfaceID, outputID, layer uint32, namespace string) []byte {
	s := encodeWaylandString(namespace)
	out := make([]byte, 16+len(s))
	binary.LittleEndian.PutUint32(out[0:4], newID)
	binary.LittleEndian.PutUint32(out[4:8], surfaceID)
	binary.LittleEndian.PutUint32(out[8:12], outputID)
	binary.LittleEndian.PutUint32(out[12:16], layer)
	copy(out[16:], s)
	return out
}

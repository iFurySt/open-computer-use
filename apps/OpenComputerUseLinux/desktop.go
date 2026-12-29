package main

// desktop picks the input and capture paths for the session: X11 sessions use
// XTest and root-window capture; Wayland sessions use xdg-desktop-portal, then the
// AT-SPI device event controller, then XTest (which reaches Xwayland apps only).

import (
	"context"
	"errors"
	"image"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/jezek/xgb/xproto"
)

func contextWithTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

func isWaylandSession() bool { return sessionKind() == "wayland" }

// sessionProbe is the display server this process talks to: the one whose socket answers. An answer is
// kept, since the process's environment does not change; no answer is asked again next time.
var sessionProbe struct {
	sync.Mutex
	kind string
}

func sessionKind() string {
	sessionProbe.Lock()
	defer sessionProbe.Unlock()
	if sessionProbe.kind == "" {
		if kind := probeSession(os.Getenv); kind != "unknown" {
			sessionProbe.kind = kind
		}
	}
	return defaultString(sessionProbe.kind, "unknown")
}

// probeSession names the display server whose socket accepts a connection: WAYLAND_DISPLAY's (under
// XDG_RUNTIME_DIR unless absolute), then DISPLAY's. XDG_SESSION_TYPE proves nothing on its own: a variable left over
// from another session, or set for a nested one, names a server that is not there.
func probeSession(env func(string) string) string {
	if name := env("WAYLAND_DISPLAY"); name != "" {
		path := name
		if !filepath.IsAbs(path) {
			path = filepath.Join(env("XDG_RUNTIME_DIR"), name)
		}
		if socketAnswers("unix", path) {
			return "wayland"
		}
	}
	if host, number, err := parseDisplay(env("DISPLAY")); err == nil && socketAnswers(xSocketAddress(host, number)) {
		return "x11"
	}
	return "unknown"
}

func socketAnswers(network, address string) bool {
	conn, err := net.DialTimeout(network, address, connectTimeout)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// inputAttempt runs one input path. Only a path that could not start (its backend is unreachable, or the portal
// gave no session) gives way to the next: any other error is the call's answer, since input that may have landed is
// never sent a second way and a refusal (the keyboard state, a key the route drops) holds for every way.
type inputAttempt struct {
	name, via string
	run       func() error
}

// unavailable is the error of a path that could not start, so nothing was sent through it.
type unavailable struct{ err error }

func (u unavailable) Error() string { return u.err.Error() }
func (u unavailable) Unwrap() error { return u.err }

// runInput sends input down the first path that starts, and says which (its via).
func runInput(attempts []inputAttempt) (string, error) {
	var failures []string
	var only error
	for _, attempt := range attempts {
		if attempt.run == nil {
			continue
		}
		err := attempt.run()
		var skip unavailable
		if !errors.As(err, &skip) {
			return attempt.via, err
		}
		only = skip.err
		failures = append(failures, attempt.name+": "+err.Error())
	}
	switch len(failures) {
	case 0:
		return "", errors.New("no input path is available in this session (no X display, no xdg-desktop-portal RemoteDesktop, no AT-SPI registry)")
	case 1:
		return "", only
	}
	return "", refusal(codeStateUnavailable, "no input path could start (nothing was sent): "+strings.Join(failures, "; "))
}

// inputPaths is the session's input paths in the order tried; xtest is the XTest path's via for this kind of input.
func inputPaths(xtest string, x11 func(*x11Backend) error, portal func(*portalBackend) error, dec func(*atspiClient) error) []inputAttempt {
	x11Attempt := pathAttempt("XTest", xtest, sharedX11, x11)
	portalAttempt := pathAttempt("RemoteDesktop portal", "portal", sharedPortal, portal)
	decAttempt := pathAttempt("AT-SPI device events", "atspi_device_events", sharedATSPI, dec)
	if isWaylandSession() {
		// XTest and the device event controller reach Xwayland clients only: for a
		// native Wayland app they would "succeed" and deliver nothing.
		if !inputTargetIsX11Client() {
			return []inputAttempt{portalAttempt}
		}
		return []inputAttempt{portalAttempt, decAttempt, x11Attempt}
	}
	return []inputAttempt{x11Attempt, decAttempt}
}

// pathAttempt runs input on a backend; a backend that cannot be reached leaves the path unavailable. No run: no path.
func pathAttempt[B any](name, via string, shared func() (B, error), run func(B) error) inputAttempt {
	if run == nil {
		return inputAttempt{name: name, via: via}
	}
	return inputAttempt{name: name, via: via, run: func() error {
		backend, err := shared()
		if err != nil {
			return unavailable{err}
		}
		return run(backend)
	}}
}

// inputTargetPID is the app the current action's input is for (0: unknown).
var inputTargetPID int

// inputTargetIsX11Client tells whether the target app has an X11 window, i.e.
// runs under Xwayland.
func inputTargetIsX11Client() bool {
	if inputTargetPID == 0 {
		return false
	}
	x, err := sharedX11()
	if err != nil {
		return false
	}
	for _, window := range x.Windows() {
		if window.PID == inputTargetPID {
			return true
		}
	}
	return false
}

func desktopPressKey(key parsedKey) (string, error) {
	return runInput(inputPaths("keys",
		func(x *x11Backend) error { return x.PressKey(key) },
		func(p *portalBackend) error { return p.PressKey(key) },
		func(c *atspiClient) error { return decPressKey(c, key) },
	))
}

func desktopTypeText(text string) (string, error) {
	return runInput(inputPaths("keys",
		func(x *x11Backend) error { return x.TypeText(text) },
		func(p *portalBackend) error { return p.TypeText(text) },
		func(c *atspiClient) error { return decTypeText(c, text) },
	))
}

// decTypeText types text through the AT-SPI device event controller, a keysym per character, with no pause between:
// GTK3, GTK4 and Qt 6 took every one of 53 characters in 15-37 ms where an 8 ms pause took 515-534.
func decTypeText(c *atspiClient, text string) error {
	for _, r := range text {
		if err := c.generateKeyboardEvent(int(keysymForRune(r)), "", keySynthSym); err != nil {
			return err
		}
	}
	return nil
}

func desktopClick(x, y int, button string, count int) (string, error) {
	return runInput(inputPaths("xtest_click",
		func(b *x11Backend) error { return b.Click(x, y, button, count) },
		func(p *portalBackend) error { return p.Click(x, y, button, count) },
		func(c *atspiClient) error {
			number := map[byte]string{1: "1", 2: "2", 3: "3"}[mouseButtonNumber(button)]
			if err := c.generateMouseEvent(x, y, "abs"); err != nil {
				return err
			}
			for i := 0; i < max(count, 1); i++ {
				if err := c.generateMouseEvent(x, y, "b"+number+"c"); err != nil {
					return err
				}
				time.Sleep(clickGap)
			}
			return nil
		},
	))
}

func desktopMove(x, y int) (string, error) {
	return runInput(inputPaths("xtest_move",
		func(b *x11Backend) error { return b.Move(x, y) },
		func(p *portalBackend) error { return p.Move(x, y) },
		func(c *atspiClient) error { return c.generateMouseEvent(x, y, "abs") },
	))
}

// dragTiming is a drag's pauses: over the source before the press (hover), after the press (pickup), across the
// moves (travel), and over the target before the release (dwell).
type dragTiming struct{ hover, pickup, travel, dwell time.Duration }

// dragDefault is the drag toolkits recognise (20 drags per setting into GTK3, GTK4, Qt 6 and Chromium; docs/references/linux-runtime-measurements.md):
// GTK4 needs the moves spread over 75 ms, so the travel is twice that, and only Chromium's drag and drop needs a pause
// over the target (dndDwell).
var dragDefault = dragTiming{hover: 50 * time.Millisecond, pickup: 50 * time.Millisecond, travel: 150 * time.Millisecond}

// dndDwell is how long the pointer stays over the target of a drag and drop before the release: Chromium dropped
// none of 10 after 300 ms and all of 10 after 400 ms; 500 ms leaves a margin of a quarter. XTest drags wait for it
// only when a drag and drop started (x11input.go Drag); the portal and AT-SPI paths cannot tell, so they always do.
const dndDwell = 500 * time.Millisecond

// dragMoves is how many moves cross from source to target: one per 16 ms frame over the default travel.
const dragMoves = 19

// dragStep is one step of a drag: a move to x,y (button 0), a press (1) or a release (-1) there, then a pause.
type dragStep struct {
	x, y, button int
	pause        time.Duration
}

func dragPlan(fromX, fromY, toX, toY int, timing dragTiming) []dragStep {
	plan := []dragStep{{fromX, fromY, 0, timing.hover}, {fromX, fromY, 1, timing.pickup}}
	for i := 1; i <= dragMoves; i++ {
		plan = append(plan, dragStep{fromX + (toX-fromX)*i/dragMoves, fromY + (toY-fromY)*i/dragMoves, 0, timing.travel / dragMoves})
	}
	plan[len(plan)-1].pause = timing.dwell
	return append(plan, dragStep{toX, toY, -1, 0})
}

func desktopDrag(fromX, fromY, toX, toY int) (string, error) {
	plan := dragPlan(fromX, fromY, toX, toY, dragDefault)
	unseen := dragDefault
	unseen.dwell = dndDwell
	dwelling := dragPlan(fromX, fromY, toX, toY, unseen)
	return runInput(inputPaths("xtest_drag",
		func(b *x11Backend) error { return b.Drag(plan) },
		func(p *portalBackend) error { return p.Drag(dwelling) },
		func(c *atspiClient) error { return decDrag(c, dwelling) },
	))
}

// decDrag runs a drag plan through the AT-SPI device event controller.
func decDrag(c *atspiClient, plan []dragStep) error {
	for _, step := range plan {
		event := map[int]string{0: "abs", 1: "b1p", -1: "b1r"}[step.button]
		if err := c.generateMouseEvent(step.x, step.y, event); err != nil {
			return err
		}
		time.Sleep(step.pause)
	}
	return nil
}

func desktopScroll(x, y int, direction string, clicks int) (string, error) {
	return runInput(inputPaths("xtest_scroll",
		func(b *x11Backend) error { return b.Scroll(x, y, direction, clicks) },
		func(p *portalBackend) error { return p.Scroll(x, y, direction, clicks) },
		nil,
	))
}

// decPressKey presses a chord through the AT-SPI device event controller:
// modifiers are latched by mask, the key goes by keysym.
func decPressKey(c *atspiClient, key parsedKey) error {
	mask := 0
	for _, modifier := range key.Modifiers {
		switch modifier.Name {
		case "shift":
			mask |= 1
		case "ctrl":
			mask |= 4
		case "alt":
			mask |= 8
		case "super":
			mask |= 64
		}
	}
	const lockModifiers, unlockModifiers = 5, 6
	if mask != 0 {
		if err := c.generateKeyboardEvent(mask, "", lockModifiers); err != nil {
			return err
		}
	}
	err := c.generateKeyboardEvent(int(key.Keysym), "", keySynthSym)
	if mask != 0 {
		_ = c.generateKeyboardEvent(mask, "", unlockModifiers)
	}
	return err
}

// captureWindowImageID is a window's picture: on X11 the window's own visible pixels (x11capture.go; windows that
// share a frame, maximized documents of one app, are told apart by the X window id), on Wayland the part of the
// Screenshot portal's picture the window covers, where its place is proven (portal_capture.go, and kwin.go under
// KWin, which tells such windows apart by its own id). A blank picture (a compositor refusing capture, a window not
// painted yet) is an error.
func captureWindowImageID(window *accessible, pid int, bounds *frame) (*image.RGBA, error) {
	if bounds == nil || bounds.Width <= 0 || bounds.Height <= 0 {
		return nil, errors.New("no window bounds")
	}
	img, err := captureWindowPixels(window, pid, *bounds)
	if err != nil {
		return nil, err
	}
	if imageLooksBlank(img) {
		return nil, errors.New("the captured picture is blank")
	}
	return img, nil
}

func captureWindowPixels(window *accessible, pid int, bounds frame) (*image.RGBA, error) {
	if isWaylandSession() {
		portal, err := sharedPortal()
		if err != nil {
			return nil, err
		}
		desktop, err := readKWin()
		if err != nil {
			return portal.CaptureWindow(bounds)
		}
		match, err := desktop.windowOf(window, pid)
		if err != nil {
			return nil, err
		}
		return portal.captureKWinWindow(desktop, match.ID, bounds)
	}
	x, err := sharedX11()
	if err != nil {
		return nil, err
	}
	windowID := windows.idFor(window, pid)
	client := xproto.Window(windowID)
	if windowID <= 0 || !x.isWindow(client) {
		var ok bool
		if client, ok = x.windowForBounds(bounds); !ok {
			return nil, refusal(codeStateUnavailable, "no X window has this window's frame, so its picture could not be told apart from what covers it")
		}
	}
	return x.CaptureWindow(client)
}

func imageLooksBlank(img *image.RGBA) bool {
	bounds := img.Bounds()
	if bounds.Empty() {
		return true
	}
	stepX := maxIntValue(1, bounds.Dx()/16)
	stepY := maxIntValue(1, bounds.Dy()/16)
	for y := bounds.Min.Y; y < bounds.Max.Y; y += stepY {
		for x := bounds.Min.X; x < bounds.Max.X; x += stepX {
			o := img.PixOffset(x, y)
			if img.Pix[o] > 3 || img.Pix[o+1] > 3 || img.Pix[o+2] > 3 {
				return false
			}
		}
	}
	return true
}

// leaveGnomeOverview closes GNOME's Activities overview, where every window is a
// thumbnail: input meant for a window would land on the overview instead. A
// fresh session starts there, and Super opens it.
func leaveGnomeOverview() {
	conn, err := dbus.SessionBus()
	if err != nil {
		return
	}
	ctx, cancel := contextWithTimeout(connectTimeout)
	defer cancel()
	shell := conn.Object("org.gnome.Shell", "/org/gnome/Shell")
	var active dbus.Variant
	if shell.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, "org.gnome.Shell", "OverviewActive").Store(&active) != nil {
		return
	}
	if on, _ := active.Value().(bool); !on {
		return
	}
	if shell.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Set", 0, "org.gnome.Shell", "OverviewActive", dbus.MakeVariant(false)).Err == nil {
		// The overview animates out. Kept as found: GNOME Shell does not run in the test desktop (T31), so neither
		// this length nor whether OverviewActive turns false before the animation ends is measured here.
		time.Sleep(350 * time.Millisecond)
	}
}

package main

// Wayland backend through xdg-desktop-portal: RemoteDesktop (+ScreenCast for
// absolute pointer positions) for input and Screenshot for pixels. The first
// session asks the person for consent; the restore token the portal returns is
// kept so later sessions start without asking again.

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	portalDest       = "org.freedesktop.portal.Desktop"
	portalPath       = dbus.ObjectPath("/org/freedesktop/portal/desktop")
	portalRemote     = "org.freedesktop.portal.RemoteDesktop"
	portalScreenCast = "org.freedesktop.portal.ScreenCast"
	portalScreenshot = "org.freedesktop.portal.Screenshot"
	portalRequest    = "org.freedesktop.portal.Request"
	// portalWait is how long a request's answer is waited for: the portal itself ends a dialog nobody answers with
	// response 2 after the 25 s of a D-Bus call (measured 25.03 s).
	portalWait = 30 * time.Second
	// portalPatience: a response 2 after this long is the portal giving up on an unanswered dialog; sooner, it
	// refused at once (another of its dialogs is open, or its backend failed).
	portalPatience = 20 * time.Second
	// leadSettle follows the Shift tap that leads a fresh RemoteDesktop session: mutter drops a new session's first
	// key, and keys sent at once outran the focus: 3 of 10 landed without, 10 of 10 with.
	leadSettle = 100 * time.Millisecond
	// portalKeyGap, portalPressHold and portalClickGap are kept as found: GNOME Wayland does not run in the test
	// desktop (T31), so they are not measured here.
	portalKeyGap    = 4 * time.Millisecond
	portalPressHold = 30 * time.Millisecond
	portalClickGap  = 40 * time.Millisecond
	keysymShiftL    = 0xffe1
	evdevBtnLeft    = 0x110
	evdevBtnRight   = 0x111
	evdevBtnMiddle  = 0x112
)

type portalStream struct {
	NodeID uint32
	X, Y   int
	W, H   int
}

type portalBackend struct {
	mu      sync.Mutex
	conn    *dbus.Conn
	session dbus.ObjectPath
	streams []portalStream
	signals chan *dbus.Signal
	// held is what the session holds pressed: keysyms, and pointer buttons as their negative evdev code.
	held heldInput
}

// The shared backend. A failure is never kept, and a closed connection is dialled again by the next caller
// . A RemoteDesktop session belongs to the connection that made it, so a new
// connection starts a new session.
var portalShared struct {
	sync.Mutex
	backend *portalBackend
}

func sharedPortal() (*portalBackend, error) {
	portalShared.Lock()
	defer portalShared.Unlock()
	if p := portalShared.backend; p != nil && p.conn.Connected() {
		return p, nil
	}
	backend, err := connectPortal()
	if err != nil {
		return nil, err
	}
	portalShared.backend = backend
	releaseHeldOnSignal()
	return backend, nil
}

func connectPortal() (*portalBackend, error) {
	conn, err := dbus.SessionBusPrivate()
	if err != nil {
		return nil, fmt.Errorf("session bus unavailable: %w", err)
	}
	if err := bounded(conn, func() error { return conn.Auth(nil) }); err != nil {
		return nil, fmt.Errorf("the session bus did not authenticate this process: %w", err)
	}
	if err := bounded(conn, conn.Hello); err != nil {
		return nil, fmt.Errorf("the session bus did not answer hello: %w", err)
	}
	backend := &portalBackend{conn: conn, signals: make(chan *dbus.Signal, 32)}
	conn.Signal(backend.signals)
	ctx, cancel := contextWithTimeout(connectTimeout)
	defer cancel()
	if err := conn.AddMatchSignalContext(ctx, dbus.WithMatchInterface(portalRequest), dbus.WithMatchMember("Response")); err != nil {
		conn.Close()
		return nil, err
	}
	return backend, nil
}

func portalToken() string {
	return fmt.Sprintf("ocu%d_%d", os.Getpid(), rand.Int63())
}

// call is one portal method call with a deadline (the portal answers it at once; a dialog's answer comes later).
func (p *portalBackend) call(path dbus.ObjectPath, method string, args ...any) *dbus.Call {
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()
	return p.conn.Object(portalDest, path).CallWithContext(ctx, method, 0, args...)
}

// request calls a portal method that answers through a Request object and waits for its Response signal (the match
// for every Response is added at connect, so one that comes before the call returns is kept).
func (p *portalBackend) request(iface, method string, build func(token string) []any) (map[string]dbus.Variant, error) {
	token := portalToken()
	sender := strings.ReplaceAll(strings.TrimPrefix(p.conn.Names()[0], ":"), ".", "_")
	expected := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + sender + "/" + token)
	started := time.Now()
	var handle dbus.ObjectPath
	call := p.call(portalPath, iface+"."+method, build(token)...)
	if call.Err != nil {
		return nil, fmt.Errorf("%s.%s: %w", iface, method, call.Err)
	}
	if err := call.Store(&handle); err != nil {
		return nil, err
	}
	deadline := time.After(portalWait)
	for {
		select {
		case signal := <-p.signals:
			if signal == nil || (signal.Path != expected && signal.Path != handle) || len(signal.Body) < 2 {
				continue
			}
			code, _ := signal.Body[0].(uint32)
			results, _ := signal.Body[1].(map[string]dbus.Variant)
			return results, portalResponse(iface+"."+method, code, time.Since(started))
		case <-deadline:
			_ = p.call(handle, portalRequest+".Close").Err // the dialog goes with its request
			return nil, uncertain(fmt.Sprintf("%s.%s: the portal's dialog was not answered within %v; it may still be open, so answer or close it before asking again", iface, method, portalWait))
		}
	}
}

// portalResponse is what a Response code means (the portal's codes: 0 granted, 1 declined, 2 ended otherwise).
func portalResponse(what string, code uint32, waited time.Duration) error {
	switch {
	case code == 0:
		return nil
	case code == 1:
		return refusalf(codePermDenied, "%s was declined: someone chose Deny or closed the dialog (if a Deny was remembered, reset it in the desktop's privacy settings)", what)
	case waited >= portalPatience:
		return refusalf(codePermDenied, "%s: the portal stopped waiting for an answer to its dialog after %v; ask again once someone can answer it", what, waited.Round(time.Second))
	}
	return refusalf(codePermDenied, "%s ended without a result (response %d): the portal shows one dialog at a time, so one left open by an earlier request is the usual cause (answer it, or wait 25 s for the portal to close it); otherwise its backend failed", what, code)
}

func portalRestoreTokenPath() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "open-computer-use", "remote-desktop-restore-token")
}

// ensureSession starts a RemoteDesktop session with keyboard and pointer, plus a monitor ScreenCast source so pointer
// positions can be absolute, then leads with a Shift tap and leadSettle (a fresh session drops its first key).
func (p *portalBackend) ensureSession() error {
	if p.session != "" {
		return nil
	}
	session, err := p.createSession()
	if err != nil {
		return err
	}
	if err := p.selectDevices(session); err != nil {
		return err
	}
	// The ScreenCast source is optional: without it, pointer moves are relative.
	_, _ = p.request(portalScreenCast, "SelectSources", func(token string) []any {
		return []any{session, map[string]dbus.Variant{"handle_token": dbus.MakeVariant(token),
			"types": dbus.MakeVariant(uint32(1)), "multiple": dbus.MakeVariant(true)}} // monitors
	})
	if err := p.start(session); err != nil {
		return err
	}
	p.session = session
	for _, down := range []bool{true, false} {
		if err := p.keysym(keysymShiftL, down); err != nil {
			return err
		}
	}
	time.Sleep(leadSettle)
	return nil
}

func (p *portalBackend) createSession() (dbus.ObjectPath, error) {
	results, err := p.request(portalRemote, "CreateSession", func(token string) []any {
		return []any{map[string]dbus.Variant{"handle_token": dbus.MakeVariant(token), "session_handle_token": dbus.MakeVariant(portalToken())}}
	})
	if err != nil {
		return "", err
	}
	switch v := results["session_handle"].Value().(type) {
	case string:
		return dbus.ObjectPath(v), nil
	case dbus.ObjectPath:
		return v, nil
	}
	return "", errors.New("RemoteDesktop.CreateSession returned no session handle")
}

func (p *portalBackend) selectDevices(session dbus.ObjectPath) error {
	restore, _ := os.ReadFile(portalRestoreTokenPath())
	_, err := p.request(portalRemote, "SelectDevices", func(token string) []any {
		options := map[string]dbus.Variant{"handle_token": dbus.MakeVariant(token),
			"types": dbus.MakeVariant(uint32(1 | 2)), "persist_mode": dbus.MakeVariant(uint32(2))} // keyboard | pointer
		if saved := strings.TrimSpace(string(restore)); saved != "" {
			options["restore_token"] = dbus.MakeVariant(saved)
		}
		return []any{session, options}
	})
	return err
}

func (p *portalBackend) start(session dbus.ObjectPath) error {
	started, err := p.request(portalRemote, "Start", func(token string) []any {
		return []any{session, "", map[string]dbus.Variant{"handle_token": dbus.MakeVariant(token)}}
	})
	if err != nil {
		return err
	}
	// GNOME's dialog shares the screen without input unless "Allow Remote Interaction" is ticked; such a grant must
	// not be remembered either.
	if devices, _ := started["devices"].Value().(uint32); devices&3 != 3 {
		_ = p.call(session, "org.freedesktop.portal.Session.Close").Err
		_ = os.Remove(portalRestoreTokenPath())
		return refusal(codePermDenied, `the Remote Desktop permission was granted without keyboard and pointer: tick "Allow Remote Interaction" in the dialog, then press Share`)
	}
	if token, _ := started["restore_token"].Value().(string); token != "" {
		path := portalRestoreTokenPath()
		_ = os.MkdirAll(filepath.Dir(path), 0o700)
		_ = os.WriteFile(path, []byte(token), 0o600)
	}
	p.streams = parsePortalStreams(started["streams"])
	return nil
}

func parsePortalStreams(value dbus.Variant) []portalStream {
	var raw []struct {
		NodeID     uint32
		Properties map[string]dbus.Variant
	}
	if value.Value() == nil || dbus.Store([]any{value.Value()}, &raw) != nil {
		return nil
	}
	streams := make([]portalStream, 0, len(raw))
	for _, item := range raw {
		stream := portalStream{NodeID: item.NodeID}
		if pos, ok := item.Properties["position"]; ok {
			var xy struct{ X, Y int32 }
			if dbus.Store([]any{pos.Value()}, &xy) == nil {
				stream.X, stream.Y = int(xy.X), int(xy.Y)
			}
		}
		if size, ok := item.Properties["size"]; ok {
			var wh struct{ W, H int32 }
			if dbus.Store([]any{size.Value()}, &wh) == nil {
				stream.W, stream.H = int(wh.W), int(wh.H)
			}
		}
		streams = append(streams, stream)
	}
	return streams
}

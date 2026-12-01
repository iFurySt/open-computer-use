package main

// Reaching the accessibility bus: finding its address, connecting with every step bounded, and connecting again
// after the bus went away. Each way of finding the bus that fails says which stage it reached.

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// connectTimeout bounds each step of reaching the bus (address lookup, authentication, hello): a silent session or
// accessibility bus otherwise hangs the first request for ever.
const connectTimeout = 3 * time.Second

// The shared client. A failure is never kept: the next request connects again, so a bus that came up late or
// restarted is picked up by a long-lived server without its own restart.
var atspiShared struct {
	sync.Mutex
	client *atspiClient
}

func sharedATSPI() (*atspiClient, error) {
	atspiShared.Lock()
	client, fresh := atspiShared.client, false
	if client == nil || !client.conn.Connected() {
		var err error
		if client, err = connectATSPI(); err != nil {
			atspiShared.Unlock()
			return nil, err
		}
		atspiShared.client, fresh = client, true
	}
	atspiShared.Unlock()
	if fresh {
		// A listener registered before the first read: until one is, Chromium frames never read ACTIVE and a destroyed
		// GTK3 object lingers 8 s instead of under 1 ms.
		changes.start()
	}
	return client, nil
}

func connectATSPI() (*atspiClient, error) {
	address, err := accessibilityBusAddress()
	if err != nil {
		return nil, err
	}
	conn, err := dbus.Dial(address)
	if err != nil {
		return nil, refusalf(codeStateUnavailable, "cannot connect to the accessibility bus at %s: %v (the bus launcher exited; sign in again or run /usr/libexec/at-spi-bus-launcher)", address, err)
	}
	if err := bounded(conn, func() error { return conn.Auth(nil) }); err != nil {
		return nil, refusalf(codeStateUnavailable, "the accessibility bus at %s did not authenticate this process: %v", address, err)
	}
	if err := bounded(conn, conn.Hello); err != nil {
		return nil, refusalf(codeStateUnavailable, "the accessibility bus at %s did not answer hello: %v", address, err)
	}
	return &atspiClient{conn: conn, pids: map[string]int{}, screenOK: map[string]bool{},
		serial: map[string]*sync.Mutex{}, toolkits: map[string]string{}, silent: map[string]time.Time{}, names: map[string]string{},
		read: map[atspiRef]bool{}, clean: map[atspiRef]int{}}, nil
}

// bounded runs a step that takes no context (Auth, Hello) and closes conn when it has not returned within
// connectTimeout, which ends the step with an error.
func bounded(conn *dbus.Conn, step func() error) error {
	timer := time.AfterFunc(connectTimeout, func() { conn.Close() })
	err := step()
	if !timer.Stop() {
		return fmt.Errorf("no answer within %v", connectTimeout)
	}
	if err != nil {
		conn.Close()
	}
	return err
}

// accessibilityBusAddress finds the AT-SPI bus the way libatspi does: an explicit AT_SPI_BUS_ADDRESS, then
// org.a11y.Bus on the session bus (which also starts the bus launcher on demand), then the AT_SPI_BUS property on
// the X root window. Each way that fails says which stage it reached.
func accessibilityBusAddress() (string, error) {
	if value := strings.TrimSpace(os.Getenv("AT_SPI_BUS_ADDRESS")); value != "" {
		return value, nil
	}
	address, sessionErr := sessionAccessibilityBus()
	if sessionErr == nil {
		return address, nil
	}
	if address := x11AccessibilityBusAddress(); address != "" {
		return address, nil
	}
	var typed *toolError
	if errors.As(sessionErr, &typed) && typed.code == codeNotSupported {
		return "", sessionErr
	}
	return "", refusalf(codeStateUnavailable, "Linux runtime requires an active desktop session with the AT-SPI accessibility bus (%v). Sign in to a desktop session, or check that at-spi2-core is installed and accessibility is enabled (gsettings set org.gnome.desktop.interface toolkit-accessibility true)", sessionErr)
}

// sessionAccessibilityBus asks the session bus's org.a11y.Bus for the accessibility bus address.
func sessionAccessibilityBus() (string, error) {
	session, err := privateSessionBus()
	if err != nil {
		return "", err
	}
	defer session.Close()
	ctx, cancel := contextWithTimeout(connectTimeout)
	defer cancel()
	var address string
	err = session.Object("org.a11y.Bus", "/org/a11y/bus").CallWithContext(ctx, "org.a11y.Bus.GetAddress", 0).Store(&address)
	var reply dbus.Error
	switch {
	case err == nil && address != "":
		return address, nil
	case errors.As(err, &reply) && reply.Name == "org.freedesktop.DBus.Error.ServiceUnknown":
		return "", refusal(codeNotSupported, "the session has no org.a11y.Bus service: at-spi2-core is not installed (install at-spi2-core)")
	case errors.As(err, &reply) && strings.HasPrefix(reply.Name, "org.freedesktop.DBus.Error.Spawn."):
		return "", refusalf(codeStateUnavailable, "at-spi2-core is installed but its bus launcher failed to start (%s)", reply.Name)
	case err == nil:
		return "", errors.New("org.a11y.Bus answered an empty address")
	}
	return "", fmt.Errorf("org.a11y.Bus.GetAddress failed: %v", err)
}

// privateSessionBus is a connection of our own to the session bus, every step bounded; the caller closes it.
func privateSessionBus() (*dbus.Conn, error) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		return nil, errors.New("DBUS_SESSION_BUS_ADDRESS is not set")
	}
	session, err := dbus.SessionBusPrivate()
	if err != nil {
		return nil, fmt.Errorf("the session bus is unreachable: %v", err)
	}
	if err := bounded(session, func() error { return session.Auth(nil) }); err != nil {
		return nil, fmt.Errorf("the session bus did not authenticate this process: %v", err)
	}
	if err := bounded(session, session.Hello); err != nil {
		return nil, fmt.Errorf("the session bus did not answer hello: %v", err)
	}
	return session, nil
}

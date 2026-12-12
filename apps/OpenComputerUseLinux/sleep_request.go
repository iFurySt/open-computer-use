package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"syscall"

	"github.com/godbus/dbus/v5"
)

// logind keeps the inhibitor until the last copy of the returned FD closes.
func acquireSleepRequest(options sleepOptions) (func(), error) {
	var locks []string
	if options.idle {
		locks = append(locks, "sleep")
	}
	if options.lid {
		locks = append(locks, "handle-lid-switch")
	}
	conn, err := dbus.SystemBusPrivate()
	if err != nil {
		return nil, fmt.Errorf("logind system bus: %w", err)
	}
	defer conn.Close()
	if err := bounded(conn, func() error { return conn.Auth(nil) }); err != nil {
		return nil, fmt.Errorf("system bus authentication: %w", err)
	}
	if err := bounded(conn, conn.Hello); err != nil {
		return nil, fmt.Errorf("system bus hello: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()
	manager := conn.Object("org.freedesktop.login1", "/org/freedesktop/login1")
	var result any
	if err := manager.CallWithContext(ctx, "org.freedesktop.login1.Manager.Inhibit", 0,
		strings.Join(locks, ":"), "Open Computer Use", "Prevent sleep during computer use", "block").Store(&result); err != nil {
		return nil, fmt.Errorf("logind sleep inhibitor: %w", err)
	}
	fd, ok := result.(dbus.UnixFD)
	if !ok || fd < 0 {
		return nil, fmt.Errorf("logind returned no sleep inhibitor file descriptor")
	}
	syscall.CloseOnExec(int(fd))
	inhibitor := os.NewFile(uintptr(fd), "logind-sleep-inhibitor")
	return func() { inhibitor.Close() }, nil
}

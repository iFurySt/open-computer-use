package main

import (
	"io"
	"os"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestLogindSleepRequestLifetime(t *testing.T) {
	for _, tc := range []struct {
		options sleepOptions
		want    string
	}{
		{sleepOptions{idle: true}, "sleep"},
		{sleepOptions{lid: true}, "handle-lid-switch"},
		{sleepOptions{idle: true, lid: true}, "sleep:handle-lid-switch"},
	} {
		t.Run(tc.want, func(t *testing.T) { checkLogind(t, tc.options, tc.want) })
	}
}

func checkLogind(t *testing.T, options sleepOptions, want string) {
	bus := startFakeBus(t, "")
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", bus.address)
	server := bus.conn(t)
	if _, err := server.RequestName("org.freedesktop.login1", 0); err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	inhibit := func(what, who, why, mode string) (dbus.UnixFD, *dbus.Error) {
		if what != want || mode != "block" || who == "" || why == "" {
			t.Errorf("unexpected inhibitor: %q %q %q %q", what, who, why, mode)
		}
		return dbus.UnixFD(writer.Fd()), nil
	}
	if err := server.ExportMethodTable(map[string]any{"Inhibit": inhibit},
		"/org/freedesktop/login1", "org.freedesktop.login1.Manager"); err != nil {
		t.Fatal(err)
	}
	release, err := acquireSleepRequest(options)
	if err != nil {
		t.Fatal(err)
	}
	writer.Close()
	// Only the client should still hold the write end after the RPC.
	done := make(chan error, 1)
	go func() { _, err := reader.Read(make([]byte, 1)); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("inhibitor released too early: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if err != io.EOF {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("inhibitor leaked")
	}
}

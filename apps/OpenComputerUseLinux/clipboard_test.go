package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fakeTool(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWlCopyReturnsWhileItsServerLives(t *testing.T) {
	tool := fakeTool(t, `cat >/dev/null; (sleep 20 &) ; exit 0`)
	start := time.Now()
	if err := wlCopy(tool, "text"); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > clipboardWait {
		t.Fatalf("wl-copy took %v", took)
	}
}

func TestWlPasteFailuresAreToldApart(t *testing.T) {
	empty := fakeTool(t, `echo "Nothing is copied" >&2; exit 1`)
	if text, err := wlPaste(empty); err != nil || text != "" {
		t.Fatalf("empty clipboard: %q %v", text, err)
	}
	broken := fakeTool(t, `echo "Failed to connect to a Wayland server: No such file or directory" >&2; exit 1`)
	if _, err := wlPaste(broken); err == nil {
		t.Fatal("a missing Wayland server read as an empty clipboard")
	}
	stopped := fakeTool(t, `sleep 20`)
	start := time.Now()
	if _, err := wlPaste(stopped); err == nil || time.Since(start) > clipboardWait+time.Second {
		t.Fatalf("a wl-paste that never answers: %v after %v", err, time.Since(start))
	}
}

func TestX11ClipboardRestoreInPlaceRespectsOwnership(t *testing.T) {
	c := &x11Clipboard{}
	orig := "pasted"
	lost := make(chan struct{})
	c.owned = &orig
	c.lost = lost

	if !c.restoreInPlace(lost, "user-clipboard", false) {
		t.Fatal("expected restoreInPlace to succeed while still owning selection")
	}
	if c.owned == nil || *c.owned != "user-clipboard" {
		t.Fatalf("expected restored text %q, got %v", "user-clipboard", c.owned)
	}

	// Simulate another client taking CLIPBOARD ownership.
	c.lose()
	if c.restoreInPlace(lost, "stale-restore", false) {
		t.Fatal("restoreInPlace must not clobber after selection ownership was lost")
	}
}

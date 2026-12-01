package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T16: a process of this user running under the asked name, but not on the bus, is named with what its engine needs
// (a Chromium browser: the renderer accessibility flag), instead of "not found".
func TestOffBusAppIsNamedWithWhatItNeeds(t *testing.T) {
	proc, programs := t.TempDir(), t.TempDir()
	browser := fakeProgram(programs, "chromium", "icudtl.dat")
	fake := func(pid, comm, argv0, exe string) {
		dir := filepath.Join(proc, pid)
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "comm"), []byte(comm+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "cmdline"), []byte(argv0+"\x00--flag\x00"), 0o644)
		_ = os.Symlink(exe, filepath.Join(dir, "exe"))
	}
	fake("41", "bash", "/bin/bash", "/bin/bash")
	fake("42", "chromium", browser, browser)
	pid, exe, ok := offBus(proc, "Chromium", nil)
	if !ok || pid != 42 || exe != browser {
		t.Fatalf("offBus = %d %q %v", pid, exe, ok)
	}
	err := offBusRefusal("Chromium", pid, exe)
	var typed *toolError
	if !errors.As(err, &typed) || typed.code != codeStateUnavailable || !strings.Contains(err.Error(), "--force-renderer-accessibility") {
		t.Fatalf("refusal = %v", err)
	}
	if _, _, ok := offBus(proc, "gedit", nil); ok {
		t.Fatal("a name no process has was found")
	}
	if pid, _, ok := offBus(proc, "Text Editor", []string{"bash"}); !ok || pid != 41 {
		t.Fatalf("a desktop entry's program name: %d %v", pid, ok)
	}
	// Debian's Firefox runs as firefox-esr, and "firefox" finds it on the bus (its name there is Firefox).
	fake("43", "firefox-esr", "/usr/lib/firefox-esr/firefox-esr", "/usr/lib/firefox-esr/firefox-esr")
	if pid, _, ok := offBus(proc, "firefox", nil); !ok || pid != 43 {
		t.Fatalf("a packaged edition of the program: %d %v", pid, ok)
	}
	if _, _, ok := offBus(proc, "fire", nil); ok {
		t.Fatal("part of a program's name was taken for it")
	}
}

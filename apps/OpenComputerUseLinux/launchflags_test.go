package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A Chromium browser and an Electron app are told apart by the files beside their binaries, never by name.
func TestChromiumEngineByTheFilesBesideTheBinary(t *testing.T) {
	dir := t.TempDir()
	browser, editor := fakeProgram(dir, "browser", "icudtl.dat"), fakeProgram(dir, "editor", "icudtl.dat", "resources/app.asar")
	plain := filepath.Join(dir, "plain")
	_ = os.WriteFile(plain, []byte("\x7fELF"), 0o755)
	for _, c := range []struct {
		program            string
		chromium, electron bool
	}{{browser, true, false}, {editor, true, true}, {plain, false, false}, {filepath.Join(dir, "missing"), false, false}} {
		if chromium, electron := chromiumEngine(c.program); chromium != c.chromium || electron != c.electron {
			t.Errorf("%s = chromium %v, electron %v; want %v, %v", filepath.Base(c.program), chromium, electron, c.chromium, c.electron)
		}
	}
}

// fakeProgram is an executable named name in its own directory, with files beside it.
func fakeProgram(dir, name string, files ...string) string {
	home := filepath.Join(dir, name)
	for _, file := range files {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(home, file)), 0o755)
		_ = os.WriteFile(filepath.Join(home, file), nil, 0o644)
	}
	binary := filepath.Join(home, name)
	_ = os.WriteFile(binary, []byte("\x7fELF"), 0o755)
	return binary
}

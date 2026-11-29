package main

// Chromium-engine apps: ACCESSIBILITY_ENABLED=1 alone puts a Chromium browser on the accessibility bus with no
// windows, so it has to be started with --force-renderer-accessibility, which an app found off the bus is told. The
// engine is told by its files, never by an app's name: Chromium and Electron ship icudtl.dat beside the binary, and
// Electron its app under resources/.

import (
	"os"
	"os/exec"
	"path/filepath"
)

// chromiumEngine tells whether the program is a Chromium browser or an Electron app by the files beside its real
// binary: the program's own directory, its parent (VS Code's bin/code wrapper) or, for a wrapper script, the
// directory a distribution's wrapper runs it from (/usr/lib/<name>, Debian's chromium).
func chromiumEngine(program string) (chromium, electron bool) {
	path, err := exec.LookPath(program)
	if err != nil {
		return false, false
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	dirs := []string{filepath.Dir(path), filepath.Dir(filepath.Dir(path))}
	if head := readHead(path, 2); head == "#!" {
		dirs = append(dirs, filepath.Join("/usr/lib", filepath.Base(path)))
	}
	for _, dir := range dirs {
		if _, err := os.Stat(filepath.Join(dir, "icudtl.dat")); err != nil {
			continue
		}
		for _, app := range []string{"resources/app.asar", "resources/app", "resources/default_app.asar"} {
			if _, err := os.Stat(filepath.Join(dir, app)); err == nil {
				return true, true
			}
		}
		return true, false
	}
	return false, false
}

func readHead(path string, n int) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	buf := make([]byte, n)
	got, _ := file.Read(buf)
	return string(buf[:got])
}

package main

// An app that runs but is not on the accessibility bus is named as such, with what keeps it off, rather than read as
// not running: a second copy launched beside it would hand off to it and change nothing.

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// offBus is a process of this user whose name is query, or nothing; procRoot is /proc. A packaged edition counts:
// Debian's Firefox runs as firefox-esr, which a query for firefox finds on the bus (as Firefox) once it has joined.
func offBus(procRoot, query string, names []string) (int, string, bool) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return 0, "", false
	}
	asked := strings.ToLower(strings.TrimSpace(query))
	want := map[string]bool{asked: true}
	for _, name := range names {
		if name != "" {
			want[strings.ToLower(name)] = true
		}
	}
	named := func(name string) bool {
		name = strings.ToLower(strings.TrimSpace(name))
		return want[name] || asked != "" && strings.HasPrefix(name, asked+"-")
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == os.Getpid() || !ownedByUs(filepath.Join(procRoot, entry.Name())) {
			continue
		}
		comm, _ := os.ReadFile(filepath.Join(procRoot, entry.Name(), "comm"))
		cmdline, _ := os.ReadFile(filepath.Join(procRoot, entry.Name(), "cmdline"))
		argv0, _, _ := strings.Cut(string(cmdline), "\x00")
		if named(string(comm)) || argv0 != "" && named(filepath.Base(argv0)) {
			exe, _ := os.Readlink(filepath.Join(procRoot, entry.Name(), "exe"))
			return pid, exe, true
		}
	}
	return 0, "", false
}

func ownedByUs(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid()
}

// offBusApp is the refusal for an app that runs but is not on the bus: one that is starting joins it a moment later.
type offBusApp struct{ error }

func (o offBusApp) Unwrap() error { return o.error }

// offBusRefusal says the app runs off the bus, and what its toolkit needs to join.
func offBusRefusal(query string, pid int, exe string) error {
	chromium, electron := false, false
	if exe != "" {
		chromium, electron = chromiumEngine(exe)
	}
	why := "an app started before the accessibility bus never joins it, so restart it; a Qt app also needs QT_ACCESSIBILITY=1, and a Flatpak or snap app a sandbox that shares the bus"
	switch {
	case electron:
		why = "an Electron app joins without a flag; restart it (with --no-sandbox where its chrome-sandbox is not setuid)"
	case chromium:
		why = "a Chromium browser joins only when started with --force-renderer-accessibility (ACCESSIBILITY_ENABLED=1 alone puts it on the bus with no windows); quit it and open it again from here"
	}
	return offBusApp{refusal(codeStateUnavailable, fmt.Sprintf("%s is running (pid %d) but not on the accessibility bus: one that started a moment ago may still be joining; otherwise %s (nothing was sent)", query, pid, why))}
}

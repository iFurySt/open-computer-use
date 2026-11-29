package main

// Whether an object and its app are still there and answering. GTK3 and Chromium objects keep answering with their
// old values for 16-17 s after they are destroyed, so an answer alone proves nothing; a
// stopped or blocked app answers nothing, so it is found out before a read waits on it (F:722-727).

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// present is whether the object is still in its app: it answers, is not DEFUNCT, and its parent still lists it. The
// parent's own child list stops naming a destroyed object at once, in GTK3, GTK4, Qt and Chromium alike. A listing
// that cannot be read proves nothing; a read the app leaves unanswered is an error, never absence.
func (a *accessible) present() (bool, error) {
	states, err := a.statesRead()
	if err != nil {
		switch busKindOf(err) {
		case busAppGone, busObjectGone:
			return false, nil
		}
		return false, readError("checking the element", err)
	}
	if states.has(stateDefunct) {
		return false, nil
	}
	parent := a.Parent()
	if parent == nil {
		return true, nil
	}
	if index := a.IndexInParent(); index >= 0 {
		if child := parent.ChildAt(index); child != nil && child.ref() == a.ref() {
			return true, nil
		}
	}
	// GTK4 lists and Chromium can number a child differently from its place in the list: the list decides.
	if parent.ChildCount() > maxEnumeratedChildren {
		return true, nil
	}
	var refs []atspiRef
	if err := parent.call(atspiPrefix + "Accessible.GetChildren").Store(&refs); err != nil {
		return true, nil
	}
	for _, ref := range refs {
		if ref == a.ref() {
			return true, nil
		}
	}
	return false, nil
}

// isPresent is present with an unreadable answer counted as gone, for the places that only choose between a live
// object and looking again.
func (a *accessible) isPresent() bool {
	ok, err := a.present()
	return ok && err == nil
}

// --- processes ----------------------------------------------------------------

// appProbeWait bounds the read that tells an answering app from a blocked one. Healthy reads take 1.3-4.4 ms; no
// healthy app left a read unanswered in 330 under 6 busy processes, nor two in a row in 40 passes under 3 busy
// processes per core; a blocked main loop leaves both.
const appProbeWait = 300 * time.Millisecond

// procStat is a process's scheduler state and start time from /proc/<pid>/stat. The start time (field 22, clock
// ticks since boot) with the pid names one process for its whole life: a pid is reused, the pair is not.
func procStat(pid int) (state byte, start uint64, ok bool) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, 0, false
	}
	// The command name may hold spaces and parentheses: the fields start after the last ")".
	text := string(raw)
	fields := strings.Fields(text[strings.LastIndexByte(text, ')')+1:])
	if len(fields) < 20 {
		return 0, 0, false
	}
	start, err = strconv.ParseUint(fields[19], 10, 64)
	return fields[0][0], start, err == nil
}

// procName is the kernel's name for the process, what a stopped app is listed by.
func procName(pid int) string {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// sameProcess is whether pid is still the process that started at start.
func sameProcess(pid int, start uint64) bool {
	if pid <= 0 || start == 0 {
		return true
	}
	_, now, ok := procStat(pid)
	return ok && now == start
}

// probeApp reads an app root's name the way every app lookup does, and says why the app cannot be used when it
// cannot: "stopped" (the kernel says so, so no read is sent) or "not answering" (two short reads in a row went
// unanswered: one, when its last request already did). An answer clears the process's silence (atspiClient.ask).
// Every app lookup probes every app, so a hung one cost each tool call two waits.
func (c *atspiClient) probeApp(app *accessible, pid int) (name, unresponsive string) {
	if state, _, ok := procStat(pid); ok && (state == 'T' || state == 't') {
		return c.lastName(app.Dest, pid), "stopped"
	}
	// A Qt process takes one request at a time (serialLock); its toolkit is not asked here, where the app may not
	// answer: a process not known to be Qt yet is asked unserialized, as its first request always was.
	c.mu.Lock()
	lock := c.serial[app.Dest]
	c.mu.Unlock()
	if lock != nil {
		lock.Lock()
		defer lock.Unlock()
	}
	tries := 2
	if c.isSilent(app.Dest) {
		tries = 1
	}
	for try := 0; try < tries; try++ {
		var value dbus.Variant
		err := c.ask(app.Dest, app.Path, appProbeWait, "org.freedesktop.DBus.Properties.Get", atspiPrefix+"Accessible", "Name").Store(&value)
		if !unanswered(err) {
			name, _ = value.Value().(string)
			c.mu.Lock()
			c.names[app.Dest] = name
			c.mu.Unlock()
			return name, ""
		}
	}
	return c.lastName(app.Dest, pid), "not answering"
}

// lastName is the name the app last answered with, else the kernel's name for it.
func (c *atspiClient) lastName(dest string, pid int) string {
	c.mu.Lock()
	name, ok := c.names[dest]
	c.mu.Unlock()
	if ok && name != "" {
		return name
	}
	return procName(pid)
}

// requireAnswering refuses an app that cannot answer, before anything is sent to it.
func requireAnswering(app appInfo) error {
	if app.unresponsive == "" {
		return nil
	}
	return refusalf(codeAppUnresponsive, "%s (pid %d) is %s, so nothing was sent; try again once it responds", app.name, app.pid, app.unresponsive)
}

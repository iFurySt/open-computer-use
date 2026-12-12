package main

// Multi-window enumeration and window_id targeting for Linux (parity with
// macOS #124 and Windows #206): list_windows returns JSON for an app's windows
// without launching, activating, or raising it, and resolveTargetWindow binds
// get_app_state and subsequent actions strictly to the requested window_id.

import (
	"encoding/json"

	"github.com/jezek/xgb/xproto"
)

type listedWindowBounds struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type listedWindowEntry struct {
	WindowID  int                 `json:"window_id"`
	Title     string              `json:"title"`
	Subrole   string              `json:"subrole"`
	Focused   bool                `json:"focused"`
	Minimized bool                `json:"minimized"`
	Modal     bool                `json:"modal,omitempty"`
	Bounds    *listedWindowBounds `json:"bounds,omitempty"`
}

func listWindowsJSON(client *atspiClient, appQuery string) (string, error) {
	app, err := resolveApp(client, appQuery)
	if err != nil {
		return "", err
	}
	entries := listAppWindowEntries(client, app)
	encoded, err := json.Marshal(map[string]any{"windows": entries})
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func listAppWindowEntries(client *atspiClient, app appInfo) []listedWindowEntry {
	entries := []listedWindowEntry{}
	if app.node == nil {
		return entries
	}
	var activeX xproto.Window
	var xWindows []x11Window
	if !isWaylandSession() {
		if x, err := sharedX11(); err == nil {
			activeX = x.ActiveWindow()
			xWindows = x.Windows()
		}
	}

	seen := map[atspiRef]bool{}
	ownXIDs := map[xproto.Window]bool{}
	appendWindow := func(win *accessible, ownerPID int) {
		if win == nil || isPopupWindow(win) {
			return
		}
		ref := win.ref()
		if seen[ref] {
			return
		}
		seen[ref] = true

		id := windows.idFor(win, ownerPID)
		if id > 0 {
			ownXIDs[xproto.Window(id)] = true
		}
		states := win.States()
		role := translateRole(win.RoleName(), states)
		subrole := role.subrole
		if subrole == "" {
			subrole = role.role
		}
		focused := states.has(stateActive) || (activeX != 0 && int(activeX) == id)
		entry := listedWindowEntry{
			WindowID:  id,
			Title:     win.Name(),
			Subrole:   subrole,
			Focused:   focused,
			Minimized: states.has(stateIconified),
			Modal:     states.has(stateModal),
		}
		if bounds := windowScreenFrame(win, ownerPID); bounds != nil && bounds.Width > 0 && bounds.Height > 0 {
			entry.Bounds = &listedWindowBounds{
				X: bounds.X,
				Y: bounds.Y,
				W: bounds.Width,
				H: bounds.Height,
			}
		}
		entries = append(entries, entry)
	}

	for _, win := range appWindows(app.node) {
		appendWindow(win, app.pid)
	}

	// Include foreign-PID transient dialogs (such as xdg-desktop-portal file choosers)
	// attached via WM_TRANSIENT_FOR to one of this app's X11 windows.
	if len(ownXIDs) > 0 && len(xWindows) > 0 {
		foreignPIDs := map[int]bool{}
		for _, xw := range xWindows {
			if xw.PID > 0 && xw.PID != app.pid && ownXIDs[xw.TransientFor] && xw.Bounds.Width > 0 && xw.Bounds.Height > 0 {
				foreignPIDs[xw.PID] = true
			}
		}
		if len(foreignPIDs) > 0 {
			for _, other := range listApps(client) {
				if !foreignPIDs[other.pid] || other.node == nil || other.unresponsive != "" {
					continue
				}
				for _, win := range appWindows(other.node) {
					id := windows.idFor(win, other.pid)
					for _, xw := range xWindows {
						if int(xw.ID) == id && ownXIDs[xw.TransientFor] {
							appendWindow(win, other.pid)
							break
						}
					}
				}
			}
		}
	}

	return entries
}

// resolveTargetWindow returns the app's requested window_id when windowID > 0,
// or falls back to mainWindowOf(app) when windowID == 0. Never silently falls
// back to another window when a specific windowID was requested.
func resolveTargetWindow(client *atspiClient, app appInfo, windowID int) (*accessible, error) {
	if windowID <= 0 {
		return mainWindowOf(app)
	}
	if app.node == nil {
		return nil, refusalf(codeStateUnavailable, "%s has no accessible windows", app.name)
	}
	for _, win := range appWindows(app.node) {
		if isPopupWindow(win) {
			continue
		}
		if windows.idFor(win, app.pid) == windowID {
			if !win.isPresent() {
				return nil, refusalf(codeStale, "window_id %d is gone. Call list_windows for %s's current windows.", windowID, app.name)
			}
			return win, nil
		}
	}

	// Check if windowID was previously registered (e.g., a portal dialog or another app's window).
	if ref, ok := windows.lookup(windowID); ok {
		node := client.node(ref.Dest, ref.Path)
		if node == nil || !node.isPresent() {
			return nil, refusalf(codeStale, "window_id %d is gone. Call list_windows for %s's current windows.", windowID, app.name)
		}
		ownerPID := windowOwnerPID(node, 0)
		if ownerPID == app.pid || isTransientDialogForApp(app, windowID) {
			return node, nil
		}
		return nil, refusalf(codeInvalidArgs, "window_id %d does not belong to %s. Call list_windows for %s's current windows.", windowID, app.name, app.name)
	}

	// Check if another running app currently owns this window_id.
	for _, other := range listApps(client) {
		if other.pid == app.pid || other.node == nil || other.unresponsive != "" {
			continue
		}
		for _, win := range appWindows(other.node) {
			if isPopupWindow(win) {
				continue
			}
			if windows.idFor(win, other.pid) == windowID {
				if isTransientDialogForApp(app, windowID) {
					return win, nil
				}
				return nil, refusalf(codeInvalidArgs, "window_id %d does not belong to %s. Call list_windows for %s's current windows.", windowID, app.name, app.name)
			}
		}
	}

	return nil, refusalf(codeStale, "window_id %d is gone. Call list_windows for %s's current windows.", windowID, app.name)
}

func isTransientDialogForApp(app appInfo, windowID int) bool {
	if isWaylandSession() || windowID <= 0 {
		return false
	}
	x, err := sharedX11()
	if err != nil {
		return false
	}
	all := x.Windows()
	var transientFor xproto.Window
	for _, xw := range all {
		if int(xw.ID) == windowID {
			transientFor = xw.TransientFor
			break
		}
	}
	if transientFor == 0 {
		return false
	}
	for _, xw := range all {
		if xw.ID == transientFor && xw.PID == app.pid {
			return true
		}
	}
	return false
}

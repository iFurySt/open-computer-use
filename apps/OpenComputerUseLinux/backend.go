package main

// The Linux runtime's operations, in process: app discovery, node reads and the
// actions over AT-SPI, with XTest / portal input as the fallback path.

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	objectReplacement = "￼"
	// readsInFlight is how many node reads a level of a walk keeps in flight, so the round trips overlap.
	readsInFlight = 32
	// notReadLine marks a node whose children did not come back (the app left the listing unanswered, or a window with
	// a size came back as itself alone): the tree there is not the whole tree.
	notReadLine = "(what this holds did not come back from the app: read it again)"
)

var desktopEnvOnce sync.Once

// applyDesktopEnvironment fills in XDG_RUNTIME_DIR, DBUS_SESSION_BUS_ADDRESS,
// DISPLAY and WAYLAND_DISPLAY from the signed-in desktop session when the
// runtime was started without them (from SSH or a bare agent process).
func applyDesktopEnvironment() {
	desktopEnvOnce.Do(func() {
		// A display the process already names decides the session: a display
		// variable found on some other process may belong to another session.
		hasDisplay := os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("XDG_SESSION_TYPE") != ""
		for _, item := range linuxRuntimeEnvironment(os.Environ()) {
			key, value, ok := strings.Cut(item, "=")
			if hasDisplay && (key == "DISPLAY" || key == "WAYLAND_DISPLAY" || key == "XDG_SESSION_TYPE") {
				continue
			}
			if ok && os.Getenv(key) == "" && value != "" {
				_ = os.Setenv(key, value)
			}
		}
	})
}

func atspiForRequest() (*atspiClient, error) {
	applyDesktopEnvironment()
	return sharedATSPI()
}

// runLinuxRequest runs one tool request in process. An action that went through is followed, unless the caller
// skips read-back, by the wait for its effect and a fresh snapshot of the app, so the result shows what it did.
func runLinuxRequest(request linuxRequest) (response *linuxResponse, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			response, err = nil, fmt.Errorf("Linux runtime failed: %v", recovered)
		}
	}()
	client, err := atspiForRequest()
	if err != nil {
		return nil, err
	}
	switch request.Tool {
	case "list_apps":
		text, err := listAppsText(client)
		if err != nil {
			return &linuxResponse{Error: err.Error()}, nil
		}
		return &linuxResponse{OK: true, Text: text}, nil
	case "list_windows":
		text, err := listWindowsJSON(client, request.App)
		if err != nil {
			return &linuxResponse{Error: err.Error()}, nil
		}
		return &linuxResponse{OK: true, Text: text}, nil
	case "get_app_state":
		snapshot, err := buildSnapshot(client, request)
		if err != nil {
			return &linuxResponse{Error: err.Error()}, nil
		}
		return &linuxResponse{OK: true, Snapshot: snapshot}, nil
	}
	watched := changes.start()
	at, err := resolveAction(client, request)
	if err != nil {
		return &linuxResponse{Error: err.Error()}, nil
	}
	since := changes.token(at.app.pid)
	if _, err := performResolved(at, request); err != nil {
		return &linuxResponse{Error: err.Error()}, nil
	}
	if request.SkipReadBack {
		return &linuxResponse{OK: true}, nil
	}
	effectAfter(at.app, since, watched)
	snapshot, err := buildSnapshot(client, linuxRequest{App: request.App, WindowID: request.WindowID, IncludeAX: request.IncludeAX,
		IncludeScreenshot: request.IncludeScreenshot, TextLimit: request.TextLimit,
		MaxTreeNodes: request.MaxTreeNodes, MaxTreeDepth: request.MaxTreeDepth})
	if err != nil {
		return &linuxResponse{Error: "The action was sent, but reading the app afterwards failed: " + err.Error()}, nil
	}
	return &linuxResponse{OK: true, Snapshot: snapshot}, nil
}

func limitText(value string, limit int) string {
	if limit < 0 || utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit]) + "..."
}

// cleanText drops the U+FFFC placeholders toolkits put where an embedded child
// sits in a container's text (Chromium does this on every web container).
func cleanText(value string) string {
	if !strings.Contains(value, objectReplacement) {
		return value
	}
	return strings.TrimSpace(strings.ReplaceAll(value, objectReplacement, ""))
}

// --- apps and windows -------------------------------------------------------

type appInfo struct {
	node *accessible
	name string
	pid  int
	// titleHint is set when the app was named by one of its window titles
	// ("LibreOffice Calc" in a soffice that also shows Writer): act in that window.
	titleHint string
	// unresponsive says why the app cannot answer now ("stopped", "not answering"), "" when it can.
	unresponsive string
	// start is the process's start time: with pid it names this process and no later one (procStat).
	start uint64
}

// helperProcesses are AT-SPI clients that are not apps a person uses: GNOME's
// X11 frame drawer carries every X11 window's title, input-method helpers, portals.
var helperProcesses = map[string]bool{"mutter-x11-frames": true, "ibus-x11": true, "ibus-extension-gtk3": true,
	"ibus-ui-gtk3": true, "xdg-desktop-portal-gtk": true, "xdg-desktop-portal-gnome": true, "gsd-xsettings": true,
	"evolution-alarm-notify": true, "gnome-shell-calendar-server": true}

// mainWindowOf is the window an app's actions go to: an active window (a dialog
// over a document included), else the window its name pointed at, else mainWindow's choice.
// buildsWebLazily is whether the app is a browser engine, whose web tree may appear only a while after accessibility
// is first asked for.
func buildsWebLazily(app appInfo) bool {
	if app.node == nil {
		return false
	}
	toolkit := strings.ToLower(app.node.ToolkitName())
	for _, engine := range []string{"chromium", "chrome", "gecko", "firefox", "webkit", "electron"} {
		if strings.Contains(toolkit, engine) {
			return true
		}
	}
	return false
}

func mainWindowOf(app appInfo) (*accessible, error) {
	window, err := chooseWindow(app)
	if err == nil {
		if dialog := dialogOver(app, window); dialog != nil {
			window = dialog
		}
		wakeWindow(window)
	}
	return window, err
}

// portalProcesses draw the file choosers and other dialogs apps ask the desktop
// portal for: the dialog is the app's, but its process is the portal's.
var portalProcesses = map[string]bool{"xdg-desktop-portal-gtk": true, "xdg-desktop-portal-gnome": true, "xdg-desktop-portal-kde": true}

var dialogRoles = map[string]bool{"dialog": true, "file chooser": true, "alert": true}

// dialogOver is a dialog open over window (a Save panel, an alert, a portal's
// file chooser): like a macOS sheet it is where the window's input goes until
// it closes. On X11 the dialog names its window (WM_TRANSIENT_FOR); elsewhere
// an active modal dialog counts. nil when there is none.
func dialogOver(app appInfo, window *accessible) *accessible {
	if app.node == nil || window == nil {
		return nil
	}
	var candidates []*accessible
	consider := func(owner *accessible, portal bool) {
		for _, child := range owner.Children() {
			if child.ref() == window.ref() {
				continue
			}
			states := child.States()
			if !states.has(stateShowing) && !states.has(stateActive) {
				continue
			}
			if portal || dialogRoles[child.RoleName()] || states.has(stateModal) {
				candidates = append(candidates, child)
			}
		}
	}
	consider(app.node, false)
	if !portalProcesses[app.name] {
		for _, process := range app.node.c.desktop().Children() {
			if portalProcesses[process.Name()] {
				consider(process, true)
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	// The active one first: a dialog over a dialog is the one in front.
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].States().has(stateActive) && !candidates[j].States().has(stateActive)
	})
	if x, err := sharedX11(); err == nil && !isWaylandSession() {
		windows := x.Windows()
		ownerPID, title := windowOwnerPID(window, app.pid), window.Name()
		owned := map[uint32]bool{}
		for _, w := range windows {
			if w.PID == ownerPID && w.Title == title {
				owned[uint32(w.ID)] = true
			}
		}
		for _, dialog := range candidates {
			pid, name := dialog.PID(), dialog.Name()
			for _, w := range windows {
				if w.PID == pid && w.Title == name && w.TransientFor != 0 && owned[uint32(w.TransientFor)] {
					return dialog
				}
			}
		}
		return nil
	}
	for _, dialog := range candidates {
		if states := dialog.States(); states.has(stateActive) && states.has(stateModal) {
			return dialog
		}
	}
	return nil
}

// wakeWindow wakes a tree that went dormant (Chromium, Electron): the window
// says it has children but hands out none until a screen reader's calls arrive.
func wakeWindow(window *accessible) {
	window.wake()
	if window.ChildCount() > 0 && window.ChildAt(0) == nil {
		for i := 0; i < 10 && window.ChildAt(0) == nil; i++ {
			time.Sleep(50 * time.Millisecond)
		}
	}
	settleLazyTree(window)
}

const (
	// A browser builds its tree after accessibility is first asked for: Chrome listed 1 child for 22 s to a bare
	// GetChildren poll while a full read gave 225, and VS Code grew from 17 to 288 nodes by 2.7 s. Ready is three
	// equal full counts 200 ms apart, within 70% of a 5 s budget.
	lazyTreePoll   = 200 * time.Millisecond
	lazyTreeBudget = 3500 * time.Millisecond
	lazyTreeCap    = 2000
	// A tree already this big at its first count was built before this process asked: one more equal count after
	// lazyTreeRecheck settles it. Every first read of Firefox waited the three counts 200 ms apart (454 of a
	// 560 ms opening read) for a tree that had been whole for minutes; Chrome's and VS Code's unbuilt trees
	// counted 1 and 17
	lazyTreeBuilt   = 150
	lazyTreeRecheck = 50 * time.Millisecond
)

// settleLazyTree waits, the first time a browser window is read, until a full count of its nodes stops changing.
func settleLazyTree(window *accessible) {
	if !buildsWebLazily(appInfo{node: window.c.node(window.Dest, atspiRootPath)}) || !window.c.firstRead(window.ref()) {
		return
	}
	if first := countNodes(window, lazyTreeCap); first >= lazyTreeBuilt {
		time.Sleep(lazyTreeRecheck)
		if countNodes(window, lazyTreeCap) == first {
			return
		}
	}
	last, same := -1, 0
	for deadline := time.Now().Add(lazyTreeBudget); same < 2 && time.Now().Before(deadline); {
		count := countNodes(window, lazyTreeCap)
		if count == last {
			same++
		} else {
			last, same = count, 0
		}
		if same < 2 {
			time.Sleep(lazyTreePoll)
		}
	}
}

// countNodes counts the nodes under root, up to limit, a level at a time with the level's reads in flight together.
func countNodes(root *accessible, limit int) int {
	count, level := 0, []*accessible{root}
	for len(level) > 0 && count < limit {
		count += len(level)
		lists := make([][]*accessible, len(level))
		var wg sync.WaitGroup
		gate := make(chan struct{}, readsInFlight)
		for i, node := range level {
			wg.Add(1)
			gate <- struct{}{}
			go func(i int, node *accessible) {
				defer wg.Done()
				defer func() { <-gate }()
				lists[i] = node.Children()
			}(i, node)
		}
		wg.Wait()
		var next []*accessible
		for _, list := range lists {
			next = append(next, list...)
		}
		level = next
	}
	return count
}

func chooseWindow(app appInfo) (*accessible, error) {
	if app.titleHint != "" {
		hint := strings.ToLower(app.titleHint)
		var match *accessible
		for _, child := range app.node.Children() {
			states := child.States()
			if states.has(stateActive) && states.has(stateModal) {
				return child, nil
			}
			if match == nil && strings.Contains(strings.ToLower(child.Name()), hint) {
				match = child
			}
		}
		if match != nil {
			// A dialog the document opened is active over it: that is where input goes.
			if window, err := mainWindow(app.node); err == nil && window.States().has(stateActive) && window.Name() != match.Name() && windowRoles[window.RoleName()] && window.RoleName() != "frame" && !isPopupWindow(window) {
				return window, nil
			}
			return match, nil
		}
	}
	return mainWindow(app.node)
}

// windowOwnerPID is the process that draws the window: the app's, or a
// portal's for a dialog it shows for the app.
func windowOwnerPID(window *accessible, pid int) int {
	if window != nil {
		if owner := window.PID(); owner > 0 {
			return owner
		}
	}
	return pid
}

// isPopupWindow is an untitled plain window: a menu, drop-down or tooltip
// toolkits put in a toplevel of its own.
func isPopupWindow(window *accessible) bool {
	return window.RoleName() == "window" && strings.TrimSpace(window.Name()) == ""
}

var windowRoles = map[string]bool{"frame": true, "window": true, "dialog": true, "alert": true, "file chooser": true}

// listApps reads every app the registry lists, each probed at once so a stopped or blocked app costs its probe and
// not every caller's full wait.
func listApps(client *atspiClient) []appInfo {
	apps, _ := listedApps(client)
	return apps
}

// listedApps is listApps, and whether no list of apps came back at all (no list, not "no apps").
func listedApps(client *atspiClient) ([]appInfo, bool) {
	roots, unanswered := appRoots(client)
	found := make([]appInfo, len(roots))
	var wg sync.WaitGroup
	for i, root := range roots {
		wg.Add(1)
		go func(i int, root *accessible) {
			defer wg.Done()
			pid := root.PID()
			name, unresponsive := client.probeApp(root, pid)
			_, start, _ := procStat(pid)
			found[i] = appInfo{node: root, name: name, pid: pid, unresponsive: unresponsive, start: start}
		}(i, root)
	}
	wg.Wait()
	apps := found[:0]
	for _, app := range found {
		if app.name != "" && !helperProcesses[app.name] {
			apps = append(apps, app)
		}
	}
	return apps, unanswered
}

// registryWait is how long the registry may take to list the apps before they are read off the bus itself: it
// answers in about a millisecond, and stalls while it waits on an app that has stopped (at-spi2-registryd waited 11 s
// on a SIGSTOPped app's reply in the end-to-end suite, and every app lookup in that time found none). A registry that
// missed it is not asked again for registryRest: each lookup in a stall paid the wait (two refusals took 1.5 s).
const (
	registryWait = 100 * time.Millisecond
	registryRest = time.Second
)

// registryStalled is when the registry last missed registryWait (unix nanoseconds; 0: never).
var registryStalled atomic.Int64

// appRoots is every app's root: the registry's list, else every connection on the accessibility bus but the registry
// and this one (a connection that is no app answers the probe with no name and is dropped). unanswered: neither came
// back.
func appRoots(client *atspiClient) ([]*accessible, bool) {
	var refs []atspiRef
	if time.Since(time.Unix(0, registryStalled.Load())) > registryRest {
		err := client.desktop().callWithin(registryWait, atspiPrefix+"Accessible.GetChildren").Store(&refs)
		if err == nil {
			roots := make([]*accessible, 0, len(refs))
			for _, ref := range refs {
				if root := client.node(ref.Dest, ref.Path); root != nil {
					roots = append(roots, root)
				}
			}
			return roots, false
		}
		if unanswered(err) {
			registryStalled.Store(time.Now().UnixNano())
		}
	}
	ctx, cancel := contextWithTimeout(atspiCallTimeout)
	defer cancel()
	var names []string
	var registry string
	bus := client.conn.BusObject()
	if bus.CallWithContext(ctx, "org.freedesktop.DBus.ListNames", 0).Store(&names) != nil {
		return nil, true
	}
	_ = bus.CallWithContext(ctx, "org.freedesktop.DBus.GetNameOwner", 0, atspiRegistry).Store(&registry)
	var roots []*accessible
	for _, name := range names {
		if strings.HasPrefix(name, ":") && name != registry && name != client.conn.Names()[0] {
			roots = append(roots, client.node(name, atspiRootPath))
		}
	}
	return roots, false
}

// appWindows are the app's top-level windows: any root child that is drawn somewhere (a Qt top-level filler, a
// GTK4 modal panel) and not a ghost, whatever its role.
func appWindows(app *accessible) []*accessible {
	var windows []*accessible
	for _, child := range app.Children() {
		if isTopLevel(child, child.States()) {
			windows = append(windows, child)
		}
	}
	return windows
}

// isTopLevel is a root child that is a window: a window role or a frame on screen, and not a ghost (a closed or
// never-mapped frame the app still lists: neither shown, nor meant to be, nor minimized).
func isTopLevel(child *accessible, states stateSet) bool {
	if states.has(stateDefunct) || states[0] != 0 && !states.has(stateShowing) && !states.has(stateVisible) && !states.has(stateIconified) {
		return false
	}
	return windowRoles[strings.ToLower(child.RoleName())] || child.Extents() != nil
}

// mainWindow prefers the active window (a modal dialog when one is up), then a
// showing one.
func mainWindow(app *accessible) (*accessible, error) {
	children := app.Children()
	type candidate struct {
		node   *accessible
		states stateSet
	}
	var windows []candidate
	for _, child := range children {
		if states := child.States(); isTopLevel(child, states) {
			windows = append(windows, candidate{child, states})
		}
	}
	if len(windows) == 0 {
		return nil, fmt.Errorf("No top-level AT-SPI window is available for %s", app.Name())
	}
	// An open menu or drop-down is an untitled popup window: it belongs to the
	// window it opened from, which is the one meant.
	var activePopup *candidate
	for i, w := range windows {
		if w.states.has(stateActive) {
			if !isPopupWindow(w.node) {
				return w.node, nil
			}
			activePopup = &windows[i]
		}
	}
	if activePopup != nil {
		rest := windows[:0:0]
		for _, w := range windows {
			if w.node != activePopup.node && !isPopupWindow(w.node) {
				rest = append(rest, w)
			}
		}
		if len(rest) == 0 {
			return activePopup.node, nil
		}
		windows = rest
	}
	// No window says it is active (some toolkits never set it on dialogs): the
	// window system's focused window, then an open dialog over its parent, then
	// any showing window.
	if title := focusedX11WindowTitle(app.PID()); title != "" {
		for _, w := range windows {
			if w.node.Name() == title {
				return w.node, nil
			}
		}
	}
	for i := len(windows) - 1; i >= 0; i-- {
		w := windows[i]
		role := w.node.RoleName()
		if (w.states.has(16) || role == "dialog" || role == "file chooser" || role == "alert") && w.states.has(stateShowing) {
			return w.node, nil
		}
	}
	for _, w := range windows {
		if w.states.has(stateShowing) && w.states.has(stateVisible) {
			return w.node, nil
		}
	}
	return windows[0].node, nil
}

// focusedX11WindowTitle is the title of the X11 active window when it belongs
// to pid, else "".
func focusedX11WindowTitle(pid int) string {
	if isWaylandSession() {
		return ""
	}
	x, err := sharedX11()
	if err != nil {
		return ""
	}
	active := x.ActiveWindow()
	if active == 0 {
		return ""
	}
	for _, window := range x.Windows() {
		if window.ID == active && window.PID == pid {
			return window.Title
		}
	}
	return ""
}

func matchesQuery(app appInfo, query string) bool {
	normalized := strings.ToLower(strings.TrimSpace(query))
	if normalized == "" {
		return false
	}
	if pid, err := strconv.Atoi(normalized); err == nil && pid == app.pid {
		return true
	}
	name := strings.ToLower(app.name)
	return name == normalized || strings.Contains(name, normalized)
}

// pickApp is the first app match takes. An app can register twice (Qt apps like VLC: a windowless helper entry
// first): among apps of the same name the one with windows is meant. One that cannot answer comes before a windowless
// answering entry: its refusal says what is wrong.
func pickApp(apps []appInfo, match func(appInfo) bool) (appInfo, bool) {
	var fallback *appInfo
	for _, app := range apps {
		if !match(app) {
			continue
		}
		if app.unresponsive == "" && app.node.ChildCount() > 0 {
			return app, true
		}
		if fallback == nil || app.unresponsive != "" && fallback.unresponsive == "" {
			app := app
			fallback = &app
		}
	}
	if fallback != nil {
		return *fallback, true
	}
	return appInfo{}, false
}

func resolveApp(client *atspiClient, query string) (appInfo, error) {
	apps := listApps(client)
	pick := func(match func(appInfo) bool) (appInfo, bool) { return pickApp(apps, match) }
	// Exact names first, then substrings, then window titles.
	if app, ok := pick(func(app appInfo) bool { return strings.EqualFold(app.name, strings.TrimSpace(query)) }); ok {
		return app, requireAnswering(app)
	}
	if app, ok := appForDesktopEntry(apps, query); ok {
		return app, requireAnswering(app)
	}
	if app, ok := pick(func(app appInfo) bool { return matchesQuery(app, query) }); ok {
		return app, requireAnswering(app)
	}
	if app, ok := appByWindowOrEntry(apps, query); ok {
		return app, requireAnswering(app)
	}
	return appInfo{}, notFound(query)
}

// appByWindowOrEntry is the app with a window titled like query, or the running app behind the desktop entry query
// names: the name a person knows from the desktop ("Files", "Text Editor", "Terminal").
func appByWindowOrEntry(apps []appInfo, query string) (appInfo, bool) {
	normalized := strings.ToLower(strings.TrimSpace(query))
	if normalized == "" {
		return appInfo{}, false
	}
	for _, app := range apps {
		for _, window := range appWindows(app.node) {
			if strings.Contains(strings.ToLower(window.Name()), normalized) {
				app.titleHint = strings.TrimSpace(query)
				return app, true
			}
		}
	}
	if entry, ok := findDesktopEntry(query); ok {
		for _, app := range apps {
			for _, key := range []string{entry.ID, entry.execName(), entry.WMClass, entry.Name} {
				if key != "" && (strings.EqualFold(app.name, key) || strings.HasSuffix(strings.ToLower(entry.ID), "."+strings.ToLower(app.name))) {
					return app, true
				}
			}
		}
	}
	return appInfo{}, false
}

// notFound is APP_NOT_FOUND, unless a process by that name runs off the accessibility bus (offbus.go).
func notFound(query string) error {
	var names []string
	if entry, ok := findDesktopEntry(query); ok {
		names = []string{entry.execName(), entry.WMClass}
	}
	if pid, exe, ok := offBus("/proc", query, names); ok {
		return offBusRefusal(query, pid, exe)
	}
	return refusalf(codeAppNotFound, "appNotFound(%q)", query)
}

// appForDesktopEntry finds the app behind a desktop name ("Terminal",
// "LibreOffice Calc") by the window class its entry names (StartupWMClass,
// else its program): the process and the very window, so "LibreOffice Calc"
// is soffice's Calc window and "Terminal" is gnome-terminal-server, not its
// preferences process. X11 only; the focused match first, then the topmost.
func appForDesktopEntry(apps []appInfo, query string) (appInfo, bool) {
	entry, ok := findDesktopEntry(query)
	if !ok || isWaylandSession() {
		return appInfo{}, false
	}
	x, err := sharedX11()
	if err != nil {
		return appInfo{}, false
	}
	var keys []string
	for _, key := range []string{entry.WMClass, entry.execName()} {
		if key = strings.TrimSpace(key); key != "" {
			keys = append(keys, key)
		}
	}
	matches := func(w x11Window) bool {
		for _, class := range w.Class {
			for _, key := range keys {
				if strings.EqualFold(class, key) {
					return true
				}
			}
		}
		return false
	}
	windows := x.Windows()
	active := x.ActiveWindow()
	var best *x11Window
	for i := range windows {
		w := windows[i]
		if !matches(w) || w.PID == 0 {
			continue
		}
		if w.ID == active {
			best = &windows[i]
			break
		}
		best = &windows[i] // bottom to top: the last is the topmost
	}
	if best == nil {
		return appInfo{}, false
	}
	var found *appInfo
	for i := range apps {
		if apps[i].pid == best.PID && (found == nil || apps[i].node.ChildCount() > 0 && found.node.ChildCount() == 0) {
			found = &apps[i]
		}
	}
	if found == nil {
		return appInfo{}, false
	}
	app := *found
	app.titleHint = best.Title
	return app, true
}

func listAppsText(client *atspiClient) (string, error) {
	apps, unanswered := listedApps(client)
	if unanswered {
		return "", refusal(codeStateUnavailable, "the accessibility registry did not answer with the list of apps in time; ask again")
	}
	sort.Slice(apps, func(i, j int) bool {
		if strings.ToLower(apps[i].name) == strings.ToLower(apps[j].name) {
			return apps[i].pid < apps[j].pid
		}
		return strings.ToLower(apps[i].name) < strings.ToLower(apps[j].name)
	})
	var lines []string
	for _, app := range apps {
		if app.unresponsive != "" {
			// Its windows cannot be read; it is listed by the name it last gave (or the kernel's) so it can be named.
			lines = append(lines, fmt.Sprintf("%s -- %s [%s, pid=%d]", app.name, app.name, app.unresponsive, app.pid))
			continue
		}
		windows := appWindows(app.node)
		if len(windows) == 0 {
			continue
		}
		title := windows[0].Name()
		if title == "" {
			title = "untitled"
		}
		lines = append(lines, fmt.Sprintf("%s -- %s [running, pid=%d, window=%s]", app.name, app.name, app.pid, title))
	}
	return strings.Join(lines, "\n"), nil
}

// --- node reads -----------------------------------------------------------

type nodeDetails struct {
	name       string
	role       string
	id         string
	states     stateSet
	interfaces []string
	extents    *frame
	actions    []atspiAction
	value      string
	children   []*accessible
	// cellsOnly: children are a huge table's visible cells, of which only those
	// holding something (or selected, or focused) are kept.
	cellsOnly bool
	// truncated: the app left the child listing unanswered; more may be there.
	truncated bool
	// framed: extents and offscreen were read. offscreen: the node sits at the toolkit's off-screen mark (placedIn).
	framed, offscreen bool
}

// keptUnshown is a node a tree keeps though it is neither shown nor framed: one the toolkit means to show and has put
// off screen (a GTK3 row scrolled out of its list), which can be scrolled to; a hidden one (neither bit) is not kept.
func (d nodeDetails) keptUnshown() bool { return d.offscreen && d.states.has(stateVisible) }

// closedMenu is a menu that can open and is not open: what is under it is not on screen, and a tree does not go under
// it. Gecko keeps a closed menu's items SHOWING, at the frames they had open, with only VISIBLE gone; VISIBLE alone
// can't tell them, as Gecko also leaves it off controls on screen (Firefox's tab close button, Thunderbird's search icon).
func closedMenu(role string, states stateSet) bool {
	return role == "menu" && states.has(stateExpandable) && !states.has(stateExpanded)
}

// readFrame reads the node's frame and placement once.
func (d *nodeDetails) readFrame(node *accessible) {
	if !d.framed && hasInterface(d.interfaces, "Component") {
		d.extents, d.offscreen = node.localPlacement()
	}
	d.framed = true
}

// details fetches what a tree line needs with the D-Bus calls in flight together.
// A tree drops a node that is not shown and has no frame (a closed popover, an unrealised stack page) and does not
// go under it, so past its first round only such a node's frame is read. shown says whether the states read as
// shown; nil reads every node in full.
func fetchDetails(node *accessible, textLimit int, shown func(stateSet) bool) nodeDetails {
	if node.isCell {
		return fetchCellDetails(node, textLimit)
	}
	var d nodeDetails
	var count int
	var wg sync.WaitGroup
	wg.Add(5)
	go func() { defer wg.Done(); d.name = node.Name() }()
	go func() { defer wg.Done(); d.role = node.RoleName() }()
	go func() { defer wg.Done(); d.states = node.States() }()
	go func() { defer wg.Done(); d.interfaces = node.Interfaces() }()
	go func() {
		defer wg.Done()
		value, err := node.prop("Accessible", "ChildCount")
		count, d.truncated = variantInt(value), err != nil && unanswered(err)
	}()
	wg.Wait()
	if shown != nil && !shown(d.states) && hasInterface(d.interfaces, "Component") {
		if d.readFrame(node); d.extents == nil && !d.keptUnshown() {
			return d
		}
	}
	// A spreadsheet cell needs its frame and text, nothing else: a sheet shows
	// a thousand of them and the app answers one call at a time.
	cell := d.role == "table cell" && count == 0
	wg.Add(5)
	go func() {
		defer wg.Done()
		if count > 0 {
			var truncated bool
			d.children, d.cellsOnly, truncated = node.childrenOf(count)
			d.truncated = d.truncated || truncated
		}
	}()
	go func() { defer wg.Done(); d.readFrame(node) }()
	go func() {
		defer wg.Done()
		if hasInterface(d.interfaces, "Action") && !cell {
			d.actions = node.Actions()
		}
	}()
	go func() {
		defer wg.Done()
		if d.role == "separator" || d.role == passwordRole {
			return
		}
		if cell && hasInterface(d.interfaces, "Text") {
			// An empty cell's numeric value reads 0; what it shows is its text.
			d.value = elementValue(node, []string{"Text"}, textLimit)
			return
		}
		if number, ok := spinNumber(node, d.role, d.interfaces); ok {
			d.value = number
			return
		}
		interfaces := d.interfaces
		if !valuedRoles[d.role] {
			interfaces = withoutInterface(interfaces, "Value")
		}
		// the far-end retry is for a field that can hold a value: Gecko advertises EditableText on every text node, and
		// asking each empty one its length and its text again was 1,009 of a Firefox read's 16,788 calls
		if !d.states.has(stateEditable) {
			interfaces = withoutInterface(interfaces, "EditableText")
		}
		d.value = elementValue(node, interfaces, textLimit)
	}()
	go func() {
		defer wg.Done()
		if !cell {
			d.id = node.AccessibleID()
		}
	}()
	wg.Wait()
	// What needs the children: a document's paragraphs, the label inside an unnamed menu item.
	if d.value == "" && composedTextRoles[d.role] && !hasInterface(d.interfaces, "Text") {
		d.value = composedText(d.children, textLimit)
	}
	if strings.TrimSpace(d.name) == "" && (labelledRoles[d.role] || namedByContentRoles[d.role]) {
		d.name = unnamedLabel(node, d.role, d.children)
	}
	return d
}

// unnamedLabel names a control that has no name of its own: by the label it points at (a GTK3 form's entry, a GTK4
// menu item), else, for a menu item, by the label inside it.
func unnamedLabel(node *accessible, role string, children []*accessible) string {
	if name := node.labelledByName(); name != "" || !namedByContentRoles[role] || len(children) == 0 {
		return name
	}
	return labelInside(children)
}

// textReadEnd is the end offset a whole-text read asks for. GetText clamps an end past the text in GTK3, GTK4, Qt 6,
// Chromium and LibreOffice, so a value is read in one call and not after its CharacterCount.
const textReadEnd = 1 << 20

func elementValue(node *accessible, interfaces []string, textLimit int) string {
	if hasInterface(interfaces, "Text") {
		end := textReadEnd
		if textLimit >= 0 {
			end = textLimit + 1
		}
		if text := cleanText(node.Text(0, end)); text != "" {
			return limitText(text, textLimit)
		}
		// Gecko answers GetText past a field's last character with nothing, where GTK clamps: an empty editable field
		// is asked again within its own length (every Firefox web field read empty)
		if hasInterface(interfaces, "EditableText") {
			if n := node.CharacterCount(); n > 0 {
				if text := cleanText(node.Text(0, min(n, end))); text != "" {
					return limitText(text, textLimit)
				}
			}
		}
	}
	if hasInterface(interfaces, "Value") {
		if value, ok := node.CurrentValue(); ok {
			return strconv.FormatFloat(value, 'f', -1, 64)
		}
	}
	return ""
}

// valuedRoles are the controls whose Value interface is their value (a
// slider's position). LibreOffice puts a Value of 0 on every toolbar button
// and panel, which no macOS button shows.
var valuedRoles = map[string]bool{"slider": true, "spin button": true, "scroll bar": true, "progress bar": true,
	"level bar": true, "dial": true, "meter": true}

func withoutInterface(interfaces []string, name string) []string {
	out := make([]string, 0, len(interfaces))
	for _, i := range interfaces {
		if !hasInterface([]string{i}, name) {
			out = append(out, i)
		}
	}
	return out
}

// namedByContentRoles take their name from the label inside when they have
// none of their own: GTK4 leaves its popover menu items unnamed.
var namedByContentRoles = map[string]bool{"menu item": true, "check menu item": true, "radio menu item": true}

// labelInside is the text of the labels under a control, a few levels deep.
func labelInside(children []*accessible) string {
	var parts []string
	queue := append([]*accessible(nil), children...)
	for visited := 0; len(queue) > 0 && visited < 24; visited++ {
		node := queue[0]
		queue = queue[1:]
		switch node.RoleName() {
		case "label", "static", "text":
			text := strings.TrimSpace(node.Name())
			if text == "" && hasInterface(node.Interfaces(), "Text") {
				text = strings.TrimSpace(cleanText(node.FullText()))
			}
			if text != "" {
				parts = append(parts, text)
			}
		default:
			queue = append(queue, node.Children()...)
		}
	}
	return strings.Join(parts, " ")
}

// composedTextRoles hold their text in a text object per paragraph
// (LibreOffice Writer's document): their value is those texts, a line each, as
// a macOS text area's value is its whole text.
var composedTextRoles = map[string]bool{"document text": true, "document email": true}

func composedText(children []*accessible, textLimit int) string {
	var b strings.Builder
	for i, child := range children {
		if i >= 5000 || (textLimit >= 0 && b.Len() > textLimit) {
			break
		}
		if !hasInterface(child.Interfaces(), "Text") {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(cleanText(child.FullText()))
	}
	return limitText(b.String(), textLimit)
}

// GTK4 lists its text-widget plumbing (clipboard.copy, selection.select-all,
// link.open, menu.popup) on every plain label; those are dropped there.
var gtk4LabelPlumbing = []string{"clipboard.", "selection.", "link.", "menu.popup"}

// windowScreenFrame is the window's frame in screen coordinates. AT-SPI screen
// positions are unreliable (GTK4 always says 0,0; Wayland toolkits do not know
// theirs), so the window system is asked first: EWMH on X11, GNOME Shell on
// Wayland.
func windowScreenFrame(window *accessible, pid int) *frame {
	pid = windowOwnerPID(window, pid)
	bounds := window.Extents()
	if isWaylandSession() {
		if frames, err := gnomeShellWindows(); err == nil {
			if shell, ok := frames[pid]; ok {
				return &shell
			}
		}
		// A Wayland toolkit does not know where its window is (it says 0,0), so without GNOME Shell's frame the window
		// has no screen frame: nothing is clicked or cut from the screen at a guessed place.
		return nil
	}
	if x, err := sharedX11(); err == nil {
		match, err := x11WindowFor(x, window, pid)
		if err == nil {
			result := match.Bounds // the visible frame: inside the shadow a GTK window draws
			if bounds != nil && match.Shadow == [4]float64{} {
				// Keep the toolkit's size (it excludes nothing the tree measures from). A shadowed window's toolkit
				// size takes the shadow in.
				result.Width, result.Height = bounds.Width, bounds.Height
			}
			return &result
		}
		// Twins nothing tells apart share no rectangle: the toolkit's own position stands only where it is a true
		// screen position.
		if !window.c.screenPositionsHold(window.Dest) {
			return nil
		}
	}
	return bounds
}

// findFocused walks the window for the focused element (outside the rendered
// budget), a level at a time with each level's reads in flight together.
func findFocused(root *accessible, budget int) *accessible {
	level := []*accessible{root}
	for len(level) > 0 && budget > 0 {
		if len(level) > budget {
			level = level[:budget]
		}
		budget -= len(level)
		type result struct {
			states   stateSet
			children []*accessible
		}
		results := make([]result, len(level))
		var wg sync.WaitGroup
		limit := make(chan struct{}, 32)
		for i, node := range level {
			wg.Add(1)
			limit <- struct{}{}
			go func(i int, node *accessible) {
				defer wg.Done()
				defer func() { <-limit }()
				states := node.States()
				results[i].states = states
				// Not shown is not hidden: a covered window, one on another desktop or a scrolled-out pane clears
				// SHOWING but keeps VISIBLE, and its focus is still where keys go.
				if states.has(stateFocused) || (!states.has(stateShowing) && !states.has(stateVisible) && node != root) {
					return
				}
				results[i].children = node.Children()
			}(i, node)
		}
		wg.Wait()
		var next []*accessible
		for i, r := range results {
			if r.states.has(stateFocused) {
				return level[i]
			}
			next = append(next, r.children...)
		}
		level = next
	}
	return nil
}

func hasAnyPrefix(value string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}

// emptyCell is a spreadsheet cell with nothing in it that is neither selected
// nor focused: a sheet shows hundreds, and they would crowd out the toolbars.
func emptyCell(d nodeDetails) bool {
	return strings.TrimSpace(d.value) == "" && strings.TrimSpace(cleanText(d.name)) != "" && !d.states.has(stateSelected) && !d.states.has(stateFocused) &&
		(d.role == "table cell" || d.role == "cell")
}

// fetchCellDetails reads a spreadsheet cell in one round: its name, states and
// text; the frame only when the cell is kept (it holds something or is selected).
func fetchCellDetails(node *accessible, textLimit int) nodeDetails {
	d := nodeDetails{role: "table cell", interfaces: []string{"Accessible", "Component", "Text", "Action"}}
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); d.name = node.Name() }()
	go func() { defer wg.Done(); d.states = node.States() }()
	go func() {
		defer wg.Done()
		end := textLimit + 1
		if textLimit < 0 {
			end = textReadEnd
		}
		// LibreOffice clamps the range, so one call reads the cell.
		d.value = limitText(cleanText(node.Text(0, end)), textLimit)
	}()
	wg.Wait()
	if !emptyCell(d) {
		d.extents, d.offscreen = node.localPlacement()
	}
	return d
}

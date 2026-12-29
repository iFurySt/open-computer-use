package main

// Which X window an AT-SPI window is, and the checks before input that goes to the focused window or under the
// pointer: keys go to whatever holds the keyboard and a click to whatever is on top, so each is sent only once its
// target is proven to be the one that receives it.

import (
	"errors"
	"math"
	"time"

	"github.com/jezek/xgb/xproto"
)

const (
	// activationWait is how long the window manager may take to name the window active.
	activationWait = 1500 * time.Millisecond
	// frameActiveWait is how long the frame may then take to read ACTIVE: 0.1 s idle, up to 2.6 s on a loaded box:
	// a 1.5 s bound refused a click while other containers loaded it.
	frameActiveWait = 3 * time.Second
	// activationResend is when an activation that has not taken is sent once more.
	activationResend = 100 * time.Millisecond
	activationPoll   = 25 * time.Millisecond
	// twinSlack is how far apart, in pixels, the toolkit's and the window manager's positions of one window may be.
	twinSlack = 2
)

// x11WindowFor is the X client window that shows the AT-SPI window (pickWindow decides; this reads what it needs).
func x11WindowFor(x *x11Backend, window *accessible, pid int) (x11Window, error) {
	twin := twinFacts{pid: windowOwnerPID(window, pid), title: window.Name(), active: -1}
	if window.c.screenPositionsHold(window.Dest) {
		twin.at = window.extentsIn(coordTypeScreen)
	}
	if window.States().has(stateActive) {
		twin.active = int64(x.ActiveWindow())
	}
	windows := x.Windows()
	twin.decorations = map[xproto.Window][4]float64{}
	x.mu.Lock()
	for _, w := range windows {
		if w.PID == twin.pid {
			if extents := x.cardinals(w.ID, "_NET_FRAME_EXTENTS"); len(extents) == 4 {
				twin.decorations[w.ID] = [4]float64{float64(extents[0]), float64(extents[1]), float64(extents[2]), float64(extents[3])}
			}
		}
	}
	x.mu.Unlock()
	return pickWindow(windows, twin)
}

// twinFacts are what tells one window of a process from its same-title twins.
type twinFacts struct {
	pid    int
	title  string
	at     *frame // the toolkit's own screen position, where it reports true ones
	active int64  // the X active window when the AT-SPI window says it is the active one, else -1
	// decorations are each window's _NET_FRAME_EXTENTS (left, right, top, bottom): GTK3 reports a frame's position
	// with the window manager's title bar, the X client window's without it.
	decorations map[xproto.Window][4]float64
}

// pickWindow is the X client window of facts' process that shows the window. Same-title twins of one process (two
// "Untitled Document 1" windows) are told apart by screen position, else by which is active; when nothing separates
// them the answer is an error, never the first one found.
func pickWindow(windows []x11Window, facts twinFacts) (x11Window, error) {
	var byPID, byTitle []x11Window
	for _, candidate := range windows {
		if candidate.PID != facts.pid || candidate.Bounds.Width <= 0 {
			continue
		}
		byPID = append(byPID, candidate)
		if candidate.Title == facts.title {
			byTitle = append(byTitle, candidate)
		}
	}
	candidates := byTitle
	if len(candidates) == 0 {
		// The toolkit and the window manager can word a title differently; one window of the process is still it.
		candidates = byPID
	}
	switch len(candidates) {
	case 0:
		return x11Window{}, refusalf(codeStateUnavailable, "the window %q has no X window (not mapped, or on Wayland)", facts.title)
	case 1:
		return candidates[0], nil
	}
	if at := facts.at; at != nil {
		var hits []x11Window
		for _, candidate := range candidates {
			near := func(x, y float64) bool { return math.Abs(x-at.X) <= twinSlack && math.Abs(y-at.Y) <= twinSlack }
			d := facts.decorations[candidate.ID]
			if near(candidate.Bounds.X, candidate.Bounds.Y) || near(candidate.Bounds.X-d[0], candidate.Bounds.Y-d[2]) {
				hits = append(hits, candidate)
			}
		}
		if len(hits) == 1 {
			return hits[0], nil
		}
	}
	for _, candidate := range candidates {
		if int64(candidate.ID) == facts.active {
			return candidate, nil
		}
	}
	return x11Window{}, refusalf(codeStateUnavailable, "%d windows of this app are titled %q and nothing tells them apart; close the extra one or name the window by its window_id", len(candidates), facts.title)
}

// inputTarget is the window input is going to, as proven before it is sent.
type inputTarget struct {
	x      *x11Backend // nil without an X display (Wayland)
	id     xproto.Window
	kwin   string // the window's KWin id, "" outside KDE Wayland
	lost   error  // why KWin, though it runs, does not say which of its windows this is
	bounds frame  // the window's frame on X11
	window *accessible
}

// focusWindow makes the app's window the active one and proves it, before keys: the window manager names it and its
// frame reads ACTIVE. An app's process identity is checked first, so a window of a process that reused the pid is
// not raised.
func focusWindow(app appInfo, window *accessible) (inputTarget, error) {
	return activate(app, window, true)
}

// raiseWindow is focusWindow before pointer input: the window manager must name the window active (it is then on top
// of everything not kept above), and the frame need not read ACTIVE, which a Qt window does not while its own combo
// popup is open (the popup then gets the click, as it should).
func raiseWindow(app appInfo, window *accessible) (inputTarget, error) {
	return activate(app, window, false)
}

func activate(app appInfo, window *accessible, frame bool) (inputTarget, error) {
	if window == nil {
		return inputTarget{}, refusalf(codeStateUnavailable, "%s has no window to send input to; nothing was sent", app.name)
	}
	if app.name != "gnome-shell" {
		leaveGnomeOverview()
	}
	target, err := locateWindow(app, window)
	if err != nil {
		return target, err
	}
	if target.x != nil {
		if target.x.ActiveWindow() != target.id {
			target.x.Activate(target.id)
		}
	} else if target.kwin != "" {
		if !target.kwinActive() {
			if err := activateKWin(target.kwin); err != nil {
				return target, err
			}
		}
	} else if window != nil && !window.States().has(stateActive) {
		window.GrabFocus()
	}
	return target, target.await(frame || target.x == nil && target.kwin == "")
}

// locateWindow is the app's window as input sees it, without making it active: what a wheel scroll needs, which goes
// to the window under the pointer and must not take the keyboard from the person.
func locateWindow(app appInfo, window *accessible) (inputTarget, error) {
	target := inputTarget{window: window}
	if !sameProcess(app.pid, app.start) {
		return target, refusalf(codeStale, "%s (pid %d) has exited and the pid now belongs to another process; nothing was sent", app.name, app.pid)
	}
	if x, err := sharedX11(); err == nil && !isWaylandSession() && window != nil {
		w, err := x11WindowFor(x, window, app.pid)
		if err != nil {
			return target, err
		}
		target.x, target.id, target.bounds = x, w.ID, w.Bounds
	}
	if isWaylandSession() && window != nil {
		if w, err := kwinWindowFor(window, app.pid); !errors.Is(err, errNoKWin) {
			target.kwin, target.lost = w.ID, err
		}
	}
	return target, nil
}

// kwinActive is whether KWin names the target active.
func (t inputTarget) kwinActive() bool {
	desktop, err := readKWin()
	if err != nil {
		return false
	}
	i := desktop.index(t.kwin)
	return i >= 0 && desktop.Windows[i].Active
}

// await waits for the window manager to name the target active (resending an activation that did not take once),
// then, when frame is set, for its frame to read ACTIVE.
func (t inputTarget) await(frame bool) error {
	start := time.Now()
	resent := false
	for t.x != nil && t.x.ActiveWindow() != t.id {
		if time.Since(start) >= activationWait {
			return t.notActive(activationWait)
		}
		if !resent && time.Since(start) >= activationResend {
			t.x.Activate(t.id)
			resent = true
		}
		time.Sleep(activationPoll)
	}
	for t.kwin != "" && !t.kwinActive() {
		if time.Since(start) >= activationWait {
			return t.notActive(activationWait)
		}
		time.Sleep(activationPoll)
	}
	for frame && t.window != nil && !t.window.States().has(stateActive) {
		if time.Since(start) >= frameActiveWait {
			return t.notActive(frameActiveWait)
		}
		time.Sleep(activationPoll)
	}
	return nil
}

func (t inputTarget) notActive(waited time.Duration) error {
	name := ""
	if t.window != nil {
		name = t.window.Name()
	}
	return refusalf(codeStateUnavailable, "the window %q did not become the active window within %v (a dialog, a menu or another app holds the keyboard), so nothing was sent", name, waited)
}

// active is whether the window manager names the target active and its frame says so.
func (t inputTarget) active() bool {
	if t.x != nil && t.x.ActiveWindow() != t.id {
		return false
	}
	return t.window == nil || t.window.States().has(stateActive)
}

// stillActive refuses the next part of an input that the target no longer receives: the focus moved since the
// last part went out (a dialog opened, the person clicked elsewhere). sent says how much already went.
func (t inputTarget) stillActive(sent string) error {
	if t.active() {
		return nil
	}
	return uncertain("the window lost the keyboard focus after " + sent + ", so the rest was not sent; read the window before going on")
}

// pointerReaches refuses a click at screen point (px, py) that would land on something else: outside the target
// window, or on another window stacked over it there. bounds is the rectangle the point was counted from, the
// window's when it was read: KWin is asked about that one, since in a window that has moved since the point is
// another place. A window KWin does not name has no place to check.
func (t inputTarget) pointerReaches(bounds frame, px, py int) error {
	if t.lost != nil {
		return refusalf(codeStateUnavailable, "KWin does not say which of its windows this is (%v), so what is at the point (%d, %d) is not known and nothing was clicked", t.lost, px, py)
	}
	if t.kwin != "" {
		desktop, err := readKWin()
		if err != nil {
			return refusalf(codeStateUnavailable, "KWin did not say what is at the point (%d, %d) (%v), so nothing was clicked", px, py, err)
		}
		return desktop.reaches(t.kwin, bounds, px, py)
	}
	if t.x == nil {
		return nil
	}
	return reaches(t.x.Windows(), t.id, t.bounds, px, py)
}

// reaches refuses a point outside the target's bounds, or one another window stacked above the target covers
// (windows run bottom to top, as _NET_CLIENT_LIST_STACKING lists them).
func reaches(windows []x11Window, target xproto.Window, bounds frame, px, py int) error {
	inside := func(b frame) bool {
		return float64(px) >= b.X && float64(px) < b.X+b.Width && float64(py) >= b.Y && float64(py) < b.Y+b.Height
	}
	if !inside(bounds) {
		return refusalf(codeStateUnavailable, "the point (%d, %d) is outside the window, so nothing was clicked", px, py)
	}
	above := false
	for _, w := range windows {
		if w.ID == target {
			above = true
			continue
		}
		if above && inside(w.Bounds) {
			return refusalf(codeStateUnavailable, "the window %q covers the point (%d, %d), so nothing was clicked", w.Title, px, py)
		}
	}
	return nil
}

// hitsElement refuses a click at the element's point when the toolkit says something else is there (a popover, an
// overlay). Only GTK3 and Qt answer the point with the control itself every time; GTK4 did 3 times in 9 and
// Chromium never, so for them the answer proves nothing and is not asked constants "hit-test
// self-hits").
func hitsElement(window, element *accessible, px, py int) error {
	// The point is a screen point, and a Wayland toolkit does not know where on the screen its window is.
	if isWaylandSession() {
		return nil
	}
	if !window.c.hitTestTrusted(window.Dest) {
		return nil
	}
	at := map[atspiRef]int{} // the descent, by its step
	var path []*accessible
	node := window
	for depth := 0; node != nil && depth < 64; depth++ {
		at[node.ref()] = depth
		path = append(path, node)
		var ref atspiRef
		if node.call(atspiPrefix+"Component.GetAccessibleAtPoint", int32(px), int32(py), coordTypeScreen).Store(&ref) != nil {
			break
		}
		next := node.c.node(ref.Dest, ref.Path)
		if next == nil || next.ref() == node.ref() {
			break
		}
		node = next
	}
	if _, ok := at[element.ref()]; ok {
		return nil
	}
	// Up from the element to where the descent left its branch: the container the descent stopped at may hold it, and
	// a toolkit answers a point with the first child whose frame holds it while it draws later children over earlier
	// ones, so a descent into an earlier sibling's branch went beneath the element (Totem's video under its seek bar,
	// an overlay's first child).
	deepest, branch := path[len(path)-1], element
	for up, depth := element.Parent(), 0; up != nil && depth < 64; up, depth = up.Parent(), depth+1 {
		if step, ok := at[up.ref()]; ok {
			if step == len(path)-1 || path[step+1].IndexInParent() < branch.IndexInParent() {
				return nil
			}
			break
		}
		branch = up
	}
	return refusalf(codeStateUnavailable, "something else (%s %q) is at the element's point, so nothing was clicked; close what covers it and read the window again", deepest.RoleName(), deepest.Name())
}

// hitTestTrusted is whether the process's toolkit answers a point with the control drawn there (GTK3, Qt).
func (c *atspiClient) hitTestTrusted(dest string) bool {
	app := c.node(dest, atspiRootPath)
	toolkit := app.ToolkitName()
	version := app.stringProp("Application", "Version")
	switch {
	case toolkit == "GTK" || toolkit == "gtk":
		return len(version) > 0 && version[0] == '3'
	case toolkit == "Qt" || toolkit == "qt" || toolkit == "QT":
		return true
	}
	return false
}

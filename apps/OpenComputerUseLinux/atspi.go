package main

// A pure-Go AT-SPI2 client over D-Bus. It speaks the org.a11y.atspi.* interfaces
// directly on the accessibility bus, so the Linux runtime needs no Python, GI or
// libatspi at run time.

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	atspiPrefix       = "org.a11y.atspi."
	atspiRegistry     = "org.a11y.atspi.Registry"
	atspiRootPath     = dbus.ObjectPath("/org/a11y/atspi/accessible/root")
	atspiNullPath     = dbus.ObjectPath("/org/a11y/atspi/null")
	atspiDECPath      = dbus.ObjectPath("/org/a11y/atspi/registry/deviceeventcontroller")
	atspiCallTimeout  = 3 * time.Second
	coordTypeScreen   = uint32(0)
	coordTypeWindow   = uint32(1)
	maxReasonableSize = 100000
)

// AT-SPI state bits (AtspiStateType).
const (
	stateActive     = 1
	stateChecked    = 4
	stateCollapsed  = 5
	stateDefunct    = 6
	stateEditable   = 7
	stateEnabled    = 8
	stateExpandable = 9
	stateExpanded   = 10
	stateFocusable  = 11
	stateFocused    = 12
	stateHorizontal = 14
	stateIconified  = 15
	stateModal      = 16
	stateMultiLine  = 17
	stateMultiSel   = 18
	statePressed    = 20
	stateSelectable = 22
	stateSelected   = 23
	stateSensitive  = 24
	stateShowing    = 25
	stateSingleLine = 26
	stateVertical   = 29
	stateVisible    = 30
	stateHasPopup   = 42
	stateReadOnly   = 43
)

type atspiClient struct {
	conn *dbus.Conn
	mu   sync.Mutex
	pids map[string]int
	// screenOK: per process, whether its screen positions can be used.
	screenOK map[string]bool
	// serial: per process, a lock taken around each request (Qt 5), or nil.
	serial map[string]*sync.Mutex
	// toolkits: per process, the toolkit name it answered (serialLock reads it once).
	toolkits map[string]string
	// silent: the processes that left a request unanswered, and when. Nothing more is sent to one until a probe
	// (probeAnswers, which every app lookup runs) hears from it again.
	silent map[string]time.Time
	// names: the name each app root last answered with, what it is listed by while it cannot answer.
	names map[string]string
	// read: the windows read since this connection was made (settleLazyTree waits on a window's first read only).
	read map[atspiRef]bool
	// clean: per window, the app's change token when a walk last found no modal dialog in it (modalBlocker).
	clean map[atspiRef]int
}

func (c *atspiClient) modalFree(window atspiRef, token int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	walked, ok := c.clean[window]
	return ok && walked == token
}

func (c *atspiClient) markModalFree(window atspiRef, token int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clean[window] = token
}

// firstRead is whether this is the window's first read on this connection, and marks it read.
func (c *atspiClient) firstRead(window atspiRef) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.read[window] {
		return false
	}
	c.read[window] = true
	return true
}

// accessible is one remote object: the bus name that owns it and its path.
type accessible struct {
	c    *atspiClient
	Dest string
	Path dbus.ObjectPath
	// isCell: handed out as a visible cell of a huge table (a spreadsheet).
	isCell bool
	// origin is the screen frame of the window the node was reached from; its
	// descendants inherit it, and localFrame measures from it.
	origin *frame
}

type atspiRef struct {
	Dest string
	Path dbus.ObjectPath
}

func (c *atspiClient) node(dest string, path dbus.ObjectPath) *accessible {
	if dest == "" || path == "" || path == atspiNullPath {
		return nil
	}
	return &accessible{c: c, Dest: dest, Path: path}
}

func (c *atspiClient) desktop() *accessible {
	return c.node(atspiRegistry, atspiRootPath)
}

func (a *accessible) ref() atspiRef { return atspiRef{Dest: a.Dest, Path: a.Path} }

// traceCalls (OCU_TRACE_CALLS=1) writes every AT-SPI request to stderr before
// it is sent: the last line before an app dies is the request that killed it.
var traceCalls = os.Getenv("OCU_TRACE_CALLS") == "1"

func (a *accessible) call(method string, args ...any) *dbus.Call {
	return a.callWithin(atspiCallTimeout, method, args...)
}

// errNotSent fails a request to a process that left an earlier one unanswered: a stopped or blocked app would cost
// the full wait on every node of a read, so a request returns within about one wait.
var errNotSent = errors.New("not sent: the app left an earlier request unanswered")

// callWithin sends one request and waits at most wait for the answer.
func (a *accessible) callWithin(wait time.Duration, method string, args ...any) *dbus.Call {
	if a.c.isSilent(a.Dest) {
		return &dbus.Call{Err: errNotSent}
	}
	if lock := a.c.serialLock(a.Dest); lock != nil {
		lock.Lock()
		defer lock.Unlock()
	}
	return a.c.ask(a.Dest, a.Path, wait, method, args...)
}

// ask sends a request whatever the process's record, and keeps the record: a request left unanswered marks the
// process silent, any answer clears it.
func (c *atspiClient) ask(dest string, path dbus.ObjectPath, wait time.Duration, method string, args ...any) *dbus.Call {
	if traceCalls {
		fmt.Fprintf(os.Stderr, "[atspi] %s %s %s %v\n", dest, path, method, args)
	}
	ctx, cancel := contextWithTimeout(wait)
	defer cancel()
	call := c.conn.Object(dest, path).CallWithContext(ctx, method, 0, args...)
	c.mu.Lock()
	// The registry is no app: nothing probes it back to life, so silencing it emptied every later app list (one late
	// answer during the end-to-end suite, and every test after it found no app).
	if busKindOf(call.Err) == busNoAnswer && dest != atspiRegistry {
		c.silent[dest] = time.Now()
	} else {
		delete(c.silent, dest)
	}
	c.mu.Unlock()
	return call
}

func (c *atspiClient) isSilent(dest string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, silent := c.silent[dest]
	return silent
}

// isQt is whether the process behind dest is a Qt app.
func (c *atspiClient) isQt(dest string) bool {
	c.serialLock(dest)
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.EqualFold(c.toolkits[dest], "qt")
}

// isGecko is whether the process behind dest is a Gecko browser (Firefox).
func (c *atspiClient) isGecko(dest string) bool {
	c.serialLock(dest)
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.EqualFold(c.toolkits[dest], "gecko")
}

// serialLock is the lock that keeps one request at a time in flight to a Qt
// process, nil for any other. Qt answers AT-SPI from its D-Bus thread while an
// app may run its widgets on another (VLC does): requests sent together raced
// inside Qt's bridge and crashed VLC in libQt5Core. One at a time it holds.
// A toolkit read that fails decides nothing: the requests are serialized and the
// next one asks again.
func (c *atspiClient) serialLock(dest string) *sync.Mutex {
	c.mu.Lock()
	lock, known := c.serial[dest]
	c.mu.Unlock()
	if known && lock != unknownToolkit {
		return lock
	}
	if c.isSilent(dest) {
		return unknownToolkit
	}
	var value dbus.Variant
	err := c.ask(dest, atspiRootPath, atspiCallTimeout, "org.freedesktop.DBus.Properties.Get", atspiPrefix+"Application", "ToolkitName").Store(&value)
	toolkit, _ := value.Value().(string)
	if err == nil {
		c.mu.Lock()
		c.toolkits[dest] = toolkit
		c.mu.Unlock()
	}
	switch {
	case busKindOf(err) == busNoAnswer:
		lock = unknownToolkit
	case strings.EqualFold(toolkit, "qt") && !qtTakesConcurrentRequests(c, dest):
		lock = &sync.Mutex{}
	default:
		lock = nil
	}
	c.mu.Lock()
	if existing, ok := c.serial[dest]; ok && existing != unknownToolkit {
		lock = existing
	} else {
		c.serial[dest] = lock
	}
	c.mu.Unlock()
	return lock
}

// qtTakesConcurrentRequests is whether the Qt process is Qt 6 or later: the crash under concurrent requests was Qt
// 5's bridge (VLC, libQt5Core), and Qt 6 survives them: four concurrent Gets on Qt 6.4.2; so did
// a PyQt6 app). A version that cannot be read keeps the serialization.
func qtTakesConcurrentRequests(c *atspiClient, dest string) bool {
	var value dbus.Variant
	if c.ask(dest, atspiRootPath, atspiCallTimeout, "org.freedesktop.DBus.Properties.Get", atspiPrefix+"Application", "Version").Store(&value) != nil {
		return false
	}
	version, _ := value.Value().(string)
	major, err := strconv.Atoi(strings.SplitN(version, ".", 2)[0])
	return err == nil && major >= 6
}

// unknownToolkit is the lock a process whose toolkit could not be read is serialized by until it answers.
var unknownToolkit = &sync.Mutex{}

func (a *accessible) prop(iface, name string) (dbus.Variant, error) {
	var value dbus.Variant
	err := a.call("org.freedesktop.DBus.Properties.Get", atspiPrefix+iface, name).Store(&value)
	return value, err
}

func (a *accessible) stringProp(iface, name string) string {
	value, err := a.prop(iface, name)
	if err != nil {
		return ""
	}
	text, _ := value.Value().(string)
	return text
}

func (a *accessible) intProp(iface, name string) int {
	value, err := a.prop(iface, name)
	if err != nil {
		return 0
	}
	return variantInt(value)
}

func variantInt(value dbus.Variant) int {
	switch v := value.Value().(type) {
	case int32:
		return int(v)
	case uint32:
		return int(v)
	case int64:
		return int(v)
	}
	return 0
}

func (a *accessible) floatProp(iface, name string) (float64, bool) {
	value, err := a.prop(iface, name)
	if err != nil {
		return 0, false
	}
	v, ok := value.Value().(float64)
	return v, ok
}

func (a *accessible) Name() string        { return withoutMemoryLabel(a.stringProp("Accessible", "Name")) }
func (a *accessible) Description() string { return a.stringProp("Accessible", "Description") }
func (a *accessible) AccessibleID() string {
	return a.stringProp("Accessible", "AccessibleId")
}

func (a *accessible) ChildCount() int { return a.intProp("Accessible", "ChildCount") }

// maxEnumeratedChildren bounds a GetChildren call. A spreadsheet's table (it
// "manages descendants") reports billions of cells, made on demand: asking for
// all of them hangs the app (LibreOffice Calc grew past 4 GB), so such a node
// answers with the cells on screen instead.
const maxEnumeratedChildren = 2000

func (a *accessible) Children() []*accessible {
	children, _, _ := a.childList()
	return children
}

// unanswered is a call that got no answer in time (or was not sent to an app that had left one unanswered).
func unanswered(err error) bool {
	kind := busKindOf(err)
	return kind == busNoAnswer || kind == busSkipped
}

// childList is the node's children. cells: they are the visible part of a huge (descendant-managing) table rather
// than every child. truncated: the app left the listing unanswered, so what came back is not the whole list (an
// unanswered read is never "no children".
func (a *accessible) childList() (children []*accessible, cells, truncated bool) {
	value, err := a.prop("Accessible", "ChildCount")
	if err != nil {
		return nil, false, unanswered(err)
	}
	return a.childrenOf(variantInt(value))
}

// childrenOf is childList once the node's child count is known (a tree read asks for it with the node's other
// facts, so the listing costs one round trip more, not two).
func (a *accessible) childrenOf(count int) (children []*accessible, cells, truncated bool) {
	if count <= 0 {
		return nil, false, false
	}
	if count > maxEnumeratedChildren {
		if visible := a.visibleTableCells(); visible != nil {
			return visible, true, false
		}
		return a.indexedChildren(maxEnumeratedChildren), true, false
	}
	var refs []atspiRef
	err := a.call(atspiPrefix + "Accessible.GetChildren").Store(&refs)
	switch {
	case unanswered(err):
		return nil, false, true
	case err != nil:
		// Some toolkits do not implement GetChildren; fall back to indexing.
		return a.indexedChildren(count), false, false
	}
	children = make([]*accessible, 0, len(refs))
	for _, ref := range refs {
		if child := a.c.node(ref.Dest, ref.Path); child != nil {
			child.origin = a.origin
			children = append(children, child)
		}
	}
	return children, false, false
}

func (a *accessible) indexedChildren(count int) []*accessible {
	children := make([]*accessible, 0, count)
	for i := 0; i < count; i++ {
		if child := a.ChildAt(i); child != nil {
			children = append(children, child)
		}
	}
	return children
}

// visibleTableCells is the on-screen block of a huge table: the cells under its
// visible corners, and every row and column between (what Orca reads).
func (a *accessible) visibleTableCells() []*accessible {
	if !hasInterface(a.Interfaces(), "Table") {
		return nil
	}
	bounds := a.extentsIn(coordTypeWindow)
	if bounds == nil {
		return []*accessible{}
	}
	// The table's frame can be far larger than the window (a whole sheet): clip
	// to its visible part through the window's own size.
	clipW, clipH := bounds.Width, bounds.Height
	if window := a.windowAncestor(); window != nil {
		if wb := window.extentsIn(coordTypeWindow); wb != nil {
			clipW = minFloat(bounds.X+bounds.Width, wb.X+wb.Width) - bounds.X
			clipH = minFloat(bounds.Y+bounds.Height, wb.Y+wb.Height) - bounds.Y
		}
	}
	r0, c0, ok0 := a.cornerCell(bounds.X+2, bounds.Y+2, clipH, cornerStep)
	r1, c1, ok1 := a.cornerCell(bounds.X+clipW-3, bounds.Y+clipH-3, clipH, -cornerStep)
	if !ok0 || !ok1 || r1 < r0 || c1 < c0 {
		// No cell under the corners: the block is unknown, so the children are listed in order instead.
		return nil
	}
	// A cap keeps a tiny zoom from asking for thousands of cells.
	if r1-r0 > 80 {
		r1 = r0 + 80
	}
	if c1-c0 > 40 {
		c1 = c0 + 40
	}
	cols := c1 - c0 + 1
	found := make([]*accessible, (r1-r0+1)*cols)
	// Requests in flight together: the app answers them in order, but the
	// round trips overlap.
	var wg sync.WaitGroup
	limit := make(chan struct{}, 32)
	for r := r0; r <= r1; r++ {
		for c := c0; c <= c1; c++ {
			wg.Add(1)
			limit <- struct{}{}
			go func(slot, r, c int) {
				defer wg.Done()
				defer func() { <-limit }()
				var ref atspiRef
				if a.call(atspiPrefix+"Table.GetAccessibleAt", int32(r), int32(c)).Store(&ref) == nil {
					if cell := a.c.node(ref.Dest, ref.Path); cell != nil {
						cell.isCell = true
						cell.origin = a.origin
						found[slot] = cell
					}
				}
			}((r-r0)*cols+(c-c0), r, c)
		}
	}
	wg.Wait()
	cells := make([]*accessible, 0, len(found))
	for _, cell := range found {
		if cell != nil {
			cells = append(cells, cell)
		}
	}
	return cells
}

// cornerStep is how far a corner probe moves when it lands on no cell: past a column header row (GtkTreeView puts
// its headers inside the table), a few probes at most.
const cornerStep = 8

// cornerCell is the row and column of the first cell found from (x, y), moving by step along y within span.
func (a *accessible) cornerCell(x, y, span, step float64) (int, int, bool) {
	for moved := 0.0; moved < span; moved += math.Abs(step) {
		if cell := a.cellAtPoint(x, y+math.Copysign(moved, step)); cell != nil {
			if r, c := a.cellPosition(cell); r >= 0 && c >= 0 {
				return r, c, true
			}
		}
	}
	return 0, 0, false
}

func (a *accessible) cellAtPoint(x, y float64) *accessible {
	var ref atspiRef
	if a.call(atspiPrefix+"Component.GetAccessibleAtPoint", int32(x), int32(y), coordTypeWindow).Store(&ref) != nil {
		return nil
	}
	return a.c.node(ref.Dest, ref.Path)
}

// cellPosition is a cell's row and column in its table.
func (a *accessible) cellPosition(cell *accessible) (int, int) {
	var row, col int32 = -1, -1
	var span1, span2 int32
	var selected bool
	if cell.call(atspiPrefix+"TableCell.GetRowColumnSpan").Store(&selected, &row, &col, &span1, &span2) == nil && row >= 0 {
		return int(row), int(col)
	}
	index := cell.IndexInParent()
	if index < 0 {
		return -1, -1
	}
	_ = a.call(atspiPrefix+"Table.GetRowAtIndex", int32(index)).Store(&row)
	_ = a.call(atspiPrefix+"Table.GetColumnAtIndex", int32(index)).Store(&col)
	return int(row), int(col)
}

func (a *accessible) windowAncestor() *accessible {
	node := a
	for i := 0; i < 64 && node != nil; i++ {
		parent := node.Parent()
		if parent == nil {
			return node
		}
		if role := parent.RoleName(); role == "application" {
			return node
		}
		node = parent
	}
	return nil
}

// wake asks for the object's attributes and relations, as a screen reader does.
// Chromium and Electron drop their accessibility tree when it goes unused (and
// after a run of input with no assistive activity, which is what an agent's
// typing looks like); these two calls bring it back at once.
func (a *accessible) wake() {
	var attributes map[string]string
	var relations []struct {
		Type    uint32
		Targets []atspiRef
	}
	_ = a.call(atspiPrefix + "Accessible.GetAttributes").Store(&attributes)
	_ = a.call(atspiPrefix + "Accessible.GetRelationSet").Store(&relations)
}

// relationLabelledBy is ATSPI_RELATION_LABELLED_BY.
const relationLabelledBy = 2

// labelledByName is the text of the labels a control names as its own (GTK2
// and GTK3 forms leave an entry unnamed and point it at its "Width:" label):
// macOS gives such a field its AXTitleUIElement's title. A GTK4 menu item's
// label is a nameless node whose Text holds the words. A
// target that is a password field is never read: its text is the secret.
func (a *accessible) labelledByName() string {
	var relations []struct {
		Type    uint32
		Targets []atspiRef
	}
	if a.call(atspiPrefix+"Accessible.GetRelationSet").Store(&relations) != nil {
		return ""
	}
	var parts []string
	for _, relation := range relations {
		if relation.Type != relationLabelledBy {
			continue
		}
		for _, target := range relation.Targets {
			label := a.c.node(target.Dest, target.Path)
			if label == nil || label.RoleName() == passwordRole {
				continue
			}
			name := strings.TrimSpace(label.Name())
			if name == "" && hasInterface(label.Interfaces(), "Text") {
				name = strings.TrimSpace(cleanText(label.FullText()))
			}
			if name != "" {
				parts = append(parts, name)
			}
		}
	}
	return strings.Join(parts, " ")
}

// passwordRole is ATSPI_ROLE_PASSWORD_TEXT (40): its value is never read, so no plaintext leaves (GTK4's
// password-like entries answer GetText in clear).
const passwordRole = "password text"

// labelledRoles are the controls whose name may live in a label beside them.
var labelledRoles = map[string]bool{"text": true, "entry": true, "password text": true, "spin button": true,
	"combo box": true, "slider": true, "editbar": true, "list": true, "list box": true, "tree table": true, "table": true}

func (a *accessible) ChildAt(index int) *accessible {
	var ref atspiRef
	if err := a.call(atspiPrefix+"Accessible.GetChildAtIndex", int32(index)).Store(&ref); err != nil {
		return nil
	}
	child := a.c.node(ref.Dest, ref.Path)
	if child != nil {
		child.origin = a.origin
	}
	return child
}

func (a *accessible) Parent() *accessible {
	value, err := a.prop("Accessible", "Parent")
	if err != nil {
		return nil
	}
	var ref atspiRef
	if err := dbus.Store([]any{value.Value()}, &ref); err != nil {
		return nil
	}
	return a.c.node(ref.Dest, ref.Path)
}

func (a *accessible) IndexInParent() int {
	var index int32
	if err := a.call(atspiPrefix + "Accessible.GetIndexInParent").Store(&index); err != nil {
		return -1
	}
	return int(index)
}

// RoleName is libatspi's canonical name for the role number; the toolkit's own
// wording is the fallback for roles newer than the table.
func (a *accessible) RoleName() string {
	var role uint32
	if err := a.call(atspiPrefix + "Accessible.GetRole").Store(&role); err == nil && role > 0 && int(role) < len(atspiRoleNames)-1 {
		return atspiRoleNames[role]
	}
	var name string
	if err := a.call(atspiPrefix + "Accessible.GetRoleName").Store(&name); err != nil {
		return ""
	}
	return name
}

type stateSet [2]uint32

func (s stateSet) has(state int) bool {
	if state < 0 || state >= 64 {
		return false
	}
	return s[state/32]&(1<<(uint(state)%32)) != 0
}

// asIfShown is how a node reads when its window is not on screen (covered,
// minimized, behind GNOME's overview): toolkits then clear SHOWING everywhere, so
// what the toolkit means to show (VISIBLE) counts as showing, as a macOS AX tree
// reads a covered window in full.
func asIfShown(states stateSet, windowShowing bool) stateSet {
	if windowShowing || !states.has(stateVisible) {
		return states
	}
	states[stateShowing/32] |= 1 << (uint(stateShowing) % 32)
	return states
}

func (a *accessible) States() stateSet {
	set, _ := a.statesRead()
	return set
}

// statesRead is the state set, or why it could not be read.
func (a *accessible) statesRead() (stateSet, error) {
	var raw []uint32
	var set stateSet
	if err := a.call(atspiPrefix + "Accessible.GetState").Store(&raw); err != nil {
		return set, err
	}
	for i := 0; i < len(raw) && i < 2; i++ {
		set[i] = raw[i]
	}
	return set, nil
}

func (a *accessible) Interfaces() []string {
	var names []string
	_ = a.call(atspiPrefix + "Accessible.GetInterfaces").Store(&names)
	return names
}

func hasInterface(interfaces []string, name string) bool {
	for _, item := range interfaces {
		if strings.EqualFold(item, atspiPrefix+name) || strings.EqualFold(item, name) {
			return true
		}
	}
	return false
}

func (a *accessible) Attributes() map[string]string {
	attributes := map[string]string{}
	_ = a.call(atspiPrefix + "Accessible.GetAttributes").Store(&attributes)
	return attributes
}

func (a *accessible) ToolkitName() string {
	return a.stringProp("Application", "ToolkitName")
}

// PID is the process behind the bus name that owns this object.
func (a *accessible) PID() int {
	a.c.mu.Lock()
	pid, ok := a.c.pids[a.Dest]
	a.c.mu.Unlock()
	if ok {
		return pid
	}
	var value uint32
	ctx, cancel := contextWithTimeout(atspiCallTimeout)
	defer cancel()
	if err := a.c.conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.GetConnectionUnixProcessID", 0, a.Dest).Store(&value); err != nil {
		return 0
	}
	pid = int(value)
	a.c.mu.Lock()
	a.c.pids[a.Dest] = pid
	a.c.mu.Unlock()
	return pid
}

// Extents in screen coordinates. Hidden or unrealised widgets report G_MININT
// origins or empty sizes; those come back as nil.
func (a *accessible) Extents() *frame {
	return a.extentsIn(coordTypeScreen)
}

func (a *accessible) extentsIn(coordType uint32) *frame {
	f, _ := a.placedIn(coordType)
	return f
}

// placedIn is extentsIn, and whether the toolkit put the node at its off-screen mark: GTK3 gives a row scrolled out
// of its list (and a hidden widget) the position INT32_MIN with its real size.
func (a *accessible) placedIn(coordType uint32) (*frame, bool) {
	var rect struct{ X, Y, W, H int32 }
	if err := a.call(atspiPrefix+"Component.GetExtents", coordType).Store(&rect); err != nil {
		return nil, false
	}
	if rect.W > 0 && rect.H > 0 && (rect.X == math.MinInt32 || rect.Y == math.MinInt32) {
		return nil, true
	}
	return checkedFrame(rect.X, rect.Y, rect.W, rect.H), false
}

func checkedFrame(x, y, w, h int32) *frame {
	rect := struct{ X, Y, W, H int32 }{x, y, w, h}
	if rect.W <= 0 || rect.H <= 0 || rect.W > maxReasonableSize || rect.H > maxReasonableSize {
		return nil
	}
	if rect.X < -maxReasonableSize || rect.Y < -maxReasonableSize || rect.X > maxReasonableSize || rect.Y > maxReasonableSize {
		return nil
	}
	return &frame{X: float64(rect.X), Y: float64(rect.Y), Width: float64(rect.W), Height: float64(rect.H)}
}

// localFrame is the node's frame in its window's points (from the window's
// top-left). Toolkits whose screen positions are right on X11 are measured on
// the screen against the window's origin: LibreOffice's window-relative
// positions disagree between its menu bar and its grid (by 12 px) while its
// screen positions are exact. GTK4 reports every screen position as its window
// position, and Wayland has no screen positions: there, window-relative.
func (a *accessible) localFrame() *frame {
	f, _ := a.localPlacement()
	return f
}

// localPlacement is localFrame and whether the node sits at the toolkit's off-screen mark (placedIn).
func (a *accessible) localPlacement() (*frame, bool) {
	if a.origin != nil && a.c.screenPositionsHold(a.Dest) {
		// No screen frame there is no frame: the window-relative one of the same object is as empty (a hidden or
		// scrolled-out GTK3 row), and asking for it doubled the reads of a long list.
		screen, marked := a.placedIn(coordTypeScreen)
		if screen != nil {
			return &frame{X: screen.X - a.origin.X, Y: screen.Y - a.origin.Y, Width: screen.Width, Height: screen.Height}, false
		}
		return nil, marked
	}
	return a.placedIn(coordTypeWindow)
}

// screenPositionsHold is whether the process behind dest reports true screen
// positions (cached per process).
func (c *atspiClient) screenPositionsHold(dest string) bool {
	c.mu.Lock()
	held, known := c.screenOK[dest]
	c.mu.Unlock()
	if known {
		return held
	}
	held = !isWaylandSession()
	if held {
		app := c.node(dest, atspiRootPath)
		value, err := app.prop("Application", "ToolkitName")
		if err != nil {
			// Unread decides nothing: window-relative positions now, asked again next time.
			return false
		}
		toolkit, _ := value.Value().(string)
		toolkit = strings.ToLower(toolkit)
		version := app.stringProp("Application", "Version")
		if toolkit == "gtk" && strings.HasPrefix(version, "4") || toolkit == "" {
			held = false
		}
	}
	c.mu.Lock()
	c.screenOK[dest] = held
	c.mu.Unlock()
	return held
}

func (a *accessible) GrabFocus() bool {
	var ok bool
	_ = a.call(atspiPrefix + "Component.GrabFocus").Store(&ok)
	return ok
}

func (a *accessible) ScrollTo(scrollType uint32) bool {
	var ok bool
	_ = a.call(atspiPrefix+"Component.ScrollTo", scrollType).Store(&ok)
	return ok
}

type atspiAction struct {
	Name        string
	Description string
}

// Actions reads each action by its index. Action.GetActions would abort a GTK
// app on Ubuntu 22.04: libatk-bridge 2.38 writes four strings into its a(sss)
// reply, which libdbus treats as fatal (gedit died at each read).
// GetName gives the canonical names ("click", "activate") that callers pass back.
func (a *accessible) Actions() []atspiAction {
	count := a.intProp("Action", "NActions")
	if count > 64 {
		count = 64
	}
	actions := make([]atspiAction, count)
	var wg sync.WaitGroup
	for i := range actions {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = a.call(atspiPrefix+"Action.GetName", int32(i)).Store(&actions[i].Name)
			_ = a.call(atspiPrefix+"Action.GetDescription", int32(i)).Store(&actions[i].Description)
		}(i)
	}
	wg.Wait()
	nameUnnamedAction(actions)
	return actions
}

// nameUnnamedAction calls a first action with no name "click": LibreOffice's
// GTK3 controls answer GetActions and GetName with "" for their one action,
// which is the press.
func nameUnnamedAction(actions []atspiAction) {
	if len(actions) > 0 && actions[0].Name == "" && actions[0].Description == "" {
		actions[0].Name = "click"
	}
}

func (a *accessible) CharacterCount() int { return a.intProp("Text", "CharacterCount") }
func (a *accessible) CaretOffset() int    { return a.intProp("Text", "CaretOffset") }

func (a *accessible) Text(start, end int) string {
	var text string
	_ = a.call(atspiPrefix+"Text.GetText", int32(start), int32(end)).Store(&text)
	return text
}

// FullText reads the whole text. GTK4 answers GetText(0, -1) with "", so the end
// offset is always explicit.
func (a *accessible) FullText() string {
	return a.Text(0, a.CharacterCount())
}

func (a *accessible) SetCaretOffset(offset int) bool {
	var ok bool
	_ = a.call(atspiPrefix+"Text.SetCaretOffset", int32(offset)).Store(&ok)
	return ok
}

func (a *accessible) Selections() [][2]int {
	var count int32
	if err := a.call(atspiPrefix + "Text.GetNSelections").Store(&count); err != nil {
		return nil
	}
	var selections [][2]int
	for i := int32(0); i < count && i < 32; i++ {
		var start, end int32
		if err := a.call(atspiPrefix+"Text.GetSelection", i).Store(&start, &end); err == nil && end > start {
			selections = append(selections, [2]int{int(start), int(end)})
		}
	}
	return selections
}

func (a *accessible) SetSelection(start, end int) bool {
	var ok bool
	if err := a.call(atspiPrefix+"Text.SetSelection", int32(0), int32(start), int32(end)).Store(&ok); err == nil && ok {
		return true
	}
	_ = a.call(atspiPrefix+"Text.AddSelection", int32(start), int32(end)).Store(&ok)
	return ok
}

func (a *accessible) CurrentValue() (float64, bool) { return a.floatProp("Value", "CurrentValue") }

// generateKeyboardEvent / generateMouseEvent go through the registry's device
// event controller. They are the last-resort input path (what libatspi uses).
func (c *atspiClient) generateKeyboardEvent(keycode int, keystring string, synthType uint32) error {
	obj := c.conn.Object(atspiRegistry, atspiDECPath)
	ctx, cancel := contextWithTimeout(atspiCallTimeout)
	defer cancel()
	return obj.CallWithContext(ctx, atspiPrefix+"DeviceEventController.GenerateKeyboardEvent", 0, int32(keycode), keystring, synthType).Err
}

func (c *atspiClient) generateMouseEvent(x, y int, event string) error {
	obj := c.conn.Object(atspiRegistry, atspiDECPath)
	ctx, cancel := contextWithTimeout(atspiCallTimeout)
	defer cancel()
	return obj.CallWithContext(ctx, atspiPrefix+"DeviceEventController.GenerateMouseEvent", 0, int32(x), int32(y), event).Err
}

// Atspi key synth types.
const (
	keySynthPress        = uint32(0)
	keySynthRelease      = uint32(1)
	keySynthPressRelease = uint32(2)
	keySynthSym          = uint32(3)
	keySynthString       = uint32(4)
)

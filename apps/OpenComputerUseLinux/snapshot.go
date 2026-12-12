package main

// get_app_state in process: the app's front window read by readWindow (each level's reads in flight together), then
// the nodes kept within the request's budget, controls ahead of other nodes and of what collections hold, printed one
// indexed line each in document order. The picture is the window's own pixels (captureWindowImageID), never the
// screen area it covers.

import (
	"bytes"
	"container/heap"
	"encoding/base64"
	"fmt"
	"image/png"
	"math"
	"slices"
	"strings"
)

const (
	defaultMaxTreeNodes  = 1200
	defaultMaxTreeDepth  = 64
	defaultTextLimit     = 500
	truncatedTreeLine    = "[Accessibility tree truncated: prioritized visible controls; some nodes were omitted.]"
	incompleteFocusLine  = "[Focus search incomplete: node/depth budget reached.]"
	emptyWebAreaHintLine = "Note: web content is empty in AT-SPI; launch Chromium and Electron apps with --force-renderer-accessibility to expose page controls."
)

// Roles that hold many rows, and roles a person operates: within the budget, controls outside collections are kept
// first, then other nodes, then controls and other nodes inside collections, then hidden ones.
var (
	collectionRoles = map[string]bool{"table": true, "tree": true, "tree table": true, "list": true, "list box": true,
		"scroll pane": true}
	controlRoles = map[string]bool{"push button": true, "check box": true, "radio button": true, "toggle button": true,
		"entry": true, passwordRole: true, "combo box": true, "slider": true, "spin button": true}
)

// buildSnapshot reads request.App's front window.
func buildSnapshot(client *atspiClient, request linuxRequest) (*appSnapshot, error) {
	app, err := resolveApp(client, request.App)
	if err != nil {
		return nil, err
	}
	window, err := mainWindowOf(app)
	if err != nil {
		return nil, err
	}
	textLimit := snapshotTextLimit(request.TextLimit)
	maxNodes := positiveOr(request.MaxTreeNodes, defaultMaxTreeNodes)
	maxDepth := positiveOr(request.MaxTreeDepth, defaultMaxTreeDepth)
	bounds := windowScreenFrame(window, app.pid)
	snapshot := &appSnapshot{
		App:          appDescriptor{Name: app.name, BundleIdentifier: app.name, PID: app.pid},
		WindowTitle:  limitText(window.Name(), textLimit),
		WindowBounds: bounds,
	}
	if request.IncludeAX == nil || *request.IncludeAX {
		scan := scanLimit(maxNodes)
		// One level past the budget, so a node at the depth limit is known to hold more.
		root, focused := readWindow(window, bounds, axReadOptions{maxDepth: maxDepth + 1, maxNodes: scan, maxReads: 2 * scan, textLimit: textLimit})
		viewport := &frame{Width: rectWidth(bounds), Height: rectHeight(bounds)}
		picks, truncated := prioritizedNodes(root, maxNodes, maxDepth, scan, viewport)
		snapshot.Elements, snapshot.TreeLines = renderTree(picks, window.ref(), window.ToolkitName())
		if truncated {
			snapshot.TreeLines = append(snapshot.TreeLines, truncatedTreeLine)
		} else if hasOnlyEmptyWebDocuments(picks, maxDepth) {
			snapshot.TreeLines = append(snapshot.TreeLines, emptyWebAreaHintLine)
		}
		// The focus is reported when it is within the budget, as the shared runtimes' bounded focus search does.
		if focused != nil && !slices.ContainsFunc(picks, func(p treePick) bool { return p.node == focused }) {
			focused = nil
		}
		if focused != nil {
			snapshot.FocusedSummary = strings.TrimSpace(focused.atspiRole + " " + focused.title)
			snapshot.SelectedText = selectedText(focused, textLimit)
		} else if truncated {
			snapshot.TreeLines = append(snapshot.TreeLines, incompleteFocusLine)
		}
	}
	if request.IncludeScreenshot == nil || *request.IncludeScreenshot {
		snapshot.ScreenshotPNGBase64 = windowPictureBase64(windows.idFor(window, app.pid), bounds)
	}
	return snapshot, nil
}

// snapshotTextLimit is the request's text_limit: "max" keeps whole strings (-1), anything else not a positive whole
// number is the default.
func snapshotTextLimit(value any) int {
	switch v := value.(type) {
	case string:
		if strings.EqualFold(v, "max") {
			return -1
		}
	case int:
		return positiveOr(v, defaultTextLimit)
	case float64:
		if v == math.Trunc(v) {
			return positiveOr(int(v), defaultTextLimit)
		}
	}
	return defaultTextLimit
}

func positiveOr(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}

// scanLimit is how many nodes are read to choose maxNodes from.
func scanLimit(maxNodes int) int { return max(64, min(maxNodes, 2500)*4) }

type treePick struct {
	node  *axNode
	depth int
	path  []int
}

type queuedPick struct {
	treePick
	rank, seq  int
	collection bool
	viewport   *frame
}

type pickQueue []queuedPick

func (q pickQueue) Len() int { return len(q) }
func (q pickQueue) Less(i, j int) bool {
	return q[i].rank < q[j].rank || q[i].rank == q[j].rank && q[i].seq < q[j].seq
}
func (q pickQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *pickQueue) Push(x any)   { *q = append(*q, x.(queuedPick)) }
func (q *pickQueue) Pop() any {
	old := *q
	last := old[len(old)-1]
	*q = old[:len(old)-1]
	return last
}

// prioritizedNodes keeps at most maxNodes of the read tree, best rank first, and returns them in document order.
// truncated says some read node was left out or the read itself stopped at its scan limit.
func prioritizedNodes(root *axNode, maxNodes, maxDepth, scan int, viewport *frame) ([]treePick, bool) {
	queue := &pickQueue{}
	seq, read := 0, 0
	enqueue := func(n *axNode, depth int, path []int, inCollection bool, view *frame) {
		read++
		collection := inCollection || collectionRoles[n.atspiRole]
		hidden := n.offscreen
		if collection && n.frame != nil && view != nil && !framesIntersect(n.frame, view) {
			hidden = true
		}
		if n.atspiRole == "scroll pane" && n.frame != nil {
			view = intersectFrames(view, n.frame)
		}
		control := controlRoles[n.atspiRole] || n.atspiRole == "text" && hasInterface(n.interfaces, "EditableText")
		rank := 1
		switch {
		case hidden:
			rank = 4
		case collection && control:
			rank = 2
		case collection:
			rank = 3
		case control:
			rank = 0
		}
		seq++
		heap.Push(queue, queuedPick{treePick: treePick{node: n, depth: depth, path: path}, rank: rank, seq: seq,
			collection: collection, viewport: view})
	}
	enqueue(root, 0, []int{0}, false, viewport)
	var picks []treePick
	truncated := false
	for queue.Len() > 0 && len(picks) < maxNodes {
		next := heap.Pop(queue).(queuedPick)
		picks = append(picks, next.treePick)
		if next.depth >= maxDepth {
			truncated = truncated || len(next.node.children) > 0
			continue
		}
		for i, child := range next.node.children {
			enqueue(child, next.depth+1, append(slices.Clone(next.path), i), next.collection, next.viewport)
		}
	}
	slices.SortFunc(picks, func(a, b treePick) int { return slices.Compare(a.path, b.path) })
	return picks, truncated || queue.Len() > 0 || read >= scan
}

func framesIntersect(a, b *frame) bool {
	return a.X < b.X+b.Width && b.X < a.X+a.Width && a.Y < b.Y+b.Height && b.Y < a.Y+a.Height
}

func intersectFrames(a, b *frame) *frame {
	if a == nil {
		copy := *b
		return &copy
	}
	x, y := max(a.X, b.X), max(a.Y, b.Y)
	return &frame{X: x, Y: y, Width: max(0, min(a.X+a.Width, b.X+b.Width)-x), Height: max(0, min(a.Y+a.Height, b.Y+b.Height)-y)}
}

// renderTree numbers the picks and prints a line each: "index role name Value: … Secondary Actions: … Frame: {…}",
// indented one tab per level under the window.
func renderTree(picks []treePick, window atspiRef, toolkit string) ([]elementRecord, []string) {
	records := make([]elementRecord, 0, len(picks))
	lines := make([]string, 0, len(picks))
	for index, pick := range picks {
		n := pick.node
		value := n.value
		if n.atspiRole == passwordRole {
			value = ""
		}
		actions := shownActions(n)
		record := elementRecord{
			Index:                index,
			RuntimeID:            pick.path,
			AutomationID:         n.identifier,
			Name:                 n.title,
			ControlType:          n.atspiRole,
			LocalizedControlType: n.atspiRole,
			ClassName:            toolkit,
			Value:                value,
			Actions:              actions,
			window:               window,
		}
		if n.frame != nil {
			f := *n.frame
			record.Frame = &f
		}
		if n.elem != nil {
			record.ref = n.elem.ref()
		}
		records = append(records, record)
		lines = append(lines, strings.Repeat("\t", pick.depth+1)+treeLine(record, nodeFlags(n, actions)))
		if n.cut || pick.depth == 0 && len(n.children) == 0 && n.frame != nil && n.frame.Width > 0 && n.frame.Height > 0 {
			lines = append(lines, strings.Repeat("\t", pick.depth+2)+notReadLine)
		}
	}
	return records, lines
}

// hasOnlyEmptyWebDocuments reports whether the rendered tree includes at least
// one AT-SPI "document web" container and every such container has zero
// children (without being cut off by a read error or the depth limit).
// Chromium and Electron apps started without --force-renderer-accessibility
// commonly register their window on AT-SPI with an empty document web node.
func hasOnlyEmptyWebDocuments(picks []treePick, maxDepth int) bool {
	sawWebDoc := false
	for _, pick := range picks {
		n := pick.node
		if n == nil || n.atspiRole != "document web" {
			continue
		}
		sawWebDoc = true
		if len(n.children) > 0 || n.cut || pick.depth >= maxDepth {
			return false
		}
	}
	return sawWebDoc
}

// shownActions are the node's AT-SPI action names a line prints: GTK 4 lists its widget plumbing (clipboard.copy,
// menu.popup...) on plain nodes and its window's named actions (page.save, win.open...) by the dozen; they stay
// invokable by name.
func shownActions(n *axNode) []string {
	plain := !n.states.has(stateEditable) && n.atspiRole != "link"
	var names []string
	for _, name := range n.atspiNames {
		if plain && hasAnyPrefix(name, gtk4LabelPlumbing) || strings.Contains(name, ".") {
			continue
		}
		names = append(names, name)
	}
	return names
}

// nodeFlags are the states a line names in parentheses, as the macOS tree names its traits.
func nodeFlags(n *axNode, actions []string) []string {
	var flags []string
	for _, state := range []struct {
		on   bool
		name string
	}{
		{n.states.has(stateChecked), "checked"},
		{n.states.has(stateSelected), "selected"},
		{n.states.has(stateExpandable) && n.states.has(stateExpanded), "expanded"},
		{n.states.has(stateExpandable) && !n.states.has(stateExpanded), "collapsed"},
		{n.states.has(statePressed), "pressed"},
		{n.offscreen, "offscreen"},
		{isDisabled(n.states, len(actions) > 0 || n.states.has(stateFocusable)), "disabled"},
	} {
		if state.on {
			flags = append(flags, state.name)
		}
	}
	return flags
}

func treeLine(record elementRecord, flags []string) string {
	role := record.LocalizedControlType
	if role == "" {
		role = "element"
	}
	title := record.Name
	if title == "" {
		title = record.AutomationID
	}
	var line strings.Builder
	fmt.Fprintf(&line, "%d %s %s", record.Index, role, title)
	if record.Value != "" && record.Value != title {
		line.WriteString(" Value: " + strings.NewReplacer("\r", `\r`, "\n", `\n`).Replace(record.Value))
	}
	if len(flags) > 0 {
		line.WriteString(" (" + strings.Join(flags, ", ") + ")")
	}
	if len(record.Actions) > 0 {
		line.WriteString(" Secondary Actions: " + strings.Join(record.Actions, ", "))
	}
	if f := record.Frame; f != nil {
		fmt.Fprintf(&line, " Frame: {x: %d, y: %d, width: %d, height: %d}",
			int(math.RoundToEven(f.X)), int(math.RoundToEven(f.Y)), int(math.RoundToEven(f.Width)), int(math.RoundToEven(f.Height)))
	}
	return strings.TrimRight(line.String(), " ")
}

// selectedText is the focused element's selected text, when there is any; a password field's is never read.
func selectedText(focused *axNode, textLimit int) string {
	if focused.elem == nil || !hasInterface(focused.interfaces, "Text") || focused.atspiRole == passwordRole {
		return ""
	}
	selections := focused.elem.Selections()
	if len(selections) == 0 {
		return ""
	}
	return limitText(focused.elem.Text(selections[0][0], selections[0][1]), textLimit)
}

// windowPictureBase64 is the window's picture as base64 PNG, "" when there is none to give (a compositor refusing
// capture, a blank window): the snapshot then carries no image.
func windowPictureBase64(windowID int, bounds *frame) string {
	img, err := captureWindowImageID(windowID, bounds)
	if err != nil {
		return ""
	}
	var buffer bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buffer, img); err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(buffer.Bytes())
}

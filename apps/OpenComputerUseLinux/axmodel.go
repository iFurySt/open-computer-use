package main

// The AX-shaped view of an AT-SPI tree: every node read once, in parallel, with its AT-SPI role and actions and the
// macOS accessibility vocabulary (AXButton, AXTextField, AXPress) the actions and checks are written in, so they need
// no per-toolkit cases.

import (
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// axNode is what accessibility said about a node, where it
// is in its window, and (once a store numbered it) its stable ID.
type axNode struct {
	elem *accessible // the live element; nil for text read from a picture

	identity        axIdentity
	role            string // AXButton, AXStaticText...
	subrole         string
	roleDescription string // "button", "text field": printed as the role
	title           string
	description     string
	value           string
	hasValue        bool
	valueType       string // "float", "boolean" when settable and not text
	settable        bool
	help            string
	placeholder     string
	identifier      string
	url             string
	details         string
	rows, columns   string
	selected        *bool
	enabled         bool
	expanded        *bool
	focused         bool
	actions         []string // AX action names
	atspiNames      []string // the AT-SPI action names, in index order, each once
	frame           *frame   // window points
	text            string   // a text view's visible part, printed under its line
	hasText         bool
	cut             bool // the app left its child listing unanswered: more may be under it
	offscreen       bool // at the toolkit's off-screen mark: meant to be shown, scrolled out of view
	inWeb           bool // inside a web document, where a DOM id identifies
	children        []*axNode

	// AT-SPI facts kept for actions.
	atspiRole    string
	atspiActions map[string]int // AX action name -> AT-SPI action index
	states       stateSet
	interfaces   []string
}

type axIdentity struct {
	role        string
	title       string
	identifier  string
	description string
}

// --- role translation ---------------------------------------------------------

type axRoleInfo struct {
	role, subrole, description string
}

var atspiToAX = map[string]axRoleInfo{
	"push button":           {"AXButton", "", "button"},
	"button":                {"AXButton", "", "button"},
	"push button menu":      {"AXMenuButton", "", "menu button"},
	"toggle button":         {"AXCheckBox", "AXToggle", "toggle button"},
	"check box":             {"AXCheckBox", "", "checkbox"},
	"switch":                {"AXCheckBox", "AXSwitch", "switch"},
	"radio button":          {"AXRadioButton", "", "radio button"},
	"entry":                 {"AXTextField", "", "text field"},
	"password text":         {"AXTextField", "AXSecureTextField", "secure text field"},
	"spin button":           {"AXIncrementor", "", "stepper"},
	"label":                 {"AXStaticText", "", "text"},
	"static":                {"AXStaticText", "", "text"},
	"caption":               {"AXStaticText", "", "text"},
	"accelerator label":     {"AXStaticText", "", "text"},
	"heading":               {"AXHeading", "", "heading"},
	"link":                  {"AXLink", "", "link"},
	"combo box":             {"AXPopUpButton", "", "pop up button"},
	"menu bar":              {"AXMenuBar", "", "menu bar"},
	"menu":                  {"AXMenu", "", "menu"},
	"menu item":             {"AXMenuItem", "", "menu item"},
	"check menu item":       {"AXMenuItem", "", "menu item"},
	"radio menu item":       {"AXMenuItem", "", "menu item"},
	"tearoff menu item":     {"AXMenuItem", "", "menu item"},
	"page tab list":         {"AXTabGroup", "", "tab group"},
	"page tab":              {"AXRadioButton", "AXTabButton", "tab"},
	"list":                  {"AXList", "", "list"},
	"list box":              {"AXList", "", "list"},
	"description list":      {"AXList", "", "list"},
	"list item":             {"AXGroup", "", "list item"},
	"table":                 {"AXTable", "", "table"},
	"tree table":            {"AXOutline", "", "outline"},
	"tree":                  {"AXOutline", "", "outline"},
	"table row":             {"AXRow", "", "row"},
	"tree item":             {"AXRow", "AXOutlineRow", "outline row"},
	"table cell":            {"AXCell", "", "cell"},
	"table row header":      {"AXCell", "", "row header"},
	"table column header":   {"AXCell", "", "column header"},
	"column header":         {"AXCell", "", "column header"},
	"row header":            {"AXCell", "", "row header"},
	"slider":                {"AXSlider", "", "slider"},
	"scroll bar":            {"AXScrollBar", "", "scroll bar"},
	"scroll pane":           {"AXScrollArea", "", "scroll area"},
	"viewport":              {"AXGroup", "", "group"},
	"document web":          {"AXWebArea", "", "HTML content"},
	"document text":         {"AXTextArea", "", "text entry area"},
	"document spreadsheet":  {"AXScrollArea", "", "spreadsheet"},
	"document presentation": {"AXGroup", "", "presentation"},
	"document email":        {"AXWebArea", "", "HTML content"},
	"document frame":        {"AXWebArea", "", "HTML content"},
	"html container":        {"AXWebArea", "", "HTML content"},
	"frame":                 {"AXWindow", "AXStandardWindow", "standard window"},
	"window":                {"AXWindow", "AXStandardWindow", "standard window"},
	"dialog":                {"AXWindow", "AXDialog", "dialog"},
	"file chooser":          {"AXWindow", "AXDialog", "dialog"},
	"alert":                 {"AXWindow", "AXDialog", "alert"},
	"tool bar":              {"AXToolbar", "", "toolbar"},
	"status bar":            {"AXGroup", "", "status bar"},
	"split pane":            {"AXSplitGroup", "", "split group"},
	"separator":             {"AXSplitter", "", "splitter"},
	"image":                 {"AXImage", "", "image"},
	"icon":                  {"AXImage", "", "image"},
	"canvas":                {"AXImage", "", "image"},
	"drawing area":          {"AXImage", "", "image"},
	"animation":             {"AXImage", "", "image"},
	"progress bar":          {"AXProgressIndicator", "", "progress indicator"},
	"level bar":             {"AXLevelIndicator", "", "level indicator"},
	"tool tip":              {"AXHelpTag", "", "help tag"},
	"terminal":              {"AXTextArea", "", "text entry area"},
	"application":           {"AXApplication", "", "application"},
	"popup menu":            {"AXMenu", "", "menu"},
	"form":                  {"AXGroup", "", "form"},
	"article":               {"AXGroup", "", "article"},
	"landmark":              {"AXGroup", "", "group"},
	"section":               {"AXGroup", "", "group"},
	"panel":                 {"AXGroup", "", "group"},
	"filler":                {"AXGroup", "", "group"},
	"grouping":              {"AXGroup", "", "group"},
	"paragraph":             {"AXGroup", "", "group"},
	"block quote":           {"AXGroup", "", "group"},
	"layered pane":          {"AXGroup", "", "group"},
	"root pane":             {"AXGroup", "", "group"},
	"glass pane":            {"AXGroup", "", "group"},
	"option pane":           {"AXGroup", "", "group"},
	"internal frame":        {"AXGroup", "", "group"},
	"redundant object":      {"AXGroup", "", "group"},
	"notification":          {"AXGroup", "", "notification"},
	"calendar":              {"AXGroup", "", "calendar"},
	"date editor":           {"AXDateField", "", "date field"},
	"math":                  {"AXGroup", "", "math"},
	"comment":               {"AXGroup", "", "comment"},
	"footnote":              {"AXGroup", "", "footnote"},
	"mark":                  {"AXStaticText", "", "text"},
	"subscript":             {"AXStaticText", "", "text"},
	"superscript":           {"AXStaticText", "", "text"},
	"content deletion":      {"AXStaticText", "", "text"},
	"content insertion":     {"AXStaticText", "", "text"},
	"rating":                {"AXLevelIndicator", "", "level indicator"},
	"push button ":          {"AXButton", "", "button"},
	"unknown":               {"AXUnknown", "", ""},
	"invalid":               {"AXUnknown", "", ""},
}

// translateRole picks the AX role for an AT-SPI node from its role name and states.
func translateRole(atspiRole string, states stateSet) axRoleInfo {
	info, ok := atspiToAX[atspiRole]
	if !ok {
		info = axRoleInfo{"AXGroup", "", atspiRole}
	}
	switch atspiRole {
	case "text":
		switch {
		case states.has(stateMultiLine):
			info = axRoleInfo{"AXTextArea", "", "text entry area"}
		case states.has(stateEditable) || states.has(stateSingleLine):
			info = axRoleInfo{"AXTextField", "", "text field"}
		default:
			info = axRoleInfo{"AXStaticText", "", "text"}
		}
	case "entry":
		if states.has(stateMultiLine) {
			info = axRoleInfo{"AXTextArea", "", "text entry area"}
		}
	case "combo box":
		if states.has(stateEditable) {
			info = axRoleInfo{"AXComboBox", "", "combo box"}
		}
	case "spin button":
		// A spin button one types into is a text field with arrows (macOS
		// shows the two as an AXTextField beside an AXIncrementor).
		if states.has(stateEditable) {
			info = axRoleInfo{"AXTextField", "", "text field"}
		}
	case "toggle button", "push button", "button":
		if states.has(42) { // has-popup
			info = axRoleInfo{"AXMenuButton", "", "menu button"}
		}
	case "list item":
		if states.has(stateSelectable) {
			info = axRoleInfo{"AXRow", "", "row"}
		}
	}
	return info
}

// developerID is an AccessibleId that identifies the control: Qt fills it with the widget's object path, which ends
// in its class name ("…QPushButton") when the developer named nothing, and a class names a type, not a control.
func developerID(accessibleID string) string {
	id := strings.TrimSpace(accessibleID)
	last := id[strings.LastIndexByte(id, '.')+1:]
	if len(last) > 1 && last[0] == 'Q' && last[1] >= 'A' && last[1] <= 'Z' {
		return ""
	}
	return id
}

// axActionFor maps an AT-SPI action name to the AX action a macOS caller names.
func axActionFor(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	// Chromium lists doDefault on every node, verb or not: it is not a press.
	case "click", "press", "activate", "default.activate", "invoke", "jump", "open", "toggle", "select",
		"expand or contract", "switch", "default":
		return "AXPress"
	case "showcontextmenu", "menu.popup", "popup", "show menu", "showmenu", "context menu":
		return "AXShowMenu"
	case "increment":
		return "AXIncrement"
	case "decrement":
		return "AXDecrement"
	case "scrolltomakevisible", "scroll to make visible":
		return "AXScrollToVisible"
	case "window.close", "close":
		return "AXCancel"
	case "edit":
		return "AXConfirm"
	case "expand":
		return "AXExpand"
	case "collapse":
		return "AXCollapse"
	}
	return name
}

// --- window identities --------------------------------------------------------

// Windows are numbered the way macOS numbers them for callers: X11 sessions use
// the X window id; elsewhere a stable number derived from the AT-SPI object.
type windowRegistry struct {
	mu   sync.Mutex
	byID map[int]atspiRef
	ids  map[atspiRef]int
}

var windows = &windowRegistry{byID: map[int]atspiRef{}, ids: map[atspiRef]int{}}

func (r *windowRegistry) idFor(window *accessible, pid int) int {
	ref := window.ref()
	r.mu.Lock()
	if id, ok := r.ids[ref]; ok {
		r.mu.Unlock()
		return id
	}
	r.mu.Unlock()
	// The X window that shows it (x11WindowFor tells same-title twins apart or
	// refuses); a window with no such X window (an untitled popup, twins nothing
	// separates) gets a number of its own, never another window's.
	id := 0
	if title := window.Name(); title != "" && !isWaylandSession() {
		if x, err := sharedX11(); err == nil {
			if match, err := x11WindowFor(x, window, pid); err == nil && match.Title == title {
				id = int(match.ID)
			}
		}
	}
	if id == 0 {
		h := fnv.New32a()
		_, _ = h.Write([]byte(ref.Dest + string(ref.Path)))
		id = int(h.Sum32()&0x7fffffff) | 1
	}
	r.mu.Lock()
	r.byID[id] = ref
	r.ids[ref] = id
	r.mu.Unlock()
	return id
}

func (r *windowRegistry) lookup(id int) (atspiRef, bool) {
	r.mu.Lock()
	ref, ok := r.byID[id]
	r.mu.Unlock()
	return ref, ok
}

// --- reading a window as AX nodes --------------------------------------------

type axReadOptions struct {
	maxDepth   int
	maxNodes   int // on-screen nodes
	maxReads   int
	textLimit  int
	keepHidden bool
}

type axReader struct {
	windowShowing bool
	opts          axReadOptions
	window        *frame // window origin in screen points
	reads         atomic.Int64
	onCount       atomic.Int64
	focused       *axNode
}

// shown is how the reader tells a hidden node (fetchDetails reads only its frame), nil when it keeps hidden ones.
func (r *axReader) shown() func(stateSet) bool {
	if r.opts.keepHidden {
		return nil
	}
	return func(states stateSet) bool { return asIfShown(states, r.windowShowing).has(stateShowing) }
}

// axNodeFromDetails translates one AT-SPI node.
func (r *axReader) build(node *accessible, d nodeDetails) *axNode {
	info := translateRole(d.role, d.states)
	n := &axNode{
		elem:            node,
		role:            info.role,
		subrole:         info.subrole,
		roleDescription: info.description,
		atspiRole:       d.role,
		states:          d.states,
		interfaces:      d.interfaces,
		enabled:         d.states.has(stateEnabled) || d.states.has(stateSensitive) || d.states[0] == 0,
		focused:         d.states.has(stateFocused),
		atspiActions:    map[string]int{},
	}
	name := strings.TrimSpace(cleanText(d.name))
	if n.role == "AXStaticText" || n.role == "AXHeading" && name == "" {
		// A text's text is its value; the title is what it says (AXStaticText takes its value as title).
		if name == "" {
			name = strings.TrimSpace(d.value)
		}
	}
	n.title = limitText(name, r.opts.textLimit)
	n.identifier = developerID(d.id)
	n.cut = d.truncated
	n.offscreen = d.offscreen
	if d.extents != nil {
		f := *d.extents
		n.frame = &f
	}
	for index, action := range d.actions {
		raw := action.Name
		if raw == "" {
			raw = action.Description
		}
		if raw != "" && !slices.Contains(n.atspiNames, raw) {
			n.atspiNames = append(n.atspiNames, raw)
		}
		ax := axActionFor(raw)
		// Chromium names every node's action doDefault; on a control it is the press.
		if strings.EqualFold(raw, "doDefault") && pressableAtspiRoles[d.role] {
			ax = "AXPress"
		}
		if _, seen := n.atspiActions[ax]; !seen {
			n.atspiActions[ax] = index
			n.actions = append(n.actions, ax)
		}
		if _, seen := n.atspiActions[raw]; !seen {
			n.atspiActions[raw] = index
		}
	}
	editable := hasInterface(d.interfaces, "EditableText") && d.states.has(stateEditable) && !d.states.has(stateReadOnly)
	switch {
	case n.role == "AXCheckBox" || n.role == "AXRadioButton" && n.subrole != "AXTabButton":
		checked := d.states.has(stateChecked) || d.states.has(statePressed)
		if checked {
			n.value = "1"
		} else {
			n.value = "0"
		}
		n.hasValue = true
		n.settable = true
		n.valueType = "boolean"
	case editable || n.role == "AXTextField" || n.role == "AXTextArea" || n.role == "AXComboBox":
		n.value = d.value
		n.hasValue = true
		n.settable = editable || d.states.has(stateEditable)
	case hasInterface(d.interfaces, "Value") && d.value != "" && valuedRoles[d.role]:
		n.value = d.value
		n.hasValue = true
		// GTK4 never sets ENABLED; SENSITIVE is its word for it.
		n.settable = (d.states.has(stateEnabled) || d.states.has(stateSensitive)) && !d.states.has(stateReadOnly) && n.role != "AXProgressIndicator" && n.role != "AXScrollBar" && n.role != "AXSplitGroup"
		if n.settable {
			n.valueType = "float"
		}
	case n.role == "AXStaticText" || n.role == "AXHeading":
		if d.value != "" && d.value != name {
			n.value = d.value
			n.hasValue = true
		}
	case d.value != "" && n.role != "AXWebArea" && n.role != "AXGroup" && n.role != "AXWindow":
		n.value = d.value
		n.hasValue = true
	}
	if n.role == "AXRow" || n.role == "AXCell" || n.subrole == "AXTabButton" || n.atspiRole == "list item" && d.states.has(stateSelectable) {
		selected := d.states.has(stateSelected)
		n.selected = &selected
	} else if d.states.has(stateSelected) {
		selected := true
		n.selected = &selected
	}
	if d.states.has(stateExpandable) {
		expanded := d.states.has(stateExpanded)
		n.expanded = &expanded
	}
	// A paragraph holding its own text (LibreOffice, GTK text) is a text: its
	// words are what a reader needs. One with children is a group of them.
	if d.role == "paragraph" && len(d.children) == 0 && strings.TrimSpace(d.value) != "" {
		n.role, n.roleDescription = "AXStaticText", "text"
		if n.title == "" {
			n.title = limitText(strings.TrimSpace(d.value), r.opts.textLimit)
		}
		n.value, n.hasValue = "", false
	}
	n.identity = axIdentity{role: n.role, title: n.title, identifier: n.identifier, description: n.description}
	return n
}

// extras fetches the attributes a few roles carry: placeholders, ids, URLs, help.
func (r *axReader) extras(n *axNode) {
	if n.elem == nil {
		return
	}
	attributes := n.elem.Attributes()
	for _, key := range []string{"placeholder-text", "placeholder"} {
		if value := strings.TrimSpace(attributes[key]); value != "" {
			n.placeholder = value
			break
		}
	}
	if n.identifier == "" && n.inWeb {
		if value := strings.TrimSpace(attributes["id"]); value != "" {
			n.identifier = value
		}
	}
	if desc := strings.TrimSpace(n.elem.Description()); desc != "" && desc != n.title {
		n.description = limitText(desc, r.opts.textLimit)
	}
	if help := strings.TrimSpace(n.elem.stringProp("Accessible", "HelpText")); help != "" && help != n.title {
		n.help = help
	}
	switch n.role {
	case "AXLink":
		if hasInterface(n.interfaces, "Hyperlink") {
			var uri string
			if n.elem.call(atspiPrefix+"Hyperlink.GetURI", int32(0)).Store(&uri) == nil {
				n.url = uri
			}
		} else if value := attributes["href"]; value != "" {
			n.url = value
		}
	case "AXWebArea":
		if hasInterface(n.interfaces, "Document") {
			var docAttributes map[string]string
			if n.elem.call(atspiPrefix+"Document.GetAttributes").Store(&docAttributes) == nil {
				for _, key := range []string{"DocURL", "URI", "url"} {
					if value := docAttributes[key]; value != "" {
						n.url = value
						break
					}
				}
			}
		}
	}
	n.identity.identifier = n.identifier
	n.identity.description = n.description
}

// readWindow reads a window into AX nodes with frames in window points. Hidden
// subtrees are skipped; on-screen nodes, reads and depth are capped.
func readWindow(window *accessible, origin *frame, opts axReadOptions) (*axNode, *axNode) {
	if opts.maxDepth <= 0 {
		opts.maxDepth = 64
	}
	if opts.maxNodes <= 0 {
		opts.maxNodes = 1200
	}
	if opts.maxReads <= 0 {
		opts.maxReads = 6000
	}
	if opts.textLimit == 0 {
		opts.textLimit = 500
	}
	r := &axReader{opts: opts, window: origin}
	window.origin = origin
	rootDetails := fetchDetails(window, opts.textLimit, nil)
	r.windowShowing = rootDetails.states.has(stateShowing)
	r.reads.Add(1)
	root := r.build(window, rootDetails)
	root.inWeb = root.role == "AXWebArea"
	r.extras(root)
	if root.frame == nil {
		root.frame = &frame{Width: rectWidth(origin), Height: rectHeight(origin)}
	}
	r.visit(root, rootDetails.children, 1, rootDetails.cellsOnly)
	root.cut = root.cut || exposedNothing(root, len(rootDetails.children))
	return root, r.focused
}

// exposedNothing is a window with a size that listed no children: an app that has not built its tree yet, or one
// that left the listing unanswered.
func exposedNothing(window *axNode, children int) bool {
	return children == 0 && !window.cut && window.frame != nil && window.frame.Width > 0 && window.frame.Height > 0
}

func rectWidth(f *frame) float64 {
	if f == nil {
		return 0
	}
	return f.Width
}

func rectHeight(f *frame) float64 {
	if f == nil {
		return 0
	}
	return f.Height
}

var extrasRoles = map[string]bool{"AXLink": true, "AXWebArea": true, "AXTextField": true, "AXTextArea": true,
	"AXComboBox": true, "AXButton": true, "AXImage": true, "AXCheckBox": true, "AXRadioButton": true, "AXMenuButton": true,
	"AXPopUpButton": true, "AXSlider": true, "AXCell": true, "AXRow": true, "AXHeading": true, "AXWindow": true}

func (r *axReader) visit(parent *axNode, children []*accessible, depth int, parentCellsOnly bool) {
	if depth > r.opts.maxDepth || len(children) == 0 || !r.opts.keepHidden && closedMenu(parent.atspiRole, parent.states) {
		return
	}
	details := make([]nodeDetails, len(children))
	var wg sync.WaitGroup
	limit := make(chan struct{}, readsInFlight)
	for i, child := range children {
		if r.reads.Load()+int64(i) >= int64(r.opts.maxReads) {
			details = details[:i]
			break
		}
		wg.Add(1)
		limit <- struct{}{}
		go func(i int, child *accessible) {
			defer wg.Done()
			defer func() { <-limit }()
			details[i] = fetchDetails(child, r.opts.textLimit, r.shown())
		}(i, child)
	}
	wg.Wait()
	r.reads.Add(int64(len(details)))
	var built []*axNode
	for i, d := range details {
		d.states = asIfShown(d.states, r.windowShowing)
		details[i] = d
		if !r.opts.keepHidden && !d.states.has(stateShowing) && d.extents == nil && !d.keptUnshown() {
			continue
		}
		if parentCellsOnly && emptyCell(d) {
			continue
		}
		if r.onCount.Load() >= int64(r.opts.maxNodes) {
			break
		}
		n := r.build(children[i], d)
		n.inWeb = parent.inWeb || n.role == "AXWebArea"
		if extrasRoles[n.role] {
			r.extras(n)
		}
		if n.focused && r.focused == nil {
			r.focused = n
		}
		r.onCount.Add(1)
		built = append(built, n)
		parent.children = append(parent.children, n)
		r.visit(n, d.children, depth+1, d.cellsOnly)
	}
	_ = built
}

// walkAX visits nodes depth-first, pre-order.
func walkAX(n *axNode, visit func(*axNode, int) bool) {
	var rec func(*axNode, int) bool
	rec = func(n *axNode, depth int) bool {
		if !visit(n, depth) {
			return false
		}
		for _, child := range n.children {
			if !rec(child, depth+1) {
				return false
			}
		}
		return true
	}
	rec(n, 0)
}

func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// pressableAtspiRoles are the roles whose default action is a press.
var pressableAtspiRoles = map[string]bool{"push button": true, "button": true, "toggle button": true, "link": true,
	"page tab": true, "menu item": true, "check menu item": true, "radio menu item": true, "check box": true,
	"radio button": true, "list item": true, "table row": true, "tree item": true, "table cell": true, "combo box": true,
	"push button menu": true, "switch": true, "image": false}

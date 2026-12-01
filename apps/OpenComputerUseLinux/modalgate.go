package main

// The modal gate: AT-SPI actions go past a toolkit's modal grab, so an action on an element a showing modal dialog
// blocks would land where a person could not reach. A modal blocks from any of the app's top-level windows (a role-39
// panel, a file chooser) or, on GTK4, from inside the element's own window (an in-window dialog), unless the element
// is in it. The windows of several save prompts answer in any order, so an element inside a modal window is blocked
// only from within that window.

import (
	"strings"
	"sync"
)

// inWindowModalCap bounds the walk for a modal inside the element's window; a deeper tree is not walked further.
const inWindowModalCap = 3000

func modalBlocker(app appInfo, element *accessible) error {
	if element == nil || app.node == nil {
		return nil
	}
	top := element.windowAncestor()
	if top == nil {
		return nil
	}
	if !modalShowing(top.States()) {
		for _, window := range appWindows(app.node) {
			if window.ref() != top.ref() && (modalShowing(window.States()) || window.RoleName() == "alert" && window.States().has(stateShowing)) {
				return blockedBy(window)
			}
		}
	}
	// Only GTK4 draws a modal dialog inside its window (libadwaita's AdwDialog); GTK3 and Qt dialogs are windows of
	// their own, seen above. The walk cost a GTK3 set_value 1,047 requests where it had sent 53, so it is not done there.
	if !isGTK4(top) {
		return nil
	}
	// A window walked with no modal in it, and no change event from the app since, has none now: the walk is not
	// repeated for every action (the event stream counts children and showing changes; changeHub).
	token, watching := changes.token(app.pid), changes.start()
	if watching && top.c.modalFree(top.ref(), token) {
		return nil
	}
	if dialog := modalInside(top, element); dialog != nil {
		return blockedBy(dialog)
	}
	if watching {
		top.c.markModalFree(top.ref(), token)
	}
	return nil
}

func modalShowing(states stateSet) bool { return states.has(stateModal) && states.has(stateShowing) }

func blockedBy(dialog *accessible) error {
	name := strings.TrimSpace(dialog.Name())
	if name == "" {
		name = firstLabel(dialog)
	}
	return refusalf(codeStateUnavailable, "the dialog %q is open in front of the window: answer or close it first (nothing was sent)", name)
}

// modalInside is a showing modal node in window that does not hold element, found a level at a time with each
// level's reads in flight together; web documents are not walked (a page's dialogs are not the toolkit's).
func modalInside(window, element *accessible) *accessible {
	holders := map[atspiRef]bool{}
	for node, depth := element, 0; node != nil && depth < 64; node, depth = node.Parent(), depth+1 {
		holders[node.ref()] = true
	}
	level, visited := window.Children(), 0
	for len(level) > 0 && visited < inWindowModalCap {
		visited += len(level)
		type read struct {
			states   stateSet
			role     string
			children []*accessible
		}
		reads := make([]read, len(level))
		var wg sync.WaitGroup
		gate := make(chan struct{}, readsInFlight)
		for i, node := range level {
			wg.Add(1)
			gate <- struct{}{}
			go func(i int, node *accessible) {
				defer wg.Done()
				defer func() { <-gate }()
				reads[i].states, reads[i].role = node.States(), node.RoleName()
				if reads[i].states.has(stateShowing) && !strings.HasPrefix(reads[i].role, "document") {
					reads[i].children = node.Children()
				}
			}(i, node)
		}
		wg.Wait()
		var next []*accessible
		for i, r := range reads {
			if modalShowing(r.states) && !holders[level[i].ref()] {
				return level[i]
			}
			next = append(next, r.children...)
		}
		level = next
	}
	return nil
}

func isGTK4(node *accessible) bool {
	app := node.c.node(node.Dest, atspiRootPath)
	return strings.EqualFold(app.ToolkitName(), "gtk") && strings.HasPrefix(app.stringProp("Application", "Version"), "4")
}

// firstLabel is the text of the first label under node, breadth first.
func firstLabel(node *accessible) string {
	queue := node.Children()
	for visited := 0; len(queue) > 0 && visited < 24; visited++ {
		next := queue[0]
		queue = queue[1:]
		if role := next.RoleName(); role == "label" || role == "static" || role == "text" {
			text := strings.TrimSpace(next.Name())
			if text == "" {
				text = strings.TrimSpace(cleanText(next.FullText()))
			}
			return text
		}
		queue = append(queue, next.Children()...)
	}
	return ""
}

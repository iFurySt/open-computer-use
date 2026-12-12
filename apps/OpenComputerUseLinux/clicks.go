package main

// Clicks and secondary actions: the AT-SPI verb a click runs, the semantic press first, the pointer only where none
// applies (and never after a press the app left unanswered), each press's receiver proven before it.

import (
	"fmt"
	"math"
	"strings"
)

// --- click verbs ------------------------------------------------------------

// clickVerbs are the AT-SPI action names a click runs, in order: (action_names.rs click_verbs),
// with "check" (Chromium's checkbox runs its page handler through it) and "clickAncestor" (the ancestor holding the
// handler), and the GTK and Qt words for a press.
var clickVerbs = []string{"click", "press", "activate", "default.activate", "invoke", "select", "toggle", "open", "jump",
	"check", "clickancestor"}

// textRoles are the fields whose "activate" is no click: it submits the field (GTK3) or does nothing and still
// answers true (GTK4), where a person's click puts the caret in it L41-22.
var textRoles = map[string]bool{"entry": true, "text": true, "password text": true, "spin button": true, "editbar": true}

func preferredActionIndex(actions []atspiAction, role string) int {
	fallback := -1
	for index, action := range actions {
		label := strings.ToLower(action.Name)
		if label == "" {
			label = strings.ToLower(action.Description)
		}
		if textRoles[role] && strings.Contains(label, "activate") {
			continue
		}
		for _, preferred := range clickVerbs {
			if label == preferred {
				return index
			}
		}
		if fallback < 0 && (strings.Contains(label, "activate") || strings.Contains(label, "click") || strings.Contains(label, "press")) {
			fallback = index
		}
	}
	return fallback
}

// clickTarget is the element and action a semantic click runs: the element's own click verb, else its one child's
// (GTK4 wraps a menu button's pressable toggle button in a node with no action). A one-child wrapper that the child
// fills presses the child even when the wrapper has a verb of its own: a press dispatched on a web element runs its
// own and its ancestors' handlers, never its children's, while a person's click on the wrapper lands on the child
// and bubbles up. Roundcube's "As flagged" menu item, an `li` with a click verb from its role, closed the menu and
// flagged nothing; its `a`, which holds the command, flagged the message.
func clickTarget(element *accessible) (*accessible, int, string) {
	actions := element.Actions()
	index := preferredActionIndex(actions, element.RoleName())
	if element.ChildCount() == 1 {
		if child := element.ChildAt(0); child != nil {
			own := child.Actions()
			if i := preferredActionIndex(own, child.RoleName()); i >= 0 && (index < 0 || !strings.EqualFold(own[i].Name, "clickAncestor") && fills(child.Extents(), element.Extents())) {
				return child, i, own[i].Name
			}
		}
	}
	if index < 0 {
		return nil, -1, ""
	}
	return element, index, actions[index].Name
}

// fills: the inner frame holds the outer one's centre and at least half its area, so a click anywhere near the
// middle of the outer lands on the inner (a row's subject link, a tenth of the row, does not fill it).
func fills(inner, outer *frame) bool {
	if inner == nil || outer == nil || outer.Width <= 0 || outer.Height <= 0 {
		return false
	}
	cx, cy := outer.X+outer.Width/2, outer.Y+outer.Height/2
	holds := cx >= inner.X && cx <= inner.X+inner.Width && cy >= inner.Y && cy <= inner.Y+inner.Height
	return holds && inner.Width*inner.Height >= outer.Width*outer.Height/2
}

// --- performing an action -----------------------------------------------------

func performClick(app appInfo, window *accessible, bounds *frame, request linuxRequest, element *accessible) (delivered, error) {
	// GrabFocus can move the caret to a hidden notebook page even when the click ultimately fails.
	if offscreenField(element) {
		return delivered{}, refusal(codeStateUnavailable, "the text field is offscreen; show it before clicking (nothing was clicked)")
	}
	button := defaultString(request.MouseButton, "left")
	count := request.ClickCount
	if count < 1 {
		count = 1
	}
	// semantic presses the element through AT-SPI. ok false: the app declined and nothing ran. An error from it is
	// final: an unanswered press may still land, so nothing else is tried after it.
	var pressed delivered
	var verb string
	semantic := func() (bool, error) {
		if element == nil {
			return false, nil
		}
		target, index, name := clickTarget(element)
		if target == nil {
			return false, nil
		}
		pressed, verb = unverifiedVia("atspi_action:"+name), name
		return target.doAction(index, "clicking the element")
	}
	// click_method: "global" goes by the pointer, "accessibility" by an AT-SPI press or not at all, "auto" (the
	// default) tries the press and goes by the pointer only where the app declined it.
	if request.ClickMethod == "global" {
		return pointerClick(app, window, bounds, request, element, button, count)
	}
	if request.ClickMethod == "accessibility" && button != "left" {
		return delivered{}, refusal(codeInvalidArgs, "click_method 'accessibility' only supports mouse_button 'left'")
	}
	if button == "left" && (count == 1 || request.ClickMethod == "accessibility") {
		if ok, err := semantic(); err != nil {
			return delivered{}, err
		} else if ok {
			if cx, cy, hasCenter := elementScreenCenter(bounds, request.Element, element); hasCenter {
				defaultVisualCursor.MoveAndClick(cx, cy, count, button, bounds)
			}
			if strings.EqualFold(verb, "clickAncestor") {
				leaveOver(bounds, element)
			}
			return pressed, nil
		}
	}
	if request.ClickMethod == "accessibility" {
		return delivered{}, refusal(codeNotSupported, "click_method 'accessibility' could not click the requested element: it offers no AT-SPI press (nothing was sent)")
	}
	return pointerClick(app, window, bounds, request, element, button, count)
}

// leaveOver puts the pointer over an element whose press ran an ancestor's handler, where a person's click leaves it:
// Roundcube shows a row's flag button only under the pointer, and a model pressed the row's "Not Flagged" cell six
// times, each press selecting the row and none bringing the button up. Nothing is pressed or scrolled,
// and a pointer that can't get there leaves the press as it was.
func leaveOver(bounds *frame, element *accessible) {
	if bounds == nil {
		return
	}
	element.origin = bounds
	if live := element.localFrame(); live != nil && insideWindow(live, bounds) {
		_, _ = desktopMove(int(math.Round(bounds.X+live.X+live.Width/2)), int(math.Round(bounds.Y+live.Y+live.Height/2)))
	}
}

// Validate both the requested window point and the pixel it rounds to before raising any window.
// An element may live in a separate popup, so its receiver is checked at the point of delivery.
func clickPoint(bounds *frame, record *elementRecord, x, y *float64) (int, int, error) {
	px, py, err := screenPoint(bounds, record, x, y)
	if err != nil || record != nil && record.Frame != nil {
		return px, py, err
	}
	inside := func(x, y float64) bool {
		return x >= 0 && x < bounds.Width && y >= 0 && y < bounds.Height
	}
	if !inside(*x, *y) || !inside(float64(px)-bounds.X, float64(py)-bounds.Y) {
		return 0, 0, refusalf(codeInvalidArgs, "the point (%g, %g) is outside the window, so nothing was clicked", *x, *y)
	}
	return px, py, nil
}

// pointerClick clicks where the element (or the given point) is now, once the window is in front and nothing else
// is at that point.
func pointerClick(app appInfo, window *accessible, bounds *frame, request linuxRequest, element *accessible, button string, count int) (delivered, error) {
	record := request.Element
	if element != nil && record.ControlType == "spin button" {
		return clickSpinButton(app, window, element, button, count)
	}
	if element != nil {
		live, err := elementOnScreen(element, bounds)
		if err != nil {
			return delivered{}, err
		}
		if live != nil {
			copy := *record
			copy.Frame = live
			record = &copy
		}
	}
	x, y, err := clickPoint(bounds, record, request.X, request.Y)
	if err != nil {
		return delivered{}, err
	}
	target, err := raiseWindow(app, window)
	if err != nil {
		return delivered{}, err
	}
	// A combo's open list is drawn in a popup window of its own while its items sit in the combo's tree, so asking the
	// window what is at the point answers with what the popup covers (Qt answered a list row under its combo popup).
	hitTest := element != nil && comboAbove(element) == nil
	receiver := func() error {
		if err := target.pointerReaches(x, y); err != nil || !hitTest {
			return err
		}
		// The descent starts in the element's own top-level: a popup's items are not under the window it opened from.
		root := window
		if top := element.windowAncestor(); top != nil {
			root = top
		}
		return hitsElement(root, element, x, y)
	}
	var via string
	defaultVisualCursor.MoveAndClick(float64(x), float64(y), count, button, bounds)
	err = pressEach(count, receiver, func() (err error) { via, err = desktopClick(x, y, button, 1); return err })
	return unverifiedVia(via), err
}

// clickSpinButton is a click aimed at a spin button by its element. Its frame holds its arrows and it shows no entry
// of its own (GTK3 and GTK4 each expose one node with no children), so a pointer at its centre pressed
// "−". A left click lands in its text as the keyboard does: a focus grab, then its window raised, proven by its
// FOCUSED state. GTK4 has no grab (GrabFocus answers an error) and no text geometry to aim at, so there, as for any
// other click, no click is sent.
func clickSpinButton(app appInfo, window, element *accessible, button string, count int) (delivered, error) {
	if button == "left" && count == 1 && element.GrabFocus() {
		if _, err := raiseWindow(app, window); err != nil {
			return delivered{}, err
		}
		if hasFocus(window, element) {
			return verifiedVia("atspi_focus"), nil
		}
	}
	return delivered{}, refusal(codeActionFailed, "a spin button's arrows lie inside its frame and it shows no entry of its own, so a click by its element could press one (no click was sent); set its number with set_value, or click a point in its text by x and y")
}

// pressEach sends count presses, proving the receiver before each: the first press can open something over the
// point (a popup, a dialog), and the next would land on that. A
// refusal before the first press sends nothing; one after it says how many landed.
func pressEach(count int, receiver, press func() error) error {
	for done := 0; done < count; done++ {
		if err := receiver(); err != nil {
			if done == 0 {
				return err
			}
			return uncertain(fmt.Sprintf("%d of %d presses landed, then something else came under the pointer (%v); read the window before going on", done, count, err))
		}
		if err := press(); err != nil {
			return err
		}
	}
	return nil
}

func invokeSecondaryAction(element *accessible, action string) (delivered, error) {
	if element == nil {
		return delivered{}, refusal(codeInvalidArgs, "unknown element_index")
	}
	wanted := strings.ToLower(strings.TrimSpace(action))
	actions := element.Actions()
	// The toolkit's own name first, then its AX name (AXPress for GTK's "click"),
	// then Press/ShowMenu without the AX prefix.
	matchers := []func(atspiAction) bool{
		func(a atspiAction) bool {
			return wanted == strings.ToLower(a.Name) || wanted == strings.ToLower(a.Description)
		},
		func(a atspiAction) bool {
			ax := strings.ToLower(axActionFor(a.Name))
			return wanted == ax || "ax"+wanted == ax
		},
	}
	if wanted == "axpress" || wanted == "press" {
		// Chromium's only verb on most controls.
		matchers = append(matchers, func(a atspiAction) bool { return strings.EqualFold(a.Name, "doDefault") })
	}
	for _, match := range matchers {
		for index, candidate := range actions {
			if match(candidate) {
				ok, err := element.doAction(index, action)
				if err != nil {
					return delivered{}, err
				}
				if !ok {
					return delivered{}, refusalf(codeActionFailed, "%s was declined by the app (nothing ran)", action)
				}
				if cx, cy, hasCenter := elementScreenCenter(nil, nil, element); hasCenter {
					defaultVisualCursor.MoveAndClick(cx, cy, 1, "right", nil)
				}
				return unverifiedVia("atspi_action:" + candidate.Name), nil
			}
		}
	}
	var names []string
	for _, candidate := range actions {
		names = append(names, axActionFor(candidate.Name))
	}
	if len(names) == 0 {
		return delivered{}, refusalf(codeNotSupported, "%s is not a valid secondary action for element (it has none)", action)
	}
	return delivered{}, refusalf(codeNotSupported, "%s is not a valid secondary action for element (it has: %s)", action, strings.Join(names, ", "))
}

// comboAbove is the combo box an option's list belongs to, if any (a Qt combo's list, a GTK4 drop-down's popover).
func comboAbove(node *accessible) *accessible {
	for up, depth := node.Parent(), 0; up != nil && depth < 8; up, depth = up.Parent(), depth+1 {
		if up.RoleName() == "combo box" {
			return up
		}
	}
	return nil
}

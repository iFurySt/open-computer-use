package main

// The actions on an app's window: finding the element a record names, what is refused before anything is sent, and
// scroll, drag and keys; clicks and secondary actions are in clicks.go. A semantic AT-SPI action comes first; input
// through the pointer or the keyboard only where none applies, and never after one the app left unanswered (it may
// still land).

import (
	"fmt"
	"math"
)

// --- element lookup -------------------------------------------------------

// refindNodes bounds the read that looks for an element whose own object has gone.
const refindNodes = 3000

// resolveElement is the live element a record names: its own object while that is still present, else the one node
// of the record's window with its id, or with its name and role. Two or more such nodes are refused rather than
// guessed between (the node now at the record's position is no proof: a list that shifted puts a same-named twin
// there), and a record read inside a dialog is never found again outside it.
func resolveElement(client *atspiClient, app appInfo, record *elementRecord) (*accessible, error) {
	if record == nil {
		return nil, nil
	}
	if record.ref.Path != "" {
		present, err := client.node(record.ref.Dest, record.ref.Path).present()
		if err != nil {
			return nil, err
		}
		if present {
			return client.node(record.ref.Dest, record.ref.Path), nil
		}
	}
	window := client.node(record.window.Dest, record.window.Path)
	if window == nil {
		front, err := mainWindowOf(app)
		if err != nil {
			return nil, err
		}
		window = front
	} else if !window.isPresent() {
		return nil, refusal(codeStale, "the window the element was read in has closed; read the app's state again (nothing was sent)")
	}
	var found *accessible
	matches := 0
	if record.Name != "" {
		root, _ := readWindow(window, nil, axReadOptions{maxNodes: refindNodes, maxReads: 2 * refindNodes, textLimit: -1, keepHidden: true})
		walkAX(root, func(n *axNode, _ int) bool {
			if n.elem != nil && n.title == record.Name && n.atspiRole == record.ControlType {
				found = n.elem
				matches++
			}
			return matches < 2
		})
	}
	switch matches {
	case 0:
		return nil, refusal(codeStale, "the element is no longer in the app's tree; read the app's state again (nothing was sent)")
	case 1:
		return found, nil
	}
	return nil, refusal(codeStale, "the element was re-rendered and two or more controls now match it; read the app's state again and pick one (nothing was sent)")
}

func screenPoint(window *frame, record *elementRecord, x, y *float64) (int, int, error) {
	if record != nil && record.Frame != nil && window != nil {
		return int(math.Round(window.X + record.Frame.X + record.Frame.Width/2)),
			int(math.Round(window.Y + record.Frame.Y + record.Frame.Height/2)), nil
	}
	if x == nil || y == nil {
		if record != nil {
			return 0, 0, refusal(codeStateUnavailable, "the element has no on-screen frame, so it cannot be clicked by position")
		}
		return 0, 0, refusal(codeInvalidArgs, "coordinate action requires x/y")
	}
	if window == nil {
		return 0, 0, refusal(codeStateUnavailable, "coordinate action requires window bounds")
	}
	return int(math.Round(window.X + *x)), int(math.Round(window.Y + *y)), nil
}

// inputWindow is the window input for element goes to: the element's own, which need not be the app's active one
// (another of its windows, kept above, can be), so that is the one raised and checked for what covers the point. A
// popup has no window of its own to raise, so its opener's (front) stands.
func inputWindow(front, element *accessible) *accessible {
	if element != nil {
		if top := element.windowAncestor(); top != nil && !isPopupWindow(top) {
			return top
		}
	}
	return front
}

// actionTarget is what an action resolved before anything is sent: the app, the window its input goes to and that
// window's screen frame, and the element (nil for a coordinate action).
type actionTarget struct {
	app     appInfo
	window  *accessible
	bounds  *frame
	element *accessible
}

// performResolved sends the action to the target resolveAction found.
func performResolved(at actionTarget, request linuxRequest) (delivered, error) {
	app, window, bounds, element := at.app, at.window, at.bounds, at.element
	switch request.Tool {
	case "click":
		return performClick(app, window, bounds, request, element)
	case "perform_secondary_action":
		return invokeSecondaryAction(element, request.Action)
	case "scroll":
		return performScroll(app, window, bounds, request, element)
	case "drag":
		return performDrag(app, window, bounds, request)
	case "type_text":
		return typeIntoApp(app, window, request.Text)
	case "press_key":
		return performKey(app, window, request.Key)
	case "set_value":
		if element == nil {
			return delivered{}, refusal(codeInvalidArgs, "unknown element_index")
		}
		return setElementValue(app, window, bounds, element, request.Value)
	}
	return delivered{}, refusalf(codeNotSupported, "unsupportedTool(%q)", request.Tool)
}

// resolveAction finds the action's app, window and element, and refuses (nothing sent) behind a modal, into a closed
// menu, or on a disabled control.
func resolveAction(client *atspiClient, request linuxRequest) (actionTarget, error) {
	app, err := resolveApp(client, request.App)
	if err != nil {
		return actionTarget{}, err
	}
	window, err := mainWindowOf(app)
	if err != nil {
		return actionTarget{}, err
	}
	inputTargetPID = app.pid
	element, err := resolveElement(client, app, request.Element)
	if err != nil {
		return actionTarget{}, err
	}
	if err := modalBlocker(app, element); err != nil {
		return actionTarget{}, err
	}
	window = inputWindow(window, element)
	bounds := request.WindowBounds
	if bounds == nil {
		bounds = windowScreenFrame(window, app.pid)
	}
	if err := menuStillOpen(element); err != nil {
		return actionTarget{}, err
	}
	if err := refuseDisabled(element); err != nil {
		return actionTarget{}, err
	}
	return actionTarget{app, window, bounds, element}, nil
}

func performDrag(app appInfo, window *accessible, bounds *frame, request linuxRequest) (delivered, error) {
	fromX, fromY, err := screenPoint(bounds, nil, request.FromX, request.FromY)
	if err != nil {
		return delivered{}, err
	}
	toX, toY, err := screenPoint(bounds, nil, request.ToX, request.ToY)
	if err != nil {
		return delivered{}, err
	}
	target, err := raiseWindow(app, window)
	if err != nil {
		return delivered{}, err
	}
	if err := target.pointerReaches(fromX, fromY); err != nil {
		return delivered{}, err
	}
	via, err := desktopDrag(fromX, fromY, toX, toY)
	return unverifiedVia(via), err
}

func performKey(app appInfo, window *accessible, spec string) (delivered, error) {
	key, err := parseKeySpec(spec)
	if err != nil {
		return delivered{}, refusal(codeInvalidArgs, err.Error())
	}
	if key.Command {
		if focused := findFocused(window, 3000); focused != nil && focused.RoleName() == "terminal" {
			key = key.inTerminal()
		}
	}
	if _, err := focusWindow(app, window); err != nil {
		return delivered{}, err
	}
	via, err := desktopPressKey(key)
	return unverifiedVia(via), err
}

// refuseDisabled refuses any action on a control the app reports disabled, before anything is sent: macOS answers
// DISABLED / not_delivered before dispatch, and a press GTK ignores on an insensitive button would read as done.
// The state is read now: a control enabled since the read is not refused.
func refuseDisabled(element *accessible) error {
	if element == nil {
		return nil
	}
	if states := element.States(); isDisabled(states, states.has(stateFocusable)) {
		return refusal(codeDisabled, "the element is disabled: the app does not take input there now (nothing was sent)")
	}
	return nil
}

// isDisabled is a control that reports neither ENABLED nor SENSITIVE (GTK4 never sets ENABLED; the other toolkits set
// the two together). Disabled means something only on a control, one with actions or focus: a label has no enabled
// state to lose, and an element with no states read proves nothing.
func isDisabled(states stateSet, control bool) bool {
	return control && states[0] != 0 && !states.has(stateEnabled) && !states.has(stateSensitive)
}

// menuStillOpen refuses an action on a menu item whose menu has closed: its press would run a command the person no
// longer sees offered.
func menuStillOpen(element *accessible) error {
	if element == nil || !namedByContentRoles[element.RoleName()] {
		return nil
	}
	if states := element.States(); states.has(stateShowing) || states.has(stateVisible) {
		return nil
	}
	return refusal(codeStale, "the menu that item was in has closed: open the menu again and read it (nothing was sent)")
}

// wheelBurst is how many wheel steps go out between two receiver checks: one page (performScroll's 5 per page).
const wheelBurst = 5

// wheel scrolls in bursts and proves the receiver before each one after the first: a window that came over the
// point (a popup the scroll opened, a dialog) would take the rest.
func wheel(target inputTarget, x, y int, direction string, clicks int) (delivered, error) {
	var via string
	for sent := 0; sent < clicks; sent += wheelBurst {
		if sent > 0 {
			if err := target.pointerReaches(x, y); err != nil {
				return delivered{}, uncertain(fmt.Sprintf("%d of %d wheel steps went out, then the window no longer had the point (%v); read the window before going on", sent, clicks, err))
			}
		}
		var err error
		if via, err = desktopScroll(x, y, direction, minIntValue(wheelBurst, clicks-sent)); err != nil {
			return delivered{}, err
		}
	}
	return unverifiedVia(via), nil
}

func performScroll(app appInfo, window *accessible, bounds *frame, request linuxRequest, element *accessible) (delivered, error) {
	pages := request.Pages
	if pages <= 0 {
		pages = 1
	}
	clicks := int(math.Ceil(pages * 5))
	var x, y int
	var err error
	if request.Element != nil || (request.X != nil && request.Y != nil) {
		x, y, err = screenPoint(bounds, request.Element, request.X, request.Y)
	} else if bounds != nil && bounds.Width > 0 && bounds.Height > 0 {
		x = int(math.Round(bounds.X + bounds.Width/2))
		y = int(math.Round(bounds.Y + bounds.Height/2))
	} else {
		err = refusal(codeStateUnavailable, "scroll requires an element, coordinates, or window bounds")
	}
	if err == nil {
		// The wheel goes to the window under the pointer: no activation, so long as nothing covers the point.
		target, lerr := locateWindow(app, window)
		if lerr != nil {
			return delivered{}, lerr
		}
		if err = target.pointerReaches(x, y); err == nil {
			return wheel(target, x, y, request.Direction, clicks)
		}
	}
	// No pointer path: page keys on the focused element.
	key := map[string]string{"up": "Page_Up", "down": "Page_Down", "left": "Left", "right": "Right"}[request.Direction]
	parsed, perr := parseKeySpec(key)
	if perr != nil {
		return delivered{}, perr
	}
	if element != nil {
		element.GrabFocus()
	}
	target, ferr := focusWindow(app, window)
	if ferr != nil {
		return delivered{}, ferr
	}
	var via string
	for i := 0; i < int(math.Ceil(pages)); i++ {
		if i > 0 {
			if aerr := target.stillActive(fmt.Sprintf("%d of %d page keys", i, int(math.Ceil(pages)))); aerr != nil {
				return delivered{}, aerr
			}
		}
		var kerr error
		if via, kerr = desktopPressKey(parsed); kerr != nil {
			if err != nil {
				return delivered{}, fmt.Errorf("%v; %v", err, kerr)
			}
			return delivered{}, kerr
		}
	}
	return unverifiedVia(via), nil
}

package main

// Bringing an element into the window before a pointer click: a click at a frame outside the window lands on
// something else. Chromium scrolls itself with Component.ScrollTo; GTK3 and GTK4 answer it false, and scroll
// through their scroll bar's Value instead, which is in pixels of the content; Qt answers neither
// F:547-548, F:571.

import "time"

const (
	// scrollSettleWait is how long a scrolled element may take to read inside the window: GTK3 0.53 s, GTK4 Files
	// 0.77 s, Chromium 0.73 s after the write.
	scrollSettleWait = 2 * time.Second
	scrollSettlePoll = 50 * time.Millisecond
	// scrollToTopLeft is ATSPI_SCROLL_TOP_LEFT, the type Chromium was seen to honour.
	scrollToTopLeft = uint32(0)
)

// elementOnScreen is the element's frame in window points as it is now, scrolled into the window first when it lies
// outside it. A row a list keeps off screen has no frame at all (GTK3): taking the focus scrolls it in.
func elementOnScreen(element *accessible, bounds *frame) (*frame, error) {
	if bounds == nil {
		return nil, nil
	}
	element.origin = bounds
	live := element.localFrame()
	if live != nil && insideWindow(live, bounds) {
		return live, nil
	}
	if live == nil && !element.GrabFocus() {
		return nil, refusal(codeStateUnavailable, "the element has no on-screen frame, so it cannot be clicked by position (nothing was clicked)")
	}
	if live != nil && !scrollIntoView(element, live, bounds) {
		return nil, refusal(codeStateUnavailable, "the element is outside the window and the app offers no way to scroll it in; scroll the window first, then read it again (nothing was clicked)")
	}
	for deadline := time.Now().Add(scrollSettleWait); time.Now().Before(deadline); time.Sleep(scrollSettlePoll) {
		if live = element.localFrame(); live != nil && insideWindow(live, bounds) {
			return live, nil
		}
	}
	return nil, refusal(codeStateUnavailable, "the element was scrolled toward but did not come inside the window within 2 s; read the window again (nothing was clicked)")
}

// insideWindow is whether the frame's center is inside the window.
func insideWindow(f, bounds *frame) bool {
	x, y := f.X+f.Width/2, f.Y+f.Height/2
	return x >= 0 && y >= 0 && x < bounds.Width && y < bounds.Height
}

// scrollIntoView asks the element's toolkit to scroll it toward the middle of the window.
func scrollIntoView(element *accessible, live, bounds *frame) bool {
	var ok bool
	if element.call(atspiPrefix+"Component.ScrollTo", scrollToTopLeft).Store(&ok) == nil && ok {
		return true
	}
	moved := false
	if dy := live.Y + live.Height/2 - bounds.Height/2; live.Y < 0 || live.Y+live.Height > bounds.Height {
		moved = scrollBarBy(element, stateVertical, dy)
	}
	if dx := live.X + live.Width/2 - bounds.Width/2; live.X < 0 || live.X+live.Width > bounds.Width {
		moved = scrollBarBy(element, stateHorizontal, dx) || moved
	}
	return moved
}

// scrollBarBy moves the nearest scroll bar of the orientation over the element by delta pixels.
func scrollBarBy(element *accessible, orientation int, delta float64) bool {
	bar := nearestScrollBar(element, orientation)
	if bar == nil {
		return false
	}
	value, ok := bar.CurrentValue()
	if !ok {
		return false
	}
	low, _ := bar.floatProp("Value", "MinimumValue")
	high, hasHigh := bar.floatProp("Value", "MaximumValue")
	target := value + delta
	if hasHigh && target > high {
		target = high
	}
	if target < low {
		target = low
	}
	return target != value && bar.setCurrentValue(target) == nil
}

// nearestScrollBar is the scroll bar of the orientation beside the element or one of its ancestors: GTK3 puts two in
// the scroll pane around a list, GTK4 one beside the list.
func nearestScrollBar(element *accessible, orientation int) *accessible {
	node := element.Parent()
	for depth := 0; node != nil && depth < 24; depth++ {
		for _, child := range node.Children() {
			if child.RoleName() == "scroll bar" && child.States().has(orientation) && hasInterface(child.Interfaces(), "Value") {
				return child
			}
		}
		node = node.Parent()
	}
	return nil
}

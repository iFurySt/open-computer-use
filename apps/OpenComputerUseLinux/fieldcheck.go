package main

// After a write, the field is read back; before keys, the field is proven to hold the keyboard. A write reported
// "ok" that did not land is the worst answer there is (a Roundcube compose: fills answered "ok", the fields stayed
// empty).

import (
	"fmt"
	"strings"
	"time"
)

// typeAndRead types segment as keys into the focused field, and reads the field after them where it can: keys the
// field does not show answer uncertain (they went elsewhere, or nowhere), never "ok".
func typeAndRead(focused *accessible, editable bool, segment string) (delivered, error) {
	var interfaces []string
	var role, before string
	readable := false
	if focused != nil && editable {
		interfaces, role = focused.Interfaces(), focused.RoleName()
		before, readable = readText(focused, interfaces, role)
	}
	via, restore, err := typeOrPaste(segment)
	defer restore()
	if err != nil || !readable {
		return unverifiedVia(via), err
	}
	for deadline := time.Now().Add(valueReadBackWait); ; time.Sleep(readBackPoll) {
		after, ok := readText(focused, interfaces, role)
		if !ok {
			return unverifiedVia(via), nil
		}
		if after != before && strings.Contains(after, segment) {
			return verifiedVia(via), nil
		}
		if time.Now().After(deadline) {
			return delivered{}, uncertain("the keys went out but the focused field does not show them (they may have landed elsewhere); read the window before typing again")
		}
	}
}

// textReadsBack waits for a text set the way via says to read back: one that the app took and shows otherwise is
// final, never followed by keys on top of it. Only a field that can't be read (no Text or Value, a read that fails, a
// password) leaves the write's own yes standing, unverified: a field that reads "" was read.
func textReadsBack(element *accessible, interfaces []string, value, via string) (delivered, error) {
	role := element.RoleName()
	for deadline := time.Now().Add(valueReadBackWait); ; time.Sleep(valuePoll) {
		text, ok := readText(element, interfaces, role)
		if !ok {
			return unverifiedVia(via), nil
		}
		if text == value || cleanText(text) == value {
			return verifiedVia(via), nil
		}
		if time.Now().After(deadline) {
			what := "the app took the new text"
			if via != "editable_text" {
				what = "the keys went out (they may have landed in another field)"
			}
			return unverifiedVia(via), uncertain(fmt.Sprintf("could not verify the value: %s but the field reads %q; read it before trying again", what, limitText(cleanText(text), 80)))
		}
	}
}

// readText is what a field holds as the app reads it: its Text (GetText to CharacterCount: GTK4 answers (0, -1) with
// ""), else its Value's number. ok false: it has neither, the read failed, or it is a password, which is never read;
// that says nothing of what it holds, where FullText's "" said it was empty.
func readText(node *accessible, interfaces []string, role string) (string, bool) {
	if role == passwordRole {
		return "", false
	}
	if hasInterface(interfaces, "Text") {
		var text string
		count, err := node.prop("Text", "CharacterCount")
		if err == nil {
			err = node.call(atspiPrefix+"Text.GetText", int32(0), int32(variantInt(count))).Store(&text)
		}
		if err == nil {
			return text, true
		}
	}
	if hasInterface(interfaces, "Value") {
		if value, ok := node.CurrentValue(); ok {
			return formatFloat(value), true
		}
	}
	return "", false
}

// spinNumber is a spin button's value as the app holds it, its Value's number, for every read shown to the caller:
// its text can be an edit not yet committed (the entry read "7" while the app held 4). A read-back after typing
// still reads the text (readText), where the keys land. ok false: no spin button, or no readable Value.
func spinNumber(node *accessible, role string, interfaces []string) (string, bool) {
	if role != "spin button" || !hasInterface(interfaces, "Value") {
		return "", false
	}
	value, ok := node.CurrentValue()
	return formatFloat(value), ok
}

// replaceByKeys focuses the field, selects all and types the value.
// The keys go out only once the field has the keyboard (focusField), and the field is read back after them as a
// toolkit write is (textReadsBack): keys that went to another field answer uncertain, never "ok".
func replaceByKeys(app appInfo, window *accessible, bounds *frame, element *accessible, value string) (delivered, error) {
	// The window first: activating it after the field's grab let the browser put its keyboard back where it was.
	if _, err := focusWindow(app, window); err != nil {
		return delivered{}, err
	}
	if err := focusField(app, window, bounds, element); err != nil {
		return delivered{}, err
	}
	selectAll, _ := parseKeySpec("ctrl+a")
	if _, err := desktopPressKey(selectAll); err != nil {
		return delivered{}, err
	}
	var via string
	var err error
	restore := func() {}
	if value == "" {
		del, _ := parseKeySpec("BackSpace")
		via, err = desktopPressKey(del)
	} else {
		via, restore, err = typeOrPaste(value)
	}
	defer restore()
	if err != nil {
		return delivered{}, err
	}
	return textReadsBack(element, element.Interfaces(), value, via)
}

// fieldFocusWait is how long a field may take to report the keyboard focus a grab or a click gave it: Firefox moves
// it through its content process.
const fieldFocusWait = 300 * time.Millisecond

// focusField gives the element the keyboard: a grab, proven by its FOCUSED state (or a descendant's: a combo's
// entry), else a click at its centre once nothing covers the point, proven the same way. Unproven, it refuses and no
// key is sent: keys sent on a grab's word alone went where the keyboard had been.
func focusField(app appInfo, window *accessible, bounds *frame, element *accessible) error {
	if element.GrabFocus() && hasFocus(window, element) {
		return nil
	}
	element.origin = bounds
	if f := element.localFrame(); f != nil && bounds != nil {
		target, err := raiseWindow(app, window)
		if err != nil {
			return err
		}
		x, y := int(bounds.X+f.X+f.Width/2), int(bounds.Y+f.Y+f.Height/2)
		if err := target.pointerReaches(x, y); err != nil {
			return err
		}
		if _, err := desktopClick(x, y, "left", 1); err != nil {
			return err
		}
		if hasFocus(window, element) {
			return nil
		}
	}
	return refusal(codeActionFailed, "the field did not take the keyboard focus (neither a grab nor a click at its centre gave it), so its value was not typed")
}

// hasFocus waits up to fieldFocusWait for the element, or something inside it, to hold the keyboard focus.
func hasFocus(window, element *accessible) bool {
	for deadline := time.Now().Add(fieldFocusWait); ; time.Sleep(readBackPoll) {
		if element.States().has(stateFocused) {
			return true
		}
		if time.Now().After(deadline) {
			break
		}
	}
	focused := findFocused(window, 3000)
	for depth := 0; focused != nil && depth < 8; depth++ {
		if focused.ref() == element.ref() {
			return true
		}
		focused = focused.Parent()
	}
	return false
}

package main

// Typing and setting values. The text goes in through the toolkit (EditableText, Value) when it takes it, and as
// keys only when it provably did not: a write the app left unanswered, or took and then reads back otherwise, is
// final, because keys on top of it put the text in twice.

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	// insertReadBackWait is how long an accepted insert may take to read back: GTK applies it before answering,
	// Chromium inputs within 15 ms, and macOS waits the same 300 ms before its keys.
	insertReadBackWait = 300 * time.Millisecond
	readBackPoll       = 20 * time.Millisecond
	// valueReadBackWait is how long a set value may take to read back (the set_value verification of #111).
	valueReadBackWait = 600 * time.Millisecond
	valuePoll         = 50 * time.Millisecond
)

// Only an explicit off-screen mark is conclusive. A covered window can lack SHOWING,
// and some toolkits expose text without reporting any geometry.
func offscreenField(node *accessible) bool {
	if node == nil {
		return false
	}
	coords := coordTypeWindow
	if node.c.screenPositionsHold(node.Dest) {
		coords = coordTypeScreen
	}
	_, marked := node.placedIn(coords)
	return marked && (textRoles[node.RoleName()] || node.States().has(stateEditable))
}

// focusedEditable is the app's focused element, with whether it takes
// EditableText calls.
func focusedEditable(window *accessible) (*accessible, bool) {
	focused := findFocused(window, 6000)
	if focused == nil {
		return nil, false
	}
	interfaces := focused.Interfaces()
	return focused, hasInterface(interfaces, "EditableText") && hasInterface(interfaces, "Text")
}

// typeIntoApp types at the focused element's caret, replacing any selection, as a person typing would. It says
// editable_text, verified, when every part went in through the toolkit and read back; keys, verified when the field
// then reads them and unverified when it can't be read or changed otherwise; and fails when a readable field does not
// change.
func typeIntoApp(app appInfo, window *accessible, text string) (delivered, error) {
	if text == "" {
		return delivered{}, nil
	}
	focused, editable := focusedEditable(window)
	if offscreenField(focused) {
		return delivered{}, refusal(codeStateUnavailable, "the focused text field is offscreen; focus a visible field first (nothing was typed)")
	}
	if focused == nil || !editable && !readsTyping(focused) {
		target, err := focusWindow(app, window)
		if err != nil {
			return delivered{}, err
		}
		via, err := typeKeysPausingAtNewlines(app.pid, text, target)
		return unverifiedVia(via), err
	}
	// A newline is the Return key where the field is one line (it submits, as a
	// person's Return does) and where a document keeps a text object per
	// paragraph (LibreOffice): Return starts the next one, which then has the focus.
	splitLines := isSingleLineField(focused) || focused.RoleName() == "paragraph"
	segments := []string{text}
	if splitLines && strings.ContainsAny(text, "\r\n") {
		segments = strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	}
	// The window is proven active once, before the first key, and again before each further one.
	var target *inputTarget
	keys := func(sent int) error {
		if target == nil {
			t, err := focusWindow(app, window)
			if err != nil {
				return err
			}
			target = &t
			return nil
		}
		return target.stillActive(fmt.Sprintf("%d of %d lines", sent, len(segments)))
	}
	way := verifiedVia("editable_text")
	for i, segment := range segments {
		if i > 0 {
			if err := keys(i); err != nil {
				return delivered{}, err
			}
			if _, err := desktopPressKey(parsedKey{Keysym: 0xff0d, Display: "Return"}); err != nil {
				return delivered{}, err
			}
			way.delivery = deliveryUnverified
			time.Sleep(60 * time.Millisecond)
			if segment == "" && i == len(segments)-1 {
				continue
			}
			focused, editable = refocusedEditable(window, focused)
			if offscreenField(focused) {
				return delivered{}, uncertain("focus moved to an offscreen text field after Return; earlier input may have been delivered")
			}
		}
		if segment == "" {
			continue
		}
		if focused != nil && editable {
			inserted, err := insertAtCaret(focused, segment)
			if err != nil {
				return delivered{}, err
			}
			if inserted.took() {
				if inserted.delivery != deliveryVerified {
					way.delivery = deliveryUnverified
				}
				continue
			}
		}
		if err := keys(i); err != nil {
			return delivered{}, err
		}
		typed, err := typeAndRead(focused, editable || focused != nil && readsTyping(focused), segment)
		if err != nil {
			return delivered{}, err
		}
		if way.delivery == deliveryUnverified {
			typed.delivery = deliveryUnverified // the weakest part says it
		}
		way = typed
	}
	return way, nil
}

// readsTyping is whether a focused element is a text field whose Text shows what keys put in it, though it takes no
// EditableText calls: Chromium's and Electron's fields expose Text alone, so keys typed into them were never read back,
// and a field that ignored them answered ok.
func readsTyping(node *accessible) bool {
	return node.States().has(stateEditable) && hasInterface(node.Interfaces(), "Text")
}

// isSingleLineField is a field a newline submits: one that says it is single
// line, or whose role reads as a text field (GTK4 entries set no line state),
// as macOS decides by AXTextField, AXComboBox and AXSearchField.
func isSingleLineField(node *accessible) bool {
	states := node.States()
	if states.has(stateSingleLine) {
		return true
	}
	if states.has(stateMultiLine) {
		return false
	}
	switch translateRole(node.RoleName(), states).role {
	case "AXTextField", "AXComboBox", "AXSearchField":
		return true
	}
	return false
}

// typeKeysPausingAtNewlines types text as keys, letting the app catch up
// before each newline's Return: a key that opens a field as it is typed (a
// file chooser's "/" opens its location entry) left the Return to arrive
// before the field had the path, and the dialog stayed open. Each part goes
// out only while the window still has the keyboard.
func typeKeysPausingAtNewlines(pid int, text string, target inputTarget) (via string, err error) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if i > 0 {
			waitForQuiet(pid, 150*time.Millisecond, 1200*time.Millisecond)
			if err := target.stillActive(fmt.Sprintf("%d of %d lines", i, len(lines))); err != nil {
				return via, err
			}
			if via, err = desktopPressKey(parsedKey{Keysym: 0xff0d, Display: "Return"}); err != nil {
				return via, err
			}
		}
		if line == "" {
			continue
		}
		if needsClipboardPaste(line) {
			var restore func()
			via, restore, err = pasteText(line)
			restore()
			if err != nil {
				return via, err
			}
			continue
		}
		// With the keyboard outside a text field, the first key often opens
		// one (a file chooser's location entry on "/", a list's type-ahead
		// search, a spreadsheet cell's editor): it lands first and the rest
		// follow once the field is there (sent together, "/home" became "/me").
		first, size := utf8.DecodeRuneInString(line)
		if via, err = desktopTypeText(string(first)); err != nil {
			return via, err
		}
		if rest := line[size:]; rest != "" {
			waitForQuiet(pid, 120*time.Millisecond, 800*time.Millisecond)
			if err := target.stillActive(fmt.Sprintf("the first character of line %d", i+1)); err != nil {
				return via, err
			}
			if via, err = desktopTypeText(rest); err != nil {
				return via, err
			}
		}
	}
	return via, nil
}

// waitForQuiet waits until the app's accessibility events have been quiet for
// quiet (as settle does), at most limit; with no event stream, a fixed pause.
func waitForQuiet(pid int, quiet, limit time.Duration) {
	start := time.Now()
	if !changes.start() {
		time.Sleep(400 * time.Millisecond)
		return
	}
	time.Sleep(50 * time.Millisecond)
	for time.Since(start) < limit {
		last := changes.lastEvent(pid)
		if last.Before(start) {
			last = start
		}
		if time.Since(last) >= quiet {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// refocusedEditable is the editable holding the focus after a key moved it (a
// new paragraph), waiting up to 500 ms for the move to land.
func refocusedEditable(window, previous *accessible) (*accessible, bool) {
	var focused *accessible
	var editable bool
	for i := 0; i < 10; i++ {
		focused, editable = focusedEditable(window)
		if focused != nil && (previous == nil || focused.ref() != previous.ref()) {
			return focused, editable
		}
		time.Sleep(50 * time.Millisecond)
	}
	return focused, editable
}

// insertAtCaret inserts text at the caret (over the selection, as typing does): editable_text, verified once it reads
// back, unverified where the field can't be read (the toolkit's yes stands). Not taken with no error means the
// toolkit provably did not take it (it declined, or has no such call) and the text may go in as keys; an error means
// it may have: unanswered, or taken and then read and not shown. Gecko answers InsertText true and changes nothing,
// as it does SetTextContents (writeText), so its fields take keys.
func insertAtCaret(node *accessible, text string) (delivered, error) {
	if node.c.isGecko(node.Dest) {
		return delivered{}, nil
	}
	interfaces, role := node.Interfaces(), node.RoleName()
	before, readable := readText(node, interfaces, role)
	count := node.textUnits(before)
	caret := node.CaretOffset()
	if caret < 0 || caret > count {
		caret = count
	}
	if selections := node.Selections(); len(selections) > 0 {
		start, end := selections[0][0], selections[0][1]
		deleted, err := node.deleteText(start, end)
		if notDelivered(err) {
			deleted = false
		} else if err != nil {
			return delivered{}, err
		}
		if end > start && deleted {
			caret = start
		}
	}
	inserted, err := node.insertText(caret, text)
	if notDelivered(err) {
		return delivered{}, nil
	}
	if err != nil {
		return delivered{}, err
	}
	if !inserted {
		return delivered{}, nil
	}
	for deadline := time.Now().Add(insertReadBackWait); ; time.Sleep(readBackPoll) {
		after, ok := readText(node, interfaces, role)
		if !readable || !ok || after != before && strings.Contains(after, text) {
			node.SetCaretOffset(caret + node.textUnits(text))
			if !readable || !ok {
				return unverifiedVia("editable_text"), nil
			}
			return verifiedVia("editable_text"), nil
		}
		if time.Now().After(deadline) {
			return delivered{}, uncertain("the app took the inserted text but the field does not show it; read the field before typing again (keys now could put it in twice)")
		}
	}
}

// textUnits is the length of text in the unit the toolkit counts offsets in: code points (GTK, Chromium), UTF-16 units
// (Qt, whose offsets are QString indices). Mixing them put the caret past an emoji in the wrong place.
func (a *accessible) textUnits(text string) int {
	if a.c.isQt(a.Dest) {
		return len(utf16.Encode([]rune(text)))
	}
	return utf8.RuneCountInString(text)
}

// notDelivered is an error after which nothing reached the app.
func notDelivered(err error) bool {
	var typed *toolError
	return errors.As(err, &typed) && typed.delivery == deliveryNotDelivered
}

// --- set_value ----------------------------------------------------------------

// setElementValue replaces an element's value: EditableText or Value where the toolkit offers them, otherwise focus,
// select all and type (Chromium and Electron editables do not expose EditableText over AT-SPI). A read-only or
// disabled field is refused before anything is written: Qt applies a write to a read-only line edit (6 of 6).
// A value the element already reads is satisfied with nothing sent.
func setElementValue(app appInfo, window *accessible, bounds *frame, element *accessible, value string) (delivered, error) {
	if offscreenField(element) {
		return delivered{}, refusal(codeStateUnavailable, "the text field is offscreen; show it before setting its value (nothing was written)")
	}
	interfaces := element.Interfaces()
	states := element.States()
	role := element.RoleName()
	if err := refuseUnsettable(states, role); err != nil {
		return delivered{}, err
	}
	// A spin button's number goes through its Value, and is judged there, never by its text: text typed into it
	// stays uncommitted until it is activated, so the entry can read "7" while the app holds 4 (a set judged by the
	// text sent nothing and answered ok). Setting the number it already holds changes nothing.
	if role == "spin button" && hasInterface(interfaces, "Value") {
		if number, err := finiteNumber(value); err == nil {
			return verifiedVia("atspi_value"), setVerifiedValue(element, value, number)
		}
	}
	if now, ok := readText(element, interfaces, role); ok && (now == value || cleanText(now) == value) {
		return delivered{deliverySatisfied, "set_value"}, nil
	}
	if role == "combo box" && !states.has(stateEditable) {
		return chooseOption(app, window, element, value)
	}
	if way, err := writeText(element, interfaces, value); way.took() || err != nil {
		return way, err
	}
	if hasInterface(interfaces, "Value") && !states.has(stateEditable) {
		number, err := finiteNumber(value)
		if err != nil {
			return delivered{}, refusalf(codeInvalidArgs, "%q is not a number for this %s", value, role)
		}
		return verifiedVia("atspi_value"), setVerifiedValue(element, value, number)
	}
	if states.has(stateEditable) || hasInterface(interfaces, "Text") && states.has(stateFocusable) {
		return replaceByKeys(app, window, bounds, element, value)
	}
	return delivered{}, refusal(codeActionFailed, "Cannot set a value for an element that is not settable")
}

// writeText sets an editable element's text through EditableText; done false: nothing was written, and another way
// may set it. Gecko answers SetTextContents (and InsertText) on a page's field true and changes nothing (Firefox ESR:
// the field still read "", the page's own input handler saw nothing, and keys typed after it landed), so its fields
// are left to keys.
func writeText(element *accessible, interfaces []string, value string) (delivered, error) {
	if !hasInterface(interfaces, "EditableText") || element.c.isGecko(element.Dest) {
		return delivered{}, nil
	}
	giveBack := focusForWrite(element)
	ok, err := element.setTextContents(value)
	giveBack() // before the read-back: what the field commits on losing the focus is what it then reads
	if err != nil && !notDelivered(err) {
		return unverifiedVia("editable_text"), err
	}
	if !ok {
		return delivered{}, nil
	}
	if !hasInterface(interfaces, "Text") {
		return unverifiedVia("editable_text"), nil
	}
	return textReadsBack(element, interfaces, value, "editable_text")
}

// focusHolderWalk bounds the walk for the element holding the focus in a written field's window: a dialog's whole tree
// (GNOME Calendar's event dialog is 66 nodes, its main window 405), and no more on a big main window than a click into
// a dialog already walks (editingElsewhere).
const focusHolderWalk = 600

// focusForWrite gives a one-line field the keyboard for a write and returns what gives it back to the element that
// held it: many fields commit their text only on Return or when the focus leaves them, and one written without ever
// holding it never leaves it (GNOME Calendar's event dialog saved the old date under a date field set by value). Handing the focus back makes the field commit, and keys sent next land where they did before. A field that
// already holds the focus, or a window where nothing holds it within the walk's bound, is written as it is.
func focusForWrite(element *accessible) (giveBack func()) {
	none := func() {}
	if role := element.RoleName(); role == "combo box" || role == "spin button" || !isSingleLineField(element) || element.States().has(stateFocused) {
		return none
	}
	top := element.windowAncestor()
	if top == nil {
		return none
	}
	holder := findFocused(top, focusHolderWalk)
	if holder == nil || holder.ref() == element.ref() || !element.GrabFocus() {
		return none
	}
	return func() { holder.GrabFocus() }
}

// refuseUnsettable refuses, before anything is written, a read-only or disabled element. GTK3 marks a non-editable
// entry only by leaving EDITABLE out, and takes the write anyway without showing it.
func refuseUnsettable(states stateSet, role string) error {
	if states.has(stateReadOnly) || textRoles[role] && role != "spin button" && !states.has(stateEditable) {
		return refusal(codeActionFailed, "Cannot set a value for an element that is read-only (nothing was written)")
	}
	if states[0] != 0 && !states.has(stateEnabled) && !states.has(stateSensitive) {
		return refusal(codeDisabled, "the element is disabled: the app does not take a value there now (nothing was written)")
	}
	return nil
}

// decimalNumber is the plain decimal a numeric value is written as (upstream verify_set_value's pattern).
var decimalNumber = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

// finiteNumber reads a value as a finite decimal number: ParseFloat alone takes "NaN", "Inf" and hex.
func finiteNumber(value string) (float64, error) {
	text := strings.TrimSpace(value)
	if !decimalNumber.MatchString(text) {
		return 0, fmt.Errorf("%q is not a decimal number", value)
	}
	number, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsInf(number, 0) || math.IsNaN(number) {
		return 0, fmt.Errorf("%q is not a finite number", value)
	}
	return number, nil
}

// setVerifiedValue writes a number and reads it back: toolkits clamp to their range and snap to their steps without
// saying so, and a slider that took 7.5 and shows 8 has not taken the value asked for.
func setVerifiedValue(element *accessible, text string, number float64) error {
	if err := element.setCurrentValue(number); err != nil {
		return err
	}
	var now float64
	for deadline := time.Now().Add(valueReadBackWait); ; time.Sleep(valuePoll) {
		read, ok := element.CurrentValue()
		if ok && read == number {
			return nil
		}
		now = read
		if time.Now().After(deadline) {
			break
		}
	}
	low, _ := element.floatProp("Value", "MinimumValue")
	high, _ := element.floatProp("Value", "MaximumValue")
	return uncertain(fmt.Sprintf("set_value could not verify %s: the control reads %s (its range is %s to %s; it clamps or snaps to its steps). Read the current value before retrying; the write may have changed the control.",
		strings.TrimSpace(text), formatFloat(now), formatFloat(low), formatFloat(high)))
}

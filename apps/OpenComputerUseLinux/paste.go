package main

// Clipboard paste fallback for characters the active X11 keyboard layout cannot
// type directly (e.g., Unicode/CJK/emoji/smart quotes) or long text bursts.
// Offers the text in-process on CLIPBOARD, sends Ctrl+V, waits for the target
// app to fetch it, and restores the user's prior clipboard text in-place unless
// another client took CLIPBOARD ownership meanwhile.

import (
	"fmt"
	"time"
	"unicode/utf8"
)

const (
	pasteFetchWait  = 500 * time.Millisecond
	pasteFromLength = 100
)

// needsClipboardPaste reports whether text should be delivered via X11
// CLIPBOARD + Ctrl+V rather than individual XTest keystrokes (long text or
// characters missing from the active keyboard layout).
func needsClipboardPaste(text string) bool {
	if isWaylandSession() {
		return false
	}
	x, err := sharedX11()
	if err != nil {
		return false
	}
	return utf8.RuneCountInString(text) >= pasteFromLength || !x.typesOnLayout(text)
}

// typeOrPaste delivers text via XTest keys when every rune exists on the current
// keyboard layout and the text is short; otherwise pastes via X11 CLIPBOARD +
// Ctrl+V and returns a restore callback to put back the previous clipboard text
// once read-back finishes.
func typeOrPaste(text string) (via string, restore func(), err error) {
	if !needsClipboardPaste(text) {
		via, err = desktopTypeText(text)
		return via, func() {}, err
	}
	return pasteText(text)
}

func pasteText(text string) (string, func(), error) {
	saved, savedErr := readClipboard()
	taken, lost, err := clipboardX.offer(text)
	if err != nil {
		return "", func() {}, err
	}
	didRead := false
	restore := func() {
		if savedErr == nil && saved != "" {
			clipboardX.restoreInPlace(lost, saved, false)
		} else if !didRead {
			clipboardX.restoreInPlace(lost, "", true)
		}
	}
	paste, _ := parseKeySpec("ctrl+v")
	via, err := desktopPressKey(paste)
	if err != nil {
		return via, restore, err
	}
	select {
	case <-taken:
		didRead = true
		return "clipboard_paste", restore, nil
	case <-time.After(pasteFetchWait):
		return via, restore, uncertain(fmt.Sprintf("the paste key went out, but no app fetched the clipboard within %d ms, so nothing holding the keyboard took the text: read the window before pasting again", pasteFetchWait.Milliseconds()))
	}
}

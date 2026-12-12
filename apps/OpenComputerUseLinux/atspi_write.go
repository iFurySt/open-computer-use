package main

// Writes and actions on AT-SPI objects, each saying what its answer proves (contract.go writeError). One the app
// left unanswered may still land (a stopped app runs its queue on SIGCONT), so no caller follows it with a second
// way of doing the same thing.

import (
	"time"
	"unicode/utf16"

	"github.com/godbus/dbus/v5"
)

// actionAnswerWait is how long a DoAction's answer is waited for. A press answers within milliseconds; Qt runs a
// press that opens a modal dialog inside the call and answers only when the dialog closes, so waiting longer buys
// nothing but a slower "may have acted".
const actionAnswerWait = 1500 * time.Millisecond

// doAction runs action index. ok is the app's answer: false means it declined and nothing ran.
func (a *accessible) doAction(index int, what string) (bool, error) {
	var ok bool
	if err := a.callWithin(actionAnswerWait, atspiPrefix+"Action.DoAction", int32(index)).Store(&ok); err != nil {
		return false, writeError(what, err)
	}
	return ok, nil
}

func (a *accessible) boolWrite(what, method string, args ...any) (bool, error) {
	var ok bool
	if err := a.call(atspiPrefix+method, args...).Store(&ok); err != nil {
		return false, writeError(what, err)
	}
	return ok, nil
}

func (a *accessible) setTextContents(text string) (bool, error) {
	return a.boolWrite("setting the text", "EditableText.SetTextContents", text)
}

// insertText inserts at a character offset. The length is in the unit the toolkit's bridge cuts the string by: GTK
// hands it to gtk_text_buffer_insert as UTF-8 bytes, Qt's bridge to QString::left as UTF-16 units, where a byte
// count inserted the wrong text.
func (a *accessible) insertText(offset int, text string) (bool, error) {
	length := len(text)
	if a.c.isQt(a.Dest) {
		length = len(utf16.Encode([]rune(text)))
	}
	return a.boolWrite("inserting text", "EditableText.InsertText", int32(offset), text, int32(length))
}

func (a *accessible) deleteText(start, end int) (bool, error) {
	return a.boolWrite("deleting text", "EditableText.DeleteText", int32(start), int32(end))
}

// setCurrentValue writes Value.CurrentValue; the property write has no answer of its own beyond success.
func (a *accessible) setCurrentValue(value float64) error {
	err := a.call("org.freedesktop.DBus.Properties.Set", atspiPrefix+"Value", "CurrentValue", dbus.MakeVariant(value)).Err
	if err != nil {
		return writeError("setting the value", err)
	}
	return nil
}

func (a *accessible) selectChild(index int) (bool, error) {
	return a.boolWrite("selecting the item", "Selection.SelectChild", int32(index))
}

func (a *accessible) clearSelection() (bool, error) {
	return a.boolWrite("clearing the selection", "Selection.ClearSelection")
}

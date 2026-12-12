package main

// XTest input: key chords and typed text (characters outside the layout go through spare keycodes) and the pointer.
// Every call ends the same way on every path (finish): what it still holds is let go, spare keycodes get their old
// meaning back, and the server's own key and button state is read back.

import (
	"fmt"
	"strings"
	"time"

	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
)

// Keys and clicks go with no pause between them: the server and each toolkit take them in order (at zero every click
// and character still landed on GTK3, GTK4, Qt 6 and Chromium; a click 16-24 ms where it took 62-72; docs/references/linux-runtime-measurements.md).
const (
	// clickGap is the pause between the clicks of a multi-click, well inside every toolkit's 400 ms double-click time.
	clickGap = 40 * time.Millisecond
	// wheelGap follows every wheel click, once the server has handled it: Chromium scrolls short when clicks come
	// 4 ms apart and held at 8; 16 ms, a 60 Hz frame, is twice that.
	wheelGap = 16 * time.Millisecond
	// spareSettle lets clients read the key events of spare keycodes before the keycodes lose their meaning (a client
	// translates with the mapping it fetches after MappingNotify): at zero GTK lost every such character, at 80 ms none.
	spareSettle = 80 * time.Millisecond
	// releaseSettle and releasePoll: how long a release held back by a client's grab is waited for, read how often.
	releaseSettle = 250 * time.Millisecond
	releasePoll   = 10 * time.Millisecond
)

func (x *x11Backend) fake(eventType byte, detail byte, rootX, rootY int16) {
	xtest.FakeInput(x.conn, eventType, detail, 0, x.root, rootX, rootY, 0)
	switch eventType {
	case xproto.KeyPress, xproto.KeyRelease:
		x.held.set(int(detail), eventType == xproto.KeyPress)
	case xproto.ButtonPress, xproto.ButtonRelease:
		x.held.set(heldButton+int(detail), eventType == xproto.ButtonPress)
	}
}

// sync waits until the server has handled every request sent so far.
func (x *x11Backend) sync() error {
	_, err := xproto.GetInputFocus(x.conn).Reply()
	return err
}

func (x *x11Backend) pressCode(code xproto.Keycode, down bool) {
	if down {
		x.fake(xproto.KeyPress, byte(code), 0, 0)
	} else {
		x.fake(xproto.KeyRelease, byte(code), 0, 0)
	}
}

// finish ends an input call: whatever it still holds is let go, the spare keycodes it used get their old meaning
// back, and a key or button the server still has down after that is released again and reported (*err).
func (x *x11Backend) finish(used map[uint32]xproto.Keycode, err *error) {
	pressed := x.held.endCall()
	for _, code := range x.held.pressed() {
		x.release(code)
	}
	serr := x.sync()
	x.restoreSpares(used)
	if *err != nil {
		return
	}
	if serr != nil {
		*err = sentErr(serr)
		return
	}
	*err = x.releaseLeftover(pressed)
}

func (x *x11Backend) release(code int) {
	if code >= heldButton {
		x.fake(xproto.ButtonRelease, byte(code-heldButton), 0, 0)
	} else {
		x.fake(xproto.KeyRelease, byte(code), 0, 0)
	}
}

// releaseLeftover reads back what the call pressed. A release a client's synchronous grab holds back lands when the
// client lets events go on, so the read is repeated every releasePoll for up to releaseSettle
// x11/verify.rs INPUT_SETTLE_LIMIT); a key or button still down then is released again, and the call reports that
// its outcome is uncertain.
func (x *x11Backend) releaseLeftover(pressed []int) error {
	if len(pressed) == 0 {
		return nil
	}
	var left []int
	for deadline := time.Now().Add(releaseSettle); ; time.Sleep(releasePoll) {
		var err error
		if left, err = x.stillPressed(pressed); err != nil {
			return sentErr(err)
		}
		if len(left) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			break
		}
	}
	for _, code := range left {
		x.release(code)
	}
	_ = x.sync()
	return uncertain(fmt.Sprintf("%d keys or buttons were still held after the input (a grab froze it); they were released again: read the window before going on", len(left)))
}

// stillPressed is which of pressed the server has down now.
func (x *x11Backend) stillPressed(pressed []int) ([]int, error) {
	keys, kerr := xproto.QueryKeymap(x.conn).Reply()
	pointer, perr := xproto.QueryPointer(x.conn, x.root).Reply()
	if kerr != nil || perr != nil {
		return nil, fmt.Errorf("the key state could not be read back: %v %v", kerr, perr)
	}
	var down []int
	for _, code := range pressed {
		if stillDown(code, keys.Keys, pointer.Mask) {
			down = append(down, code)
		}
	}
	return down, nil
}

// stillDown is whether a key (QueryKeymap's bit vector) or a pointer button (QueryPointer's mask) is down.
func stillDown(code int, keymap []byte, mask uint16) bool {
	if code >= heldButton {
		button := code - heldButton
		return button >= 1 && button <= 5 && mask&(0x80<<button) != 0
	}
	return code/8 < len(keymap) && keymap[code/8]&(1<<(code%8)) != 0
}

// sentErr is the error for input that went out to a server that then stopped answering: it may have landed.
func sentErr(err error) error {
	return uncertain("the X server stopped answering after the input was sent (" + err.Error() + "); read the window before going on")
}

// typingState refuses a keyboard state under which the keycodes chosen would type something else: a second layout
// group, Caps Lock or a modifier someone holds. The core state in
// QueryPointer's mask carries the XKB group in bits 13-14. Num Lock and Scroll Lock change no key used here.
func (x *x11Backend) typingState() error {
	reply, err := xproto.QueryPointer(x.conn, x.root).Reply()
	if err != nil {
		return refusalf(codeStateUnavailable, "the keyboard state could not be read (nothing was typed): %v", err)
	}
	return keyboardStateRefusal(reply.Mask, x.harmlessMods)
}

// keyboardStateRefusal reads a core state mask: the XKB group in bits 13-14, the modifiers in bits 0-7.
func keyboardStateRefusal(mask, harmless uint16) error {
	group, mods := mask>>13&3, mask&0xff&^harmless
	if group == 0 && mods == 0 {
		return nil
	}
	var held []string
	for bit, name := range []string{"Shift", "Caps Lock", "Control", "Alt (Mod1)", "Mod2", "Mod3", "Super (Mod4)", "AltGr (Mod5)"} {
		if mods&(1<<bit) != 0 {
			held = append(held, name)
		}
	}
	if group != 0 {
		held = append(held, fmt.Sprintf("keyboard layout %d of the group", group+1))
	}
	return refusalf(codeStateUnavailable, "keys would type other characters while %s is active: release modifier keys, turn Caps Lock off and select the first keyboard layout (nothing was typed)", strings.Join(held, ", "))
}

// keyCode is the keycode and shift level that type keysym, mapping a spare keycode for one outside the layout.
// With explicit modifiers held (a chord), a letter is sent at its base level so ctrl+A stays ctrl+a.
func (x *x11Backend) keyCode(keysym uint32, chord bool, used map[uint32]xproto.Keycode) (xproto.Keycode, int, error) {
	code, level, ok := x.keyFor(keysym)
	if !ok {
		if code, ok = x.spareFor(keysym, used); !ok {
			return 0, 0, refusalf(codeNotSupported, "cannot type keysym 0x%x: it is not on the keyboard layout and no free keycode is left", keysym)
		}
		level = 0
	}
	if chord && keysym >= 'A' && keysym <= 'Z' {
		level = 0
	}
	return code, level, nil
}

// tap presses and releases one keycode, adding Shift/AltGr as its level needs.
func (x *x11Backend) tap(code xproto.Keycode, level int) {
	var extra []xproto.Keycode
	if level == 1 || level == 3 {
		if shift, ok := x.modifierCode(0xffe1); ok {
			extra = append(extra, shift)
		}
	}
	if level >= 2 {
		if altgr, ok := x.modifierCode(0xfe03); ok {
			extra = append(extra, altgr)
		}
	}
	for _, c := range extra {
		x.pressCode(c, true)
	}
	x.pressCode(code, true)
	x.pressCode(code, false)
	for i := len(extra) - 1; i >= 0; i-- {
		x.pressCode(extra[i], false)
	}
}

// roomFor makes sure a spare keycode is free for a keysym outside the layout: when all are in use, the burst so far is
// flushed and they are restored, and a new burst starts.
func (x *x11Backend) roomFor(keysym uint32, used map[uint32]xproto.Keycode) (map[uint32]xproto.Keycode, error) {
	if _, _, ok := x.keyFor(keysym); ok {
		return used, nil
	}
	if _, mapped := used[keysym]; mapped || len(used) < len(x.spares) {
		return used, nil
	}
	if err := x.sync(); err != nil {
		return used, sentErr(err)
	}
	x.restoreSpares(used)
	return map[uint32]xproto.Keycode{}, nil
}

// PressKey presses a parsed key chord. Every key is found before the first goes down, so a refusal sends nothing.
func (x *x11Backend) PressKey(key parsedKey) (err error) {
	defer x.lock()()
	if err := x.typingState(); err != nil {
		return err
	}
	var held []xproto.Keycode
	for _, modifier := range key.Modifiers {
		code, ok := x.modifierCode(modifier.Keysym)
		if !ok {
			return refusalf(codeNotSupported, "the keyboard layout has no %s key", modifier.Name)
		}
		held = append(held, code)
	}
	used := map[uint32]xproto.Keycode{}
	defer x.finish(used, &err)
	code, level, err := x.keyCode(key.Keysym, len(key.Modifiers) > 0, used)
	if err != nil {
		return err
	}
	for _, c := range held {
		x.pressCode(c, true)
	}
	x.tap(code, level)
	for i := len(held) - 1; i >= 0; i-- {
		x.pressCode(held[i], false)
	}
	return nil
}

// typesOnLayout reports whether every rune in text exists on the active X11
// keyboard layout without needing temporary keycode remapping or clipboard paste.
func (x *x11Backend) typesOnLayout(text string) bool {
	defer x.lock()()
	for _, r := range text {
		if _, _, ok := x.keyFor(keysymForRune(r)); !ok {
			return false
		}
	}
	return true
}

// TypeText types text as key events, including characters outside the layout.
func (x *x11Backend) TypeText(text string) (err error) {
	defer x.lock()()
	if err := x.typingState(); err != nil {
		return err
	}
	used := map[uint32]xproto.Keycode{}
	defer func() { x.finish(used, &err) }()
	typed := 0
	for _, r := range text {
		keysym := keysymForRune(r)
		if used, err = x.roomFor(keysym, used); err != nil {
			return err
		}
		code, level, err := x.keyCode(keysym, false, used)
		if err != nil {
			if typed > 0 {
				return uncertain(fmt.Sprintf("typed %d characters, then stopped: %v", typed, err))
			}
			return err
		}
		x.tap(code, level)
		typed++
		// Each key reaches the server before the next is sent.
		if err := x.sync(); err != nil {
			return sentErr(err)
		}
	}
	return nil
}

func mouseButtonNumber(button string) byte {
	switch strings.ToLower(button) {
	case "right":
		return 3
	case "middle":
		return 2
	}
	return 1
}

func (x *x11Backend) Click(px, py int, button string, count int) (err error) {
	defer x.lock()()
	defer x.finish(nil, &err)
	number := mouseButtonNumber(button)
	x.fake(xproto.MotionNotify, 0, int16(px), int16(py))
	if err := x.sync(); err != nil {
		return sentErr(err)
	}
	for i := 0; i < max(count, 1); i++ {
		if i > 0 {
			time.Sleep(clickGap)
		}
		x.fake(xproto.ButtonPress, number, int16(px), int16(py))
		if err := x.sync(); err != nil {
			return sentErr(err)
		}
		x.fake(xproto.ButtonRelease, number, int16(px), int16(py))
	}
	return nil
}

// Move puts the pointer at the point and presses nothing.
func (x *x11Backend) Move(px, py int) (err error) {
	defer x.lock()()
	defer x.finish(nil, &err)
	x.fake(xproto.MotionNotify, 0, int16(px), int16(py))
	return nil
}

// Drag runs a drag plan (desktop.go dragPlan) with the left button. When a drag and drop started during it (a source
// took XdndSelection), the pointer stays over the target for dndDwell before the release.
func (x *x11Backend) Drag(plan []dragStep) (err error) {
	defer x.lock()()
	defer x.finish(nil, &err)
	starts := x.dndStarts
	for i, step := range plan {
		switch step.button {
		case 1:
			x.fake(xproto.ButtonPress, 1, int16(step.x), int16(step.y))
		case -1:
			x.fake(xproto.ButtonRelease, 1, int16(step.x), int16(step.y))
		default:
			x.fake(xproto.MotionNotify, 0, int16(step.x), int16(step.y))
		}
		if err := x.sync(); err != nil {
			return sentErr(err)
		}
		x.drainEvents()
		pause := step.pause
		if i+1 < len(plan) && plan[i+1].button == -1 && x.dndStarts > starts {
			pause = max(pause, dndDwell)
		}
		time.Sleep(pause)
	}
	return nil
}

// Scroll sends wheel clicks (buttons 4-7) at a point.
func (x *x11Backend) Scroll(px, py int, direction string, clicks int) (err error) {
	defer x.lock()()
	defer x.finish(nil, &err)
	button := map[string]byte{"up": 4, "left": 6, "right": 7}[direction]
	if button == 0 {
		button = 5
	}
	x.fake(xproto.MotionNotify, 0, int16(px), int16(py))
	for i := 0; i < clicks; i++ {
		x.fake(xproto.ButtonPress, button, int16(px), int16(py))
		x.fake(xproto.ButtonRelease, button, int16(px), int16(py))
		if err := x.sync(); err != nil {
			return sentErr(err)
		}
		time.Sleep(wheelGap)
	}
	return nil
}

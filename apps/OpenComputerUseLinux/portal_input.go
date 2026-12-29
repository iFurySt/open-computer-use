package main

// Input through the RemoteDesktop portal session (portal.go): keysyms, pointer moves in a monitor stream's
// coordinates, buttons and the wheel. Each call holds the session, refuses keysyms mutter would drop before sending
// anything, and lets go of what it holds on every path.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

func (p *portalBackend) notify(method string, args ...any) error {
	full := append([]any{p.session, map[string]dbus.Variant{}}, args...)
	return p.call(portalPath, portalRemote+"."+method, full...).Err
}

func (p *portalBackend) keysym(keysym uint32, down bool) error {
	err := p.notify("NotifyKeyboardKeysym", int32(keysym), boolState(down))
	if err == nil || down {
		p.held.set(int(keysym), down) // a failed press may have landed; a failed release is still held
	}
	return err
}

func (p *portalBackend) button(code int32, down bool) error {
	err := p.notify("NotifyPointerButton", code, boolState(down))
	if err == nil || down {
		p.held.set(-int(code), down)
	}
	return err
}

func boolState(down bool) uint32 {
	if down {
		return 1
	}
	return 0
}

// releaseHeld lets go of every key and button the session holds.
func (p *portalBackend) releaseHeld() {
	for _, code := range p.held.pressed() {
		if code < 0 {
			_ = p.button(int32(-code), false)
		} else {
			_ = p.keysym(uint32(code), false)
		}
	}
}

// begin takes the session for one input call. The returned finish lets go of what the call still holds on every
// path, and turns an error after the first event went out into "may have landed".
func (p *portalBackend) begin() (func(*error), error) {
	p.mu.Lock()
	if err := p.ensureSession(); err != nil {
		p.mu.Unlock()
		return nil, unavailable{err} // no session, so nothing went out; the next input path may run
	}
	p.held.endCall()
	return func(err *error) {
		sent := len(p.held.endCall()) > 0
		p.releaseHeld()
		p.mu.Unlock()
		var typed *toolError
		if *err != nil && (sent || busKindOf(*err) == busNoAnswer) && !errors.As(*err, &typed) {
			*err = uncertain(fmt.Sprintf("the RemoteDesktop portal failed after input went out (%v); read the window before going on", *err))
		}
	}, nil
}

// portalReachable is whether the compositor's keysym route types keysym. Measured under mutter on a US layout:
// printable ASCII at either shift level and the function and modifier keys arrive; Latin-1 letters, the euro sign and
// Unicode keysyms are accepted by the call and then dropped.
func portalReachable(keysym uint32) bool {
	return keysym >= 0x20 && keysym <= 0x7e || keysym >= 0xfe00 && keysym <= 0xffff || keysym >= 0x1008ff00
}

func unreachableKeys(keysyms ...uint32) error {
	for _, keysym := range keysyms {
		if !portalReachable(keysym) {
			return refusalf(codeNotSupported, "keysym 0x%x is outside what the Wayland keyboard route delivers (ASCII, function and modifier keys): set the field's value instead of typing it (nothing was typed)", keysym)
		}
	}
	return nil
}

func (p *portalBackend) PressKey(key parsedKey) (err error) {
	keysyms := []uint32{key.Keysym}
	for _, modifier := range key.Modifiers {
		keysyms = append(keysyms, modifier.Keysym)
	}
	if err := unreachableKeys(keysyms...); err != nil {
		return err
	}
	finish, err := p.begin()
	if err != nil {
		return err
	}
	defer finish(&err)
	for _, modifier := range key.Modifiers {
		if err := p.keysym(modifier.Keysym, true); err != nil {
			return err
		}
	}
	if err := p.keysym(key.Keysym, true); err != nil {
		return err
	}
	return p.keysym(key.Keysym, false) // finish releases the modifiers
}

func (p *portalBackend) TypeText(text string) (err error) {
	var keysyms []uint32
	for _, r := range text {
		keysyms = append(keysyms, keysymForRune(r))
	}
	if err := unreachableKeys(keysyms...); err != nil {
		return err
	}
	finish, err := p.begin()
	if err != nil {
		return err
	}
	defer finish(&err)
	for _, keysym := range keysyms {
		if err := p.keysym(keysym, true); err != nil {
			return err
		}
		if err := p.keysym(keysym, false); err != nil {
			return err
		}
		time.Sleep(portalKeyGap)
	}
	return nil
}

// streamFor picks the monitor stream holding a global point.
func (p *portalBackend) streamFor(x, y float64) (portalStream, bool) {
	for _, stream := range p.streams {
		if int(x) >= stream.X && int(y) >= stream.Y && int(x) < stream.X+stream.W && int(y) < stream.Y+stream.H {
			return stream, true
		}
	}
	// A portal that gives no size leaves nothing to check the point against.
	if len(p.streams) > 0 && p.streams[0].W == 0 {
		return p.streams[0], true
	}
	return portalStream{}, false
}

// offScreen refuses a point no shared screen holds. Every caller asks before its first event, so nothing was sent.
func (p *portalBackend) offScreen(x, y int) error {
	if len(p.streams) == 0 {
		return refusal(codeNotSupported, "the RemoteDesktop session has no screen stream, so pointer positions cannot be absolute")
	}
	return refusalf(codeNotSupported, "the point (%d, %d) is on none of the %d screens shared in the RemoteDesktop session, so no input was sent; if the desktop has a screen there, delete %s, restart this server and share every screen in the desktop's dialog", x, y, len(p.streams), portalRestoreTokenPath())
}

func (p *portalBackend) moveTo(x, y float64) error {
	stream, ok := p.streamFor(x, y)
	if !ok {
		return p.offScreen(int(x), int(y))
	}
	return p.notify("NotifyPointerMotionAbsolute", stream.NodeID, x-float64(stream.X), y-float64(stream.Y))
}

// onScreens is a drag plan the shared screens can take, settled before the button goes down. The pick-up and the
// drop must be on a screen. The straight line between them can leave the screens (below the smaller of two side by
// side): a move there is held at the step before it, as the edge of the screen holds a mouse.
func (p *portalBackend) onScreens(plan []dragStep) ([]dragStep, error) {
	plan = slices.Clone(plan)
	for i, step := range plan {
		if _, ok := p.streamFor(float64(step.x), float64(step.y)); ok {
			continue
		}
		if i == 0 || step.button != 0 {
			return nil, p.offScreen(step.x, step.y)
		}
		plan[i].x, plan[i].y = plan[i-1].x, plan[i-1].y
	}
	return plan, nil
}

func evdevButton(button string) int32 {
	switch strings.ToLower(button) {
	case "right":
		return evdevBtnRight
	case "middle":
		return evdevBtnMiddle
	}
	return evdevBtnLeft
}

func (p *portalBackend) Click(x, y int, button string, count int) (err error) {
	finish, err := p.begin()
	if err != nil {
		return err
	}
	defer finish(&err)
	if err := p.moveTo(float64(x), float64(y)); err != nil {
		return err
	}
	code := evdevButton(button)
	for i := 0; i < max(count, 1); i++ {
		if err := p.button(code, true); err != nil {
			return err
		}
		time.Sleep(portalPressHold)
		if err := p.button(code, false); err != nil {
			return err
		}
		time.Sleep(portalClickGap)
	}
	return nil
}

// Move puts the pointer at the point and presses nothing.
func (p *portalBackend) Move(x, y int) (err error) {
	finish, err := p.begin()
	if err != nil {
		return err
	}
	defer finish(&err)
	return p.moveTo(float64(x), float64(y))
}

// Drag runs a drag plan (desktop.go dragPlan) with the left button.
func (p *portalBackend) Drag(plan []dragStep) (err error) {
	finish, err := p.begin()
	if err != nil {
		return err
	}
	defer finish(&err)
	if plan, err = p.onScreens(plan); err != nil {
		return err
	}
	for _, step := range plan {
		if step.button == 0 {
			err = p.moveTo(float64(step.x), float64(step.y))
		} else {
			err = p.button(evdevBtnLeft, step.button > 0)
		}
		if err != nil {
			return err
		}
		time.Sleep(step.pause)
	}
	return nil
}

func (p *portalBackend) Scroll(x, y int, direction string, clicks int) (err error) {
	finish, err := p.begin()
	if err != nil {
		return err
	}
	defer finish(&err)
	if err := p.moveTo(float64(x), float64(y)); err != nil {
		return err
	}
	axis, steps := uint32(0), int32(clicks)
	switch direction {
	case "up":
		steps = -steps
	case "left":
		axis, steps = 1, -steps
	case "right":
		axis = 1
	}
	return p.notify("NotifyPointerAxisDiscrete", axis, steps)
}

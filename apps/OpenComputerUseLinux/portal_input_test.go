package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// B19: keysyms mutter accepts and then drops are refused before anything is sent. The backend here has no
// connection, so any attempt to send would panic.
func TestPortalRefusesKeysMutterDrops(t *testing.T) {
	p := &portalBackend{}
	for _, text := range []string{"café", "€5", "日本"} {
		err := p.TypeText(text)
		var typed *toolError
		if !errors.As(err, &typed) || typed.code != codeNotSupported || typed.delivery != deliveryNotDelivered {
			t.Errorf("TypeText(%q) = %v, want a refusal before sending", text, err)
		}
	}
	if err := p.PressKey(parsedKey{Keysym: 0xe9}); err == nil {
		t.Error("PressKey(é) was not refused")
	}
	for _, keysym := range []uint32{'a', 'Z', '~', ' ', 0xff0d, 0xffe1, 0xffbe, 0x1008ff13} {
		if !portalReachable(keysym) {
			t.Errorf("keysym 0x%x should be sent", keysym)
		}
	}
}

// T11: response 2 is told apart by how long the request waited (the portal's own 25 s give-up against a refusal).
func TestPortalResponseCodes(t *testing.T) {
	if err := portalResponse("Screenshot", 0, time.Second); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		code   uint32
		waited time.Duration
	}{
		"declined":             {1, time.Second},
		"stopped waiting":      {2, 25 * time.Second},
		"one dialog at a time": {2, 50 * time.Millisecond},
	}
	for want, c := range cases {
		err := portalResponse("Screenshot", c.code, c.waited)
		var typed *toolError
		if !errors.As(err, &typed) || typed.code != codePermDenied || !strings.Contains(err.Error(), want) {
			t.Errorf("code %d after %v = %v, want PERM_DENIED naming %q", c.code, c.waited, err, want)
		}
	}
}

func TestPortalPointOnAnUnsharedScreenIsRefused(t *testing.T) {
	p := &portalBackend{streams: []portalStream{{NodeID: 1, W: 2560, H: 1440}}}
	if _, ok := p.streamFor(3000, 100); ok {
		t.Error("a point on an unshared screen went to the shared one")
	}
	if s, ok := p.streamFor(100, 100); !ok || s.NodeID != 1 {
		t.Error("a point on the shared screen was refused")
	}
}

// Two screens side by side, 2560x1440 and 1920x1080: the line from the bottom of the first to the second crosses
// where no screen is. The plan is settled before the button goes down, so no drag is let go half way.
func TestPortalDragKeepsToTheScreens(t *testing.T) {
	p := &portalBackend{streams: []portalStream{{NodeID: 1, W: 2560, H: 1440}, {NodeID: 2, X: 2560, W: 1920, H: 1080}}}
	plan := dragPlan(100, 1400, 4000, 1000, dragDefault)
	got, err := p.onScreens(plan)
	if err != nil || len(got) != len(plan) {
		t.Fatalf("%d steps of %d: %v", len(got), len(plan), err)
	}
	held := 0
	for i, step := range got {
		if _, ok := p.streamFor(float64(step.x), float64(step.y)); !ok {
			t.Errorf("step %d is at (%d, %d), on no screen", i, step.x, step.y)
		}
		if step != plan[i] {
			held++
		}
	}
	last := len(plan) - 1
	if held != 4 || got[0] != plan[0] || got[1] != plan[1] || got[last-1] != plan[last-1] || got[last] != plan[last] {
		t.Errorf("%d moves held; the pick-up or the drop changed: %v", held, got)
	}
	for name, plan := range map[string][]dragStep{
		"drop":    dragPlan(100, 100, 3000, 1300, dragDefault),
		"pick-up": dragPlan(3000, 1300, 100, 100, dragDefault),
	} {
		if _, err := p.onScreens(plan); delivery(err) != deliveryNotDelivered {
			t.Errorf("a %s off the screens: %v", name, err)
		}
	}
}

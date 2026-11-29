package main

import (
	"image"
	"image/color"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// T36: a drag toolkits take for one: the pauses around the press, the moves spread over the travel, and the dwell
// before the release (drag and drop adds dndDwell when it starts, x11input.go Drag).
func TestDragPlanTiming(t *testing.T) {
	plan := dragPlan(10, 20, 110, 220, dragDefault)
	if first := plan[0]; first.x != 10 || first.y != 20 || first.button != 0 || first.pause != dragDefault.hover {
		t.Fatalf("first step %+v", first)
	}
	if press := plan[1]; press.button != 1 || press.pause != dragDefault.pickup {
		t.Fatalf("press %+v", press)
	}
	last := plan[len(plan)-1]
	if last.button != -1 || last.x != 110 || last.y != 220 {
		t.Fatalf("release %+v", last)
	}
	var travel time.Duration
	moves := plan[2 : len(plan)-1]
	for _, step := range moves[:len(moves)-1] {
		travel += step.pause
	}
	if len(moves) != dragMoves || moves[len(moves)-1].pause != dragDefault.dwell || travel < dragDefault.travel-2*dragDefault.travel/dragMoves {
		t.Fatalf("%d moves over %v, dwell %v", len(moves), travel, moves[len(moves)-1].pause)
	}
	if total := plan[0].pause + plan[1].pause + travel + moves[len(moves)-1].pause; total > 300*time.Millisecond {
		t.Fatalf("a drag that is no drag and drop pauses %v, more than the measured floors need", total)
	}
}

// T35: the display server is the one whose socket answers, not the one an environment variable names.
func TestSessionIsTheSocketThatAnswers(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ocus")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	wayland, err := net.Listen("unix", filepath.Join(dir, "wayland-9"))
	if err != nil {
		t.Fatal(err)
	}
	defer wayland.Close()
	x, err := net.Listen("unix", filepath.Join(dir, "x")+":3")
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	for want, values := range map[string]map[string]string{
		"wayland": {"WAYLAND_DISPLAY": "wayland-9", "XDG_RUNTIME_DIR": dir, "XDG_SESSION_TYPE": "x11"},
		"x11":     {"WAYLAND_DISPLAY": "wayland-0", "XDG_RUNTIME_DIR": dir, "XDG_SESSION_TYPE": "wayland", "DISPLAY": filepath.Join(dir, "x") + ":3"},
		"unknown": {"XDG_SESSION_TYPE": "wayland", "DISPLAY": filepath.Join(dir, "x") + ":4"},
	} {
		if got := probeSession(env(values)); got != want {
			t.Errorf("%v = %s, want %s", values, got, want)
		}
	}
}

// B12, T24: a redirected pixmap counts as the window's paint only when the repaint covers what was hidden and the
// rest equals what the screen showed there.
func TestProvenPaint(t *testing.T) {
	fill := func(c color.RGBA) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, 10, 10))
		for i := 0; i < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, 255
		}
		return img
	}
	red, blue := color.RGBA{R: 255}, color.RGBA{B: 255}
	screen := fill(red) // the window shows red where nothing covers it
	for y := 0; y < 5; y++ {
		for x := 0; x < 5; x++ {
			screen.Set(x, y, blue) // and another window's blue over its corner
		}
	}
	hidden := []image.Rectangle{image.Rect(0, 0, 5, 5)}
	own := fill(red)
	if reason := provenPaint(own, screen, image.Rect(0, 0, 6, 6), hidden); reason != "" {
		t.Errorf("a repaint over the hidden corner and the rest as shown is the window's own paint: %s", reason)
	}
	if provenPaint(own, screen, image.Rect(0, 0, 3, 3), hidden) == "" {
		t.Error("a repaint that does not cover the hidden corner proves nothing")
	}
	copied := fill(red)
	copied.Set(7, 7, blue)
	if provenPaint(copied, screen, image.Rect(0, 0, 5, 5), hidden) == "" {
		t.Error("a pixel outside the repaint that differs from the screen is not proven")
	}
}

// B26: the visible frame of a window that draws a GTK shadow is the client rectangle less _GTK_FRAME_EXTENTS.
func TestVisibleFrameLeavesTheShadowOut(t *testing.T) {
	got := visibleFrame(frame{X: 37, Y: 79, Width: 482, Height: 626}, shadowOf([]byte{61, 0, 0, 0, 61, 0, 0, 0, 55, 0, 0, 0, 67, 0, 0, 0}))
	if want := (frame{X: 98, Y: 134, Width: 360, Height: 504}); got != want {
		t.Fatalf("visible frame = %+v, want %+v (Calculator under mutter)", got, want)
	}
	if got := visibleFrame(frame{X: 1, Y: 2, Width: 3, Height: 4}, shadowOf(nil)); got != (frame{X: 1, Y: 2, Width: 3, Height: 4}) {
		t.Fatalf("no shadow changed the frame: %+v", got)
	}
}

// T13: held input is tracked per call, and what is down is what was pressed and not released.
func TestHeldInputTracksTheCall(t *testing.T) {
	var held heldInput
	held.set(38, true)
	held.set(heldButton+1, true)
	held.set(38, false)
	if down := held.pressed(); len(down) != 1 || down[0] != heldButton+1 {
		t.Fatalf("pressed = %v", down)
	}
	if touched := held.endCall(); len(touched) != 2 {
		t.Fatalf("touched = %v", touched)
	}
	if touched := held.endCall(); len(touched) != 0 {
		t.Fatalf("a new call starts empty: %v", touched)
	}
	keymap := make([]byte, 32)
	keymap[38/8] |= 1 << (38 % 8)
	if !stillDown(38, keymap, 0) || stillDown(39, keymap, 0) || !stillDown(heldButton+1, keymap, 0x100) || stillDown(heldButton+3, keymap, 0x100) {
		t.Fatal("stillDown reads the keymap bits and the button mask wrong")
	}
}

// An input path that may have delivered, or refused, is the answer: only a path that could not start gives way to
// the next. If any error ran the next path, a refusal would be typed anyway and an unanswered input go twice.
func TestInputFallsThroughOnlyWhenAPathCouldNotStart(t *testing.T) {
	ran := 0
	second := inputAttempt{name: "second", run: func() error { ran++; return nil }}
	refused := inputAttempt{name: "first", run: func() error { return refusal(codeStateUnavailable, "Caps Lock is on") }}
	if _, err := runInput([]inputAttempt{refused, second}); err == nil || ran != 0 {
		t.Fatalf("a refusal went on to the next path: %v, ran %d", err, ran)
	}
	sent := inputAttempt{name: "first", run: func() error { return uncertain("the server stopped answering") }}
	if _, err := runInput([]inputAttempt{sent, second}); err == nil || ran != 0 {
		t.Fatalf("input that may have landed was sent again: %v, ran %d", err, ran)
	}
	down := inputAttempt{name: "first", run: func() error { return unavailable{refusal(codeStateUnavailable, "no display")} }}
	if _, err := runInput([]inputAttempt{down, second}); err != nil || ran != 1 {
		t.Fatalf("a path that could not start did not give way: %v, ran %d", err, ran)
	}
}

// T37: the core state's group bits and held modifiers refuse typing; Num Lock's bit does not when its row holds only
// Num Lock.
func TestKeyboardStateRefusal(t *testing.T) {
	const numLock = 0x10
	for mask, want := range map[uint16]string{0: "", numLock: "", 0x1: "Shift", 0x2: "Caps Lock", 0x4: "Control", 0x2000: "layout 2", 0x4000: "layout 3"} {
		err := keyboardStateRefusal(mask, numLock)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("mask 0x%x = %v, want %q", mask, err, want)
		}
	}
}

// A control reporting neither ENABLED nor SENSITIVE is disabled (GTK4 sets SENSITIVE alone); a label without either,
// or an element with no states read, is not.
func TestIsDisabled(t *testing.T) {
	sensitiveOnly, enabledSensitive, neither := states(stateSensitive, stateShowing), states(stateEnabled, stateSensitive), states(stateShowing, stateVisible)
	cases := []struct {
		states  [2]uint32
		control bool
		want    bool
	}{{sensitiveOnly, true, false}, {enabledSensitive, true, false}, {neither, true, true}, {neither, false, false}, {[2]uint32{}, true, false}}
	for _, c := range cases {
		if got := isDisabled(stateSet(c.states), c.control); got != c.want {
			t.Errorf("states %v control %v: disabled %v, want %v", c.states, c.control, got, c.want)
		}
	}
}

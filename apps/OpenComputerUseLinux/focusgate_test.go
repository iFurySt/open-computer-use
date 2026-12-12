package main

import (
	"testing"

	"github.com/jezek/xgb/xproto"
)

func TestClickPointChecksWindowBeforeAndAfterRounding(t *testing.T) {
	bounds := &frame{X: -120, Y: 40, Width: 100, Height: 80}
	for _, point := range [][2]float64{
		{5000, 5000}, {-50, -50}, {-0.1, 30}, {12, -0.1}, {100, 10}, {10, 80}, {99.9, 0}, {0, 79.9},
	} {
		_, _, err := clickPoint(bounds, nil, &point[0], &point[1])
		if err == nil || delivery(err) != deliveryNotDelivered {
			t.Errorf("point %v: expected refusal, got %v", point, err)
		}
	}
	for _, point := range [][2]float64{{0, 0}, {99, 79}} {
		x, y, err := clickPoint(bounds, nil, &point[0], &point[1])
		if err != nil || x != int(point[0])-120 || y != int(point[1])+40 {
			t.Errorf("point %v: got %d, %d, %v", point, x, y, err)
		}
	}
}

// B25, T18: same-title twins of one process are told apart by screen position or by being the active one, and refused
// when nothing separates them, never matched to the first one found.
func TestPickWindowTellsTwinsApartOrRefuses(t *testing.T) {
	twins := []x11Window{
		{ID: 10, PID: 7, Title: "Untitled", Bounds: frame{X: 0, Y: 0, Width: 400, Height: 300}},
		{ID: 11, PID: 7, Title: "Untitled", Bounds: frame{X: 400, Y: 120, Width: 400, Height: 300}},
		{ID: 12, PID: 8, Title: "Untitled", Bounds: frame{X: 0, Y: 0, Width: 400, Height: 300}},
	}
	if w, err := pickWindow(twins, twinFacts{pid: 7, title: "Untitled", at: &frame{X: 401, Y: 119}, active: -1}); err != nil || w.ID != 11 {
		t.Fatalf("by position: %v %v", w.ID, err)
	}
	if w, err := pickWindow(twins, twinFacts{pid: 7, title: "Untitled", active: 10}); err != nil || w.ID != 10 {
		t.Fatalf("by activity: %v %v", w.ID, err)
	}
	if _, err := pickWindow(twins, twinFacts{pid: 7, title: "Untitled", active: -1}); err == nil || kindOf(err)["delivery"] != deliveryNotDelivered {
		t.Fatalf("indistinguishable twins: %v", err)
	}
	// Twins at one position (a GTK4 pair, window-relative positions only) are not told apart by it.
	same := []x11Window{twins[0], {ID: 13, PID: 7, Title: "Untitled", Bounds: twins[0].Bounds}}
	if _, err := pickWindow(same, twinFacts{pid: 7, title: "Untitled", at: &frame{}, active: -1}); err == nil {
		t.Fatal("twins at one position were matched")
	}
	// GTK3 reports the frame with the window manager's title bar, X the client window below it.
	decorated := twinFacts{pid: 7, title: "Untitled", at: &frame{X: 399, Y: 96}, active: -1,
		decorations: map[xproto.Window][4]float64{11: {1, 1, 24, 1}}}
	if w, err := pickWindow(twins, decorated); err != nil || w.ID != 11 {
		t.Fatalf("by the decorated frame's position: %v %v", w.ID, err)
	}
	if w, err := pickWindow(twins, twinFacts{pid: 8, title: "Renamed", active: -1}); err != nil || w.ID != 12 {
		t.Fatalf("the one window of a process under another title: %v %v", w.ID, err)
	}
}

// T21: a point outside the window, or under a window stacked above it, is refused; one under a window below is not.
func TestReachesRefusesCoveredPoints(t *testing.T) {
	bounds := frame{X: 100, Y: 100, Width: 400, Height: 300}
	stack := []x11Window{
		{ID: 1, Title: "below", Bounds: frame{X: 0, Y: 0, Width: 1280, Height: 800}},
		{ID: 2, Title: "target", Bounds: bounds},
		{ID: 3, Title: "cover", Bounds: frame{X: 300, Y: 300, Width: 100, Height: 100}},
	}
	target := xproto.Window(2)
	if err := reaches(stack, target, bounds, 150, 150); err != nil {
		t.Fatalf("an open point: %v", err)
	}
	if err := reaches(stack, target, bounds, 350, 350); err == nil || kindOf(err)["delivery"] != deliveryNotDelivered {
		t.Fatalf("a covered point: %v", err)
	}
	if err := reaches(stack, target, bounds, 50, 50); err == nil {
		t.Fatal("a point outside the window")
	}
}

// T21: each press of a multi-click proves its receiver; a refusal after the first press is uncertain and says how
// many presses landed, and one before it is the refusal itself (nothing sent).
func TestPressEachProvesEveryReceiver(t *testing.T) {
	covered := refusal(codeStateUnavailable, "covered")
	for _, tc := range []struct {
		failAt, count, presses int
		delivery               string
	}{{-1, 2, 2, ""}, {0, 2, 0, deliveryNotDelivered}, {1, 2, 1, deliveryUncertain}} {
		checks, presses := 0, 0
		err := pressEach(tc.count, func() error {
			checks++
			if checks-1 == tc.failAt {
				return covered
			}
			return nil
		}, func() error { presses++; return nil })
		if presses != tc.presses || (tc.delivery == "") != (err == nil) || err != nil && kindOf(err)["delivery"] != tc.delivery {
			t.Fatalf("fail at %d: %d presses, %v", tc.failAt, presses, err)
		}
	}
}

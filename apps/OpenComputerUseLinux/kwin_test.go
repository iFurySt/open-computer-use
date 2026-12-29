package main

import (
	"image"
	"image/color"
	"testing"
)

func kwinTestDesktop() kwinDesktop {
	at := func(id string, pid int, title string, f frame) kwinWindow {
		return kwinWindow{ID: id, PID: pid, Title: title, Visible: true, Frame: f, Client: f, Buffer: f}
	}
	calc := at("calc", 7, "Calc", frame{X: 960, Y: 427, Width: 640, Height: 542})
	calc.Client = frame{X: 960, Y: 455, Width: 640, Height: 514}
	calc.Buffer = calc.Client
	return kwinDesktop{
		Screens: []frame{{Width: 2560, Height: 1440}, {X: 2560, Width: 1920, Height: 1080}},
		Windows: []kwinWindow{at("below", 5, "Below", frame{Width: 2560, Height: 1440}), calc, at("chat", 9, "Chat", frame{X: 1500, Y: 400, Width: 300, Height: 300})},
	}
}

func TestKWinFindMatchesPIDThenAUniqueTitle(t *testing.T) {
	d := kwinTestDesktop()
	for _, c := range []struct {
		pid         int
		title, want string
	}{{7, "Calc", "calc"}, {7, "Renamed", "calc"}, {1234, "Chat", "chat"}} { // 1234: a Flatpak's proxy
		if w, err := d.find(c.pid, c.title, false); err != nil || w.ID != c.want {
			t.Errorf("pid %d %q: %q %v", c.pid, c.title, w.ID, err)
		}
	}
	d.Windows[0].Title = "Chat"
	if w, err := d.find(1234, "Chat", false); err == nil {
		t.Errorf("an ambiguous title matched %q", w.ID)
	}
}

func TestKWinOriginIsTheRectangleTheToolkitCountsFrom(t *testing.T) {
	w := kwinWindow{Client: frame{X: 1070, Y: 524, Width: 420, Height: 348}, Buffer: frame{X: 1025, Y: 479, Width: 510, Height: 438}}
	if got := w.origin(&frame{Width: 510, Height: 438}); got != w.Buffer {
		t.Errorf("GTK3: %v", got)
	}
	if got := w.origin(&frame{Width: 420, Height: 348}); got != w.Client {
		t.Errorf("GTK4: %v", got)
	}
}

func TestKWinReachesRefusesCoveredPoints(t *testing.T) {
	d := kwinTestDesktop()
	bounds := d.Windows[1].Client
	if err := d.reaches("calc", bounds, 1000, 800); err != nil {
		t.Errorf("an open point: %v", err)
	}
	if err := d.reaches("calc", bounds, 1550, 500); err == nil {
		t.Error("a covered point was accepted")
	}
	if err := d.reaches("calc", bounds, 1000, 440); err == nil {
		t.Error("a point in the title bar, outside the client area, was accepted")
	}
	d.Windows[2].Visible = false
	if err := d.reaches("calc", bounds, 1550, 500); err != nil {
		t.Errorf("a hidden window covered the point: %v", err)
	}
}

// The picture is one pixel per logical point at any screen scale, and covered parts are black.
func TestCutWindowIsInLogicalPixels(t *testing.T) {
	screens := []frame{{Width: 100, Height: 60}}
	mark := color.RGBA{200, 10, 10, 255}
	for _, scale := range []int{1, 2} {
		picture := image.NewRGBA(image.Rect(0, 0, 100*scale, 60*scale))
		for y := 30 * scale; y < 31*scale; y++ {
			for x := 50 * scale; x < 51*scale; x++ {
				picture.SetRGBA(x, y, mark)
			}
		}
		bounds := frame{X: 40, Y: 20, Width: 80, Height: 30}
		got, err := cutWindow(picture, screens, bounds, nil)
		if err != nil || got.Rect.Dx() != 80 || got.Rect.Dy() != 30 || got.RGBAAt(10, 10) != mark || got.RGBAAt(11, 10) == mark {
			t.Fatalf("scale %d: %v %v", scale, got.Rect, err)
		}
		got, err = cutWindow(picture, screens, bounds, []frame{{X: 45, Y: 25, Width: 10, Height: 10}})
		if err != nil || got.RGBAAt(10, 10) != (color.RGBA{A: 255}) {
			t.Fatalf("scale %d: the covering window shows", scale)
		}
	}
	if _, err := cutWindow(image.NewRGBA(image.Rect(0, 0, 100, 99)), screens, frame{Width: 10, Height: 10}, nil); err == nil {
		t.Fatal("a picture of another layout was cut")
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

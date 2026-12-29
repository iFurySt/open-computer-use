package main

import (
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"slices"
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

// gtk3TestDesktop is a GTK3 header-bar window over a full-screen one, as measured on Plasma 6.8: its buffer is the
// window and the 45 px shadow around it, and its AT-SPI positions count from the buffer (the frame returned).
func gtk3TestDesktop() (kwinDesktop, frame) {
	whole := frame{Width: 2560, Height: 1440}
	window := frame{X: 1070, Y: 524, Width: 420, Height: 348}
	buffer := frame{X: 1025, Y: 479, Width: 510, Height: 438}
	return kwinDesktop{Screens: []frame{whole}, Windows: []kwinWindow{
		{ID: "under", PID: 5, Title: "Under", Visible: true, Frame: whole, Client: whole, Buffer: whole},
		{ID: "gtk3", PID: 7, Title: "Gtk3", Visible: true, Frame: window, Client: window, Buffer: buffer},
	}}, buffer
}

// kwinAnswers has KWin answer its scripts with the workspace d, or fail them with err.
func kwinAnswers(t *testing.T, d kwinDesktop, err error) {
	t.Helper()
	text, bad := json.Marshal(d)
	if bad != nil {
		t.Fatal(bad)
	}
	real := kwinScript
	kwinScript = func(string) (string, error) { return string(text), err }
	t.Cleanup(func() { kwinScript = real })
}

// waylandSession has the test run in a Wayland session with no X display.
func waylandSession(t *testing.T) {
	t.Setenv("DISPLAY", "")
	sessionProbe.Lock()
	kind := sessionProbe.kind
	sessionProbe.kind = "wayland"
	sessionProbe.Unlock()
	t.Cleanup(func() {
		sessionProbe.Lock()
		sessionProbe.kind = kind
		sessionProbe.Unlock()
	})
}

// painted is a rectangle of a picture of the screens, and its color.
type painted struct {
	frame
	color.RGBA
}

// screenPicture is a picture of the screens at scale 1, each rectangle painted over the ones before it.
func screenPicture(width, height int, paint ...painted) *image.RGBA {
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for _, p := range paint {
		area := image.Rect(int(p.X), int(p.Y), int(p.X+p.Width), int(p.Y+p.Height))
		draw.Draw(picture, area, image.NewUniform(p.RGBA), image.Point{}, draw.Src)
	}
	return picture
}

var black = color.RGBA{A: 255}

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

// A point is the window's only where the window is now. Read at one place and since moved, minimized or closed, it
// gets nothing: (1400, 800) is inside the window before and after the move, at another place in it.
func TestKWinReachesAsksTheWindowAsItIsNow(t *testing.T) {
	read := kwinTestDesktop().Windows[1].Client
	for name, change := range map[string]func(d *kwinDesktop){
		"moved": func(d *kwinDesktop) {
			d.Windows[1].Frame.X, d.Windows[1].Client.X, d.Windows[1].Buffer.X = 1360, 1360, 1360
		},
		"minimized": func(d *kwinDesktop) { d.Windows[1].Visible = false },
		"closed":    func(d *kwinDesktop) { d.Windows = slices.Delete(d.Windows, 1, 2) },
	} {
		d := kwinTestDesktop()
		change(&d)
		if err := d.reaches("calc", read, 1400, 800); delivery(err) != deliveryNotDelivered {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The top window at the point takes the click: another app's menu over the window is not the window, its own is.
func TestKWinReachesTellsTheWindowsOwnMenuFromAnothers(t *testing.T) {
	d := kwinTestDesktop()
	bounds := d.Windows[1].Client
	d.Windows[2].Popup = true
	if err := d.reaches("calc", bounds, 1550, 500); err == nil {
		t.Error("a point under another app's menu was accepted")
	}
	d.Windows[2].PID = d.Windows[1].PID
	if err := d.reaches("calc", bounds, 1550, 500); err != nil {
		t.Errorf("a point on the window's own menu: %v", err)
	}
	d.Windows[1].PID, d.Windows[2].PID = 0, 0
	if err := d.reaches("calc", bounds, 1550, 500); err == nil {
		t.Error("windows of no known process were taken for one app")
	}
}

// A window KWin cannot name (two of one title that nothing tells apart) has no place to check a click against.
func TestKWinPointerNeedsTheWindowNamed(t *testing.T) {
	d := kwinTestDesktop()
	d.Windows[2].PID, d.Windows[2].Title = 7, "Calc"
	_, lost := d.find(7, "Calc", false)
	if lost == nil {
		t.Fatal("twins nothing tells apart were matched")
	}
	if err := (inputTarget{lost: lost}).pointerReaches(frame{}, 1000, 800); delivery(err) != deliveryNotDelivered {
		t.Errorf("a click at a point nothing vouches for: %v", err)
	}
}

// A click's point is counted from the rectangle the window had when the app was read. In a window that has moved
// since, that point is another place, so that rectangle is what KWin is asked about, not where the window is now.
func TestKWinPointerAsksAboutTheRectangleThePointCameFrom(t *testing.T) {
	d := kwinTestDesktop()
	read, at := d.Windows[1].Client, 50.0
	x, y, err := screenPoint(&read, nil, &at, &at)
	if err != nil {
		t.Fatal(err)
	}
	target := inputTarget{kwin: "calc"}
	kwinAnswers(t, d, nil)
	if err := target.pointerReaches(read, x, y); err != nil {
		t.Fatalf("a window still where it was read: %v", err)
	}
	d.Windows[1].Frame.X += 40
	d.Windows[1].Client.X += 40
	d.Windows[1].Buffer.X += 40
	kwinAnswers(t, d, nil)
	if err := target.pointerReaches(read, x, y); kindOf(err)["code"] != codeStale {
		t.Errorf("a point counted before the window moved 40 px: %v", err)
	}
	kwinAnswers(t, d, errors.New("the KWin script did not answer"))
	if err := target.pointerReaches(read, x, y); delivery(err) != deliveryNotDelivered {
		t.Errorf("a click KWin said nothing about: %v", err)
	}
}

// KWin that runs and does not answer leaves a window no place to check a click against, so the pointer stops. In a
// session without KWin the window never had one, and the pointer goes as it did.
func TestKWinThatDoesNotAnswerStopsThePointer(t *testing.T) {
	waylandSession(t)
	for _, c := range []struct {
		read    error
		refused bool
	}{{errors.New("the KWin script did not answer"), true}, {errNoKWin, false}} {
		kwinAnswers(t, kwinDesktop{}, c.read)
		target, err := locateWindow(appInfo{}, &accessible{})
		if err != nil {
			t.Fatal(err)
		}
		if err := target.pointerReaches(frame{}, 1000, 800); (delivery(err) == deliveryNotDelivered) != c.refused {
			t.Errorf("KWin read %v: %v", c.read, err)
		}
	}
}

// The shadow a GTK3 window draws is inside the rectangle its positions count from and is not the window: a click
// there lands on what is under it, and a picture of it shows that. The window's own menu reaching into it is its own.
func TestKWinShadowIsNotTheWindow(t *testing.T) {
	d, bounds := gtk3TestDesktop()
	under, window, menu := color.RGBA{0, 200, 0, 255}, color.RGBA{200, 0, 0, 255}, color.RGBA{0, 0, 200, 255}
	popup := frame{X: 1040, Y: 590, Width: 100, Height: 100}
	picture := screenPicture(2560, 1440, painted{d.Windows[0].Frame, under}, painted{d.Windows[1].Frame, window}, painted{popup, menu})
	// In the window's own points, (10, 121) and (20, 121) are in the shadow, the second where the menu is, and
	// (200, 121) is in the window.
	check := func(when string, underMenu color.RGBA) {
		t.Helper()
		parts, err := d.parts("gtk3", bounds)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		got, err := cutWindow(picture, d.Screens, bounds, parts)
		if err != nil || got.RGBAAt(10, 121) != black || got.RGBAAt(20, 121) != underMenu || got.RGBAAt(200, 121) != window {
			t.Errorf("%s: the picture shows %v, %v and %v: %v", when, got.RGBAAt(10, 121), got.RGBAAt(20, 121), got.RGBAAt(200, 121), err)
		}
	}
	check("no menu", black)
	if err := d.reaches("gtk3", bounds, 1045, 600); err == nil {
		t.Error("a point in the shadow, on the window below, was accepted")
	}
	if err := d.reaches("gtk3", bounds, 1085, 600); err != nil {
		t.Errorf("a point in the window: %v", err)
	}

	d.Windows = append(d.Windows, kwinWindow{ID: "menu", PID: 7, Popup: true, Visible: true, Frame: popup, Client: popup, Buffer: popup})
	check("its own menu", menu)
	if err := d.reaches("gtk3", bounds, 1045, 600); err != nil {
		t.Errorf("a point on the window's own menu: %v", err)
	}
	if err := d.reaches("gtk3", bounds, 1035, 600); err == nil {
		t.Error("a point in the shadow beside the menu was accepted")
	}
}

// Two windows can share one rectangle (both maximized). The picture is of the window asked for: black where the other
// is on top of it, never the other's pixels.
func TestKWinPictureIsOfTheWindowNotOfItsRectangle(t *testing.T) {
	d := kwinTestDesktop()
	calc := d.Windows[1]
	d.Windows[2].Frame, d.Windows[2].Client, d.Windows[2].Buffer = calc.Frame, calc.Client, calc.Buffer
	onTop := color.RGBA{0, 0, 200, 255}
	picture := screenPicture(4480, 1440, painted{calc.Frame, onTop})
	for id, want := range map[string]color.RGBA{"calc": black, "chat": onTop} {
		parts, err := d.parts(id, calc.Client)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		got, err := cutWindow(picture, d.Screens, calc.Client, parts)
		if err != nil || got.RGBAAt(100, 100) != want {
			t.Errorf("%s: the picture shows %v, want %v: %v", id, got.RGBAAt(100, 100), want, err)
		}
	}
	if _, err := d.parts("calc", calc.Frame); delivery(err) != deliveryNotDelivered {
		t.Errorf("a rectangle that is not where the window's positions count from: %v", err)
	}
}

// The picture is one pixel per logical point at any screen scale; what a window over this one covers is black, and
// this one's own menu over that shows.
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
		parts := []part{{bounds, true}}
		got, err := cutWindow(picture, screens, bounds, parts)
		if err != nil || got.Rect.Dx() != 80 || got.Rect.Dy() != 30 || got.RGBAAt(10, 10) != mark || got.RGBAAt(11, 10) == mark {
			t.Fatalf("scale %d: %v %v", scale, got.Rect, err)
		}
		parts = append(parts, part{frame{X: 45, Y: 25, Width: 10, Height: 10}, false})
		got, err = cutWindow(picture, screens, bounds, parts)
		if err != nil || got.RGBAAt(10, 10) != black {
			t.Fatalf("scale %d: the covering window shows", scale)
		}
		parts = append(parts, part{frame{X: 48, Y: 28, Width: 4, Height: 4}, true})
		got, err = cutWindow(picture, screens, bounds, parts)
		if err != nil || got.RGBAAt(10, 10) != mark || got.RGBAAt(6, 6) != black {
			t.Fatalf("scale %d: the window's own menu over the covering window does not show", scale)
		}
	}
	if _, err := cutWindow(image.NewRGBA(image.Rect(0, 0, 100, 99)), screens, frame{Width: 10, Height: 10}, nil); err == nil {
		t.Fatal("a picture of another layout was cut")
	}
	picture := image.NewRGBA(image.Rect(0, 0, 100, 60))
	if _, err := cutWindow(picture, screens, frame{Width: 1e5, Height: 1e5}, nil); err == nil {
		t.Fatal("a picture of 10 gigapixels was made")
	}
	for _, none := range [][]frame{nil, {{}}} {
		if _, err := cutWindow(picture, none, frame{Width: 10, Height: 10}, nil); err == nil {
			t.Fatalf("a window was cut from screens %v", none)
		}
	}
}

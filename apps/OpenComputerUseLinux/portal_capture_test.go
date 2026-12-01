package main

import (
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeShot(t *testing.T, dir, name string) string {
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// B11: the portal's file is read when it is ours, fresh and real, and then removed.
func TestPortalFileIsReadThenRemoved(t *testing.T) {
	root := t.TempDir()
	good := writeShot(t, root, "shot.png")
	if data, err := takePortalFile(good, []string{root}, os.Getuid(), time.Now().Add(-time.Second)); err != nil || string(data) != "png" {
		t.Fatalf("own fresh file: %q %v", data, err)
	}
	if _, err := os.Lstat(good); !os.IsNotExist(err) {
		t.Fatal("the screenshot should be removed once read")
	}
}

// B11: a file outside our directories, a link, an old file or another user's is refused and left where it is.
func TestPortalFileIsCheckedBeforeItIsRead(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	roots, start := []string{root}, time.Now().Add(-time.Second)
	outside := writeShot(t, other, "shot.png")
	link := filepath.Join(root, "link.png")
	_ = os.Symlink(outside, link)
	for path, c := range map[string]struct {
		uid       int
		notBefore time.Time
		want      string
	}{
		outside:                         {os.Getuid(), start, "outside"},
		link:                            {os.Getuid(), start, "regular"},
		writeShot(t, root, "old.png"):   {os.Getuid(), time.Now().Add(time.Minute), "not made for this request"},
		writeShot(t, root, "their.png"): {os.Getuid() + 1, start, "another user"},
	} {
		if _, err := takePortalFile(path, roots, c.uid, c.notBefore); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want a refusal saying %q", filepath.Base(path), err, c.want)
		}
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("refused %s was removed", filepath.Base(path))
		}
	}
}

func TestPortalFilePathTakesLocalFileURIsOnly(t *testing.T) {
	for uri, want := range map[string]string{
		"file:///home/a/Pictures/Screenshot%20from%20x.png": "/home/a/Pictures/Screenshot from x.png",
		"file://localhost/tmp/s.png":                        "/tmp/s.png",
	} {
		if got, err := portalFilePath(uri); err != nil || got != want {
			t.Errorf("%s = %q %v, want %q", uri, got, err, want)
		}
	}
	for _, uri := range []string{"https://x/s.png", "file://other/tmp/s.png", "file:///tmp/../etc/passwd", "file:///tmp/a%00b", "s.png"} {
		if _, err := portalFilePath(uri); err == nil {
			t.Errorf("%s was taken", uri)
		}
	}
}

// B10: a window is cut from the screenshot only at a proven place, never an empty or unproven crop handed back as
// the whole screen.
func TestWaylandCropOnlyAtAProvenPlace(t *testing.T) {
	one := []logicalMonitor{{0, 0, 1280, 800, 1}}
	if rect, ok := waylandCrop(frame{X: 100, Y: 50, Width: 300, Height: 200}, one, image.Pt(1280, 800)); !ok || rect != image.Rect(100, 50, 400, 250) {
		t.Fatalf("logical pixels: %v %v", rect, ok)
	}
	hidpi := []logicalMonitor{{0, 0, 1280, 800, 2}}
	if rect, ok := waylandCrop(frame{X: 100, Y: 50, Width: 300, Height: 200}, hidpi, image.Pt(2560, 1600)); !ok || rect != image.Rect(200, 100, 800, 500) {
		t.Fatalf("scale 2: %v %v", rect, ok)
	}
	two := []logicalMonitor{{0, 0, 1280, 800, 1}, {1280, 0, 1920, 1080, 1}}
	if rect, ok := waylandCrop(frame{X: 1300, Y: 10, Width: 100, Height: 100}, two, image.Pt(3200, 1080)); !ok || rect != image.Rect(1300, 10, 1400, 110) {
		t.Fatalf("two monitors: %v %v", rect, ok)
	}
	mixed := []logicalMonitor{{0, 0, 1280, 800, 1}, {1280, 0, 1280, 800, 2}}
	for name, c := range map[string]struct {
		bounds   frame
		monitors []logicalMonitor
		size     image.Point
	}{
		"mixed scales":              {frame{X: 10, Y: 10, Width: 10, Height: 10}, mixed, image.Pt(5120, 1600)},
		"picture of another layout": {frame{X: 10, Y: 10, Width: 10, Height: 10}, one, image.Pt(1920, 1080)},
		"the (0,0) frame of a window that does not know its place, off the picture": {frame{Width: 1400, Height: 900}, one, image.Pt(1280, 800)},
		"no monitors":       {frame{Width: 10, Height: 10}, nil, image.Pt(1280, 800)},
		"a fractional edge": {frame{X: 10.4, Y: 10, Width: 10, Height: 10}, one, image.Pt(1280, 800)},
	} {
		if rect, ok := waylandCrop(c.bounds, c.monitors, c.size); ok {
			t.Errorf("%s: cropped at %v", name, rect)
		}
	}
}

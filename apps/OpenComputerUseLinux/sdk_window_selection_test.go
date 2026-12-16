package main

import (
	"context"
	"errors"
	"testing"

	sdk "github.com/CherryHQ/cherry-computer-use/packages/runtime-go"
	"github.com/iFurySt/open-codex-computer-use/apps/opencomputeruselinux/internal/desktop"
)

func TestSelectLinuxWindowByReference(t *testing.T) {
	app := desktop.App{Name: "Documents"}
	first := desktop.Window{Ref: desktop.Ref{Bus: ":1.8", Path: "/a11y/first"}, Title: "Untitled", States: desktop.States{1 << desktop.StateActive}}
	second := desktop.Window{Ref: desktop.Ref{Bus: ":1.8", Path: "/a11y/second"}, Title: "Untitled"}
	windows := []desktop.Window{first, second}
	const session = "session"
	id := linuxWindowInfo(session, second).ID
	defaultWindow, err := selectLinuxWindow(app, windows, session, "")
	if err != nil || defaultWindow.Ref != first.Ref {
		t.Fatalf("default observation lost the active window: %v, %v", defaultWindow, err)
	}
	selected, err := selectLinuxWindow(app, windows, session, id)
	if err != nil || selected.Ref != second.Ref {
		t.Fatalf("explicit observation selected the wrong window: %v, %v", selected, err)
	}
	if uniqueLinuxWindowTitle(windows, selected) || uniqueLinuxWindowTitle(windows[:1], selected) {
		t.Fatal("display input would be permitted for an ambiguous or replaced window")
	}
	windows[1].Title = "Renamed"
	selected, err = selectLinuxWindow(app, windows, session, id)
	if err != nil || selected.Title != "Renamed" || !uniqueLinuxWindowTitle(windows, selected) {
		t.Fatalf("window ID did not survive a title change: %v, %v", selected, err)
	}
	for _, attempt := range []struct {
		session string
		windows []desktop.Window
	}{{"other-session", windows}, {session, windows[:1]}} {
		_, err := selectLinuxWindow(app, attempt.windows, attempt.session, id)
		var domain *sdk.DomainError
		if !errors.As(err, &domain) || domain.Code != "TARGET_UNAVAILABLE" || domain.Effect != "none" {
			t.Fatalf("foreign or expired window ID was not refused: %v", err)
		}
	}
}

func TestInputGapDoesNotTrustXWayland(t *testing.T) {
	for session, code := range map[string]string{"wayland": "UNSUPPORTED_CAPABILITY", "x11": "INPUT_ACTIVITY_UNKNOWN"} {
		d := &linuxDesktop{engine: desktop.New(desktop.Config{Env: map[string]string{"XDG_SESSION_TYPE": session, "WAYLAND_DISPLAY": "wayland-0"}})}
		var domain *sdk.DomainError
		if err := d.CheckInputSource(context.Background()); !errors.As(err, &domain) || domain.Code != code {
			t.Fatalf("%s: %v", session, err)
		}
	}
}

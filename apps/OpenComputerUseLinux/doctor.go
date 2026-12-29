package main

import (
	"fmt"
	"io"
	"os"
)

// runDoctor checks each piece the runtime depends on and says how to fix what
// is missing.
func runDoctor(stdout io.Writer) error {
	applyDesktopEnvironment()
	ok := true
	report := func(pass bool, name, detail string) {
		mark := "ok  "
		if !pass {
			mark = "FAIL"
		}
		fmt.Fprintf(stdout, "[%s] %s: %s\n", mark, name, detail)
	}
	fmt.Fprintf(stdout, "Open Computer Use %s for Linux (session: %s)\n", version, sessionKind())

	client, err := sharedATSPI()
	if err != nil {
		ok = false
		report(false, "AT-SPI accessibility bus", err.Error())
	} else {
		apps := listApps(client)
		report(true, "AT-SPI accessibility bus", fmt.Sprintf("%d accessible apps", len(apps)))
		if len(apps) == 0 {
			report(false, "accessible apps", "no app has registered with AT-SPI. GTK apps need toolkit-accessibility enabled; Qt apps need QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1; Chromium/Electron need --force-renderer-accessibility")
		}
	}

	if isWaylandSession() {
		if _, err := sharedPortal(); err != nil {
			ok = false
			report(false, "xdg-desktop-portal", err.Error()+". Install xdg-desktop-portal and the desktop's backend (xdg-desktop-portal-gnome or -kde).")
		} else {
			report(true, "xdg-desktop-portal", "RemoteDesktop input and Screenshot capture; the first action asks for permission once")
		}
		if desktop, err := readKWin(); err == nil {
			report(true, "window positions", fmt.Sprintf("KWin reports %d windows on %d screens", len(desktop.Windows), len(desktop.Screens)))
		} else if _, err := gnomeShellWindows(); err != nil {
			report(true, "window positions", "GNOME Shell does not share window positions with this process; coordinates come from AT-SPI, which on Wayland may be window-relative. Prefer element_index actions.")
		}
		if os.Getenv("DISPLAY") != "" {
			if _, err := sharedX11(); err == nil {
				report(true, "Xwayland", "XTest reaches X11 apps as a fallback")
			}
		}
	} else {
		if backend, err := sharedX11(); err != nil {
			ok = false
			report(false, "X11 display", err.Error())
		} else {
			w, h := backend.ScreenSize()
			report(true, "X11 display", fmt.Sprintf("%s, %dx%d, XTEST input, %d free keycodes for non-layout characters", os.Getenv("DISPLAY"), w, h, len(backend.spares)))
		}
	}
	if !ok {
		return fmt.Errorf("some checks failed")
	}
	return nil
}

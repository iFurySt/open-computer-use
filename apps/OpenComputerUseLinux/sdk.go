package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"

	"github.com/CherryHQ/cherry-computer-use/packages/runtime-go"
	"github.com/CherryHQ/cherry-computer-use/packages/runtime-go/webcdp"
	"github.com/iFurySt/open-codex-computer-use/apps/opencomputeruselinux/internal/desktop"
	"github.com/iFurySt/open-codex-computer-use/apps/opencomputeruselinux/internal/desktopentry"
	"github.com/iFurySt/open-codex-computer-use/apps/opencomputeruselinux/internal/display"
)

// linuxDesktop adapts the shared engine to SDK sessions; runtime-go owns identities and snapshots.
type linuxDesktop struct {
	engine       *desktop.Engine
	launches     launches
	cdpLock      sync.Mutex
	cdpEndpoints map[string]*webcdp.Endpoint
}

func newLinuxDesktop() *linuxDesktop {
	return &linuxDesktop{engine: desktop.New(desktop.Config{InputGuard: inputGuard, WaylandHelper: waylandHelperPath()})}
}

// pointerInput reports whether pointer input can be offered: XTEST on X11, and
// on Wayland the wlroots virtual pointer with compositor IPC (Sway, Hyprland).
func (d *linuxDesktop) pointerInput(ctx context.Context) sdkruntime.Availability {
	return availability(d.engine.PointerAvailability(ctx))
}

func availability(native display.Availability) sdkruntime.Availability {
	if native.Status == "available" {
		return sdkruntime.Availability{Status: "available"}
	}
	return sdkruntime.Availability{Status: native.Status, Reason: &sdkruntime.Reason{Code: native.Code, Message: native.Message}}
}

// keyboardInput reports whether keys can be sent: XTEST on X11, and on Wayland
// libei through the RemoteDesktop portal, which also needs the remoteDesktop permission.
func (d *linuxDesktop) keyboardInput(ctx context.Context) sdkruntime.Availability {
	if !d.engine.Wayland() {
		return d.pointerInput(ctx)
	}
	return availability(d.engine.KeyboardAvailability(ctx))
}

const remoteDesktopPermission = "remoteDesktop"

// Permissions reports the Wayland grants this session has. GNOME has the Shell
// extension's desktop control ("unavailable" until the extension runs), KDE the
// installed integration; keys through the portal need remoteDesktop. X11
// sessions and wlroots compositors need none.
func (d *linuxDesktop) Permissions(ctx context.Context) ([]sdkruntime.Permission, error) {
	permissions := []sdkruntime.Permission{}
	if status, applies := d.engine.ShellPermission(ctx); applies {
		permissions = append(permissions, shellPermission(status))
	}
	if status, applies := d.engine.KDEPermission(ctx); applies {
		// Installing the integration is the grant; nothing is asked at run time.
		permissions = append(permissions, sdkruntime.Permission{ID: desktop.KDEPermissionID, Label: "KDE desktop control", Status: status, Interaction: "systemSettings"})
	}
	if d.engine.KeyboardNeedsGrant(ctx) {
		status, _ := d.engine.KeyboardPermission(ctx)
		permissions = append(permissions, sdkruntime.Permission{ID: remoteDesktopPermission, Label: "Remote keyboard input", Status: status, Interaction: "systemPrompt"})
	}
	return permissions, nil
}

// shellPermission describes GNOME desktop control: the Shell asks once the
// extension runs; before that the user must install it and log in again.
func shellPermission(status string) sdkruntime.Permission {
	interaction := "systemPrompt"
	if status == "unavailable" {
		interaction = "systemSettings"
	}
	return sdkruntime.Permission{ID: desktop.ShellPermissionID, Label: "GNOME desktop control", Status: status, Interaction: interaction}
}

// RequestPermissions shows the Shell's or the RemoteDesktop portal's dialog and
// reports the result; declining is a "denied" status, not an error.
func (d *linuxDesktop) RequestPermissions(ctx context.Context, ids []string) ([]sdkruntime.Permission, error) {
	_, shellApplies := d.engine.ShellPermission(ctx)
	_, kdeApplies := d.engine.KDEPermission(ctx)
	for _, id := range ids {
		known := (id == desktop.ShellPermissionID && shellApplies) || (id == desktop.KDEPermissionID && kdeApplies) ||
			(id == remoteDesktopPermission && d.engine.KeyboardNeedsGrant(ctx))
		if !known {
			return nil, sdkruntime.Error("INVALID_ARGUMENT", "Unknown permission for this Linux session: "+id)
		}
	}
	for _, id := range ids {
		if id == desktop.KDEPermissionID {
			// Nothing to ask: the status says whether the integration is installed.
			continue
		}
		if id == desktop.ShellPermissionID {
			// Without the extension there is nothing to ask; the status says so.
			if _, err := d.engine.RequestShell(ctx); err != nil && !isCode(err, "DEPENDENCY_MISSING") {
				return nil, sdkError(err)
			}
			continue
		}
		if err := d.engine.RequestKeyboard(ctx); err != nil {
			if !isCode(err, "PERMISSION_REQUIRED") {
				return nil, sdkError(err)
			}
			permissions, _ := d.Permissions(ctx)
			for i := range permissions {
				if permissions[i].ID == remoteDesktopPermission {
					permissions[i].Status = "denied"
				}
			}
			return permissions, nil
		}
	}
	return d.Permissions(ctx)
}

func isCode(err error, code string) bool {
	var native *desktop.Error
	return errors.As(err, &native) && native.Code == code
}

func sdkError(err error) error {
	var native *desktop.Error
	if errors.As(err, &native) {
		return &sdkruntime.DomainError{Code: native.Code, Message: native.Message, Effect: native.Effect}
	}
	if errors.Is(err, context.Canceled) {
		return sdkruntime.Error("CANCELLED", "Request cancelled")
	}
	return err
}

func (d *linuxDesktop) Capabilities(ctx context.Context) map[string]sdkruntime.Availability {
	available := sdkruntime.Availability{Status: "available"}
	if err := d.engine.Connect(ctx); err != nil {
		available = sdkruntime.Unavailable("DEPENDENCY_MISSING", err.Error())
	}
	capture := availability(d.engine.CaptureAvailability(ctx))
	keyboard := d.keyboardInput(ctx)
	return map[string]sdkruntime.Availability{
		"accessibility": available, "screenshot": capture,
		"click": available, "performSecondaryAction": available, "setValue": available, "typeText": available,
		"scroll": keyboard, "drag": d.pointerInput(ctx), "pressKey": keyboard,
	}
}

func (d *linuxDesktop) Close(context.Context) error { return d.engine.Close() }

func (d *linuxDesktop) Apps(ctx context.Context) ([]sdkruntime.Target, error) {
	apps, skipped, err := d.engine.Apps(ctx)
	if len(skipped) > 0 {
		fmt.Fprintf(os.Stderr, "open-computer-use: skipped %d registered applications; first reason: %v\n", len(skipped), skipped[0])
	}
	if err != nil {
		return nil, sdkError(err)
	}
	targets := make([]sdkruntime.Target, 0, len(apps))
	entries, err := desktopentry.Load(ctx, desktopentry.Roots())
	if err != nil {
		return nil, sdkError(err)
	}
	entries = append(entries, d.launches.entries()...)
	owners := busOwners(ctx, entries)
	for _, app := range apps {
		identity, known := owners[app.PID]
		if !known {
			identity, known = d.launches.identity(app.PID)
		}
		if !known {
			identity = desktopentry.ProcessIdentity(entries, "/proc", app.PID)
			if identity == "" {
				identity = executableIdentity("/proc", app.PID)
			}
		}
		targets = append(targets, sdkruntime.Target{Key: app.Ref.Bus + string(app.Ref.Path), Name: app.Name, Identity: identity, Native: app})
	}
	return targets, nil
}

func (d *linuxDesktop) ListWindows(ctx context.Context, target sdkruntime.Target, appSessionID string) ([]sdkruntime.Window, error) {
	windows, err := d.engine.Windows(ctx, target.Native.(desktop.App))
	if err != nil {
		return nil, sdkError(err)
	}
	listed := make([]sdkruntime.Window, 0, len(windows))
	for _, window := range windows {
		listed = append(listed, linuxWindowInfo(appSessionID, window))
	}
	return listed, nil
}

func linuxWindowInfo(appSessionID string, window desktop.Window) sdkruntime.Window {
	return sdkruntime.Window{
		ID:             sdkruntime.AppID(appSessionID + "\x00" + window.Ref.Bus + "\x00" + string(window.Ref.Path)),
		Title:          window.Title,
		CoordinationID: sdkruntime.AppID(window.Ref.Bus + "\x00" + string(window.Ref.Path)),
	}
}

func selectLinuxWindow(app desktop.App, windows []desktop.Window, appSessionID, windowID string) (desktop.Window, error) {
	if windowID == "" {
		return desktop.MainWindow(app, windows)
	}
	for _, window := range windows {
		if linuxWindowInfo(appSessionID, window).ID == windowID {
			return window, nil
		}
	}
	return desktop.Window{}, sdkruntime.Error("TARGET_UNAVAILABLE", "No matching window is available in this application session")
}

// Display backends can only map an AT-SPI window by PID and title. The
// accessible reference must still exist and the title must be unambiguous.
func uniqueLinuxWindowTitle(windows []desktop.Window, selected desktop.Window) bool {
	count := 0
	found := false
	for _, window := range windows {
		if window.Title == selected.Title {
			count++
			found = found || window.Ref == selected.Ref
		}
	}
	return found && count == 1
}

func (d *linuxDesktop) validateDisplayWindow(ctx context.Context, native desktop.Observation) error {
	windows, err := d.engine.Windows(ctx, native.App)
	if err != nil {
		return sdkError(err)
	}
	if !uniqueLinuxWindowTitle(windows, native.Window) {
		return sdkruntime.Error("TARGET_UNAVAILABLE", "The observed window cannot be matched uniquely to the display")
	}
	return nil
}

func (d *linuxDesktop) Observe(ctx context.Context, target sdkruntime.Target, options sdkruntime.ObserveOptions) (sdkruntime.Observation, error) {
	app := target.Native.(desktop.App)
	windows, err := d.engine.Windows(ctx, app)
	if err != nil {
		return sdkruntime.Observation{}, sdkError(err)
	}
	window, err := selectLinuxWindow(app, windows, options.AppSessionID, options.WindowID)
	if err != nil {
		return sdkruntime.Observation{}, sdkError(err)
	}
	readLimit := -1
	if limit, ok := observeTextLimit(options); ok {
		readLimit = limit
	}
	native, err := d.engine.ObserveWindow(ctx, app, window, desktop.TreeOptions{WithoutAX: options.IncludeAX != nil && !*options.IncludeAX, MaxNodes: options.MaxTreeNodes, MaxDepth: options.MaxTreeDepth, TextReadLimit: readLimit})
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return sdkruntime.Observation{}, sdkruntime.Error("CANCELLED", "Observation cancelled")
		}
		return sdkruntime.Observation{}, sdkError(err)
	}
	if len(windows) == 1 {
		d.resolveWebInput(target.Key, int(app.PID), window.Title)
	} else {
		d.forgetCdpEndpoint(target.Key)
	}
	displayUnambiguous := uniqueLinuxWindowTitle(windows, window)
	tree := sdkruntime.Tree{Status: "available", Elements: make([]sdkruntime.Element, 0, len(native.Nodes)), Truncated: []string{}}
	if native.NodesTruncated {
		tree.Truncated = append(tree.Truncated, "nodes")
	}
	if native.DepthTruncated {
		tree.Truncated = append(tree.Truncated, "depth")
	}
	pointer := displayUnambiguous && d.pointerInput(ctx).Status == "available"
	for index, node := range native.Nodes {
		element := sdkruntime.Element{ID: strconv.Itoa(index), Role: node.Role, Name: options.LimitText(node.Name, &tree), Native: node}
		if node.Parent >= 0 {
			element.ParentID = strconv.Itoa(node.Parent)
		}
		if value := nodeValue(node); value != "" {
			element.Value = options.LimitText(value, &tree)
		}
		if _, ok := desktop.ClickAction(node.Actions); ok || (pointer && node.Extents != nil) {
			element.Actions = append(element.Actions, "click")
		}
		for _, action := range node.Actions {
			if action.Label() != "" {
				element.SecondaryActions = append(element.SecondaryActions, sdkruntime.SecondaryAction{ID: strconv.Itoa(int(action.Index)), Label: action.Label()})
			}
		}
		if len(element.SecondaryActions) > 0 {
			element.Actions = append(element.Actions, "performSecondaryAction")
		}
		if node.Settable() {
			element.Actions = append(element.Actions, "setValue")
		}
		tree.Elements = append(tree.Elements, element)
	}
	if options.IncludeAX != nil && !*options.IncludeAX {
		tree = sdkruntime.Tree{Status: "unavailable", Reason: &sdkruntime.Reason{Code: "OBSERVATION_NOT_REQUESTED", Message: "Accessibility tree was not requested"}}
	}
	observation := sdkruntime.Observation{Window: linuxWindowInfo(options.AppSessionID, window), Tree: tree, Native: native}
	if options.IncludeScreenshot != nil && !*options.IncludeScreenshot {
		observation.Screenshot = sdkruntime.Capture{Status: "unavailable", Reason: &sdkruntime.Reason{Code: "CAPTURE_NOT_REQUESTED", Message: "Screenshot was not requested"}}
		return observation, nil
	}
	if !displayUnambiguous {
		observation.Screenshot = sdkruntime.Capture{Status: "unavailable", Reason: &sdkruntime.Reason{Code: "TARGET_UNAVAILABLE", Message: "The observed window cannot be matched uniquely to the display"}}
		return observation, nil
	}
	capture := d.engine.Capture(ctx, app.PID, window.Title)
	if capture.Reason != nil {
		observation.Screenshot = sdkruntime.Capture{Status: "unavailable", Reason: &sdkruntime.Reason{Code: capture.Reason.Code, Message: capture.Reason.Message}}
	} else if err := d.validateDisplayWindow(ctx, native); err != nil {
		observation.Screenshot = sdkruntime.Capture{Status: "unavailable", Reason: &sdkruntime.Reason{Code: "TARGET_UNAVAILABLE", Message: err.Error()}}
	} else {
		observation.Screenshot = sdkruntime.Capture{Status: "available", Image: &sdkruntime.Image{MimeType: "image/png", Width: capture.Width, Height: capture.Height, DataBase64: base64.StdEncoding.EncodeToString(capture.PNG)}}
	}
	return observation, nil
}

// observeTextLimit mirrors ObserveOptions.LimitText so the engine reads no more text than is shown.
func observeTextLimit(options sdkruntime.ObserveOptions) (int, bool) {
	if text, ok := options.TextLimit.(string); ok && text == "max" {
		return 0, false
	}
	if number, ok := options.TextLimit.(float64); ok {
		return int(number), true
	}
	return 500, true
}

func nodeValue(node desktop.Node) string {
	if node.Text != "" {
		return node.Text
	}
	if node.Value != nil {
		return strconv.FormatFloat(*node.Value, 'f', -1, 64)
	}
	return ""
}

func (d *linuxDesktop) Click(ctx context.Context, target sdkruntime.Target, observation sdkruntime.Observation, element sdkruntime.Element) error {
	return d.Act(ctx, target, observation, &element, sdkruntime.Action{Type: "click", Button: "left", Count: 1})
}

// Act prefers semantic actions. Pointer and keyboard variants need
// allowGlobalInput; pointer input needs X11 or the wlroots virtual pointer, keys
// need X11, the wlroots virtual keyboard or the Wayland remoteDesktop permission. Targets are checked before any input is sent.
func (d *linuxDesktop) Act(ctx context.Context, sdkTarget sdkruntime.Target, observation sdkruntime.Observation, element *sdkruntime.Element, action sdkruntime.Action) error {
	_, err := d.ActWithDelivery(ctx, sdkTarget, observation, element, action)
	return err
}

func (d *linuxDesktop) ActWithDelivery(ctx context.Context, sdkTarget sdkruntime.Target, observation sdkruntime.Observation, element *sdkruntime.Element, action sdkruntime.Action) (string, error) {
	native := observation.Native.(desktop.Observation)
	// Chromium and Electron pages take text and keys through the page, which needs no global input.
	// The page channel was resolved while observing, so nothing is inferred from attempted typing.
	if element == nil && (action.Type == "typeText" || action.Type == "pressKey") {
		if endpoint := d.cdpEndpoint(sdkTarget.Key); endpoint != nil {
			windows, err := d.engine.Windows(ctx, native.App)
			if err != nil {
				return "", sdkError(err)
			}
			if len(windows) == 1 && uniqueLinuxWindowTitle(windows, native.Window) {
				if err := sdkruntime.CheckInputGap(ctx); err != nil {
					return "", err
				}
				err := deliverWebInput(ctx, endpoint, action)
				switch {
				case err == nil:
					return "page", nil
				case errors.Is(err, webcdp.ErrNotDelivered):
					return "", &sdkruntime.DomainError{Code: "TARGET_UNAVAILABLE", Message: "The page ignored the text", Effect: "possible"}
				default:
					return "", &sdkruntime.DomainError{Code: "TARGET_UNAVAILABLE", Message: "Page input outcome unknown", Effect: "possible"}
				}
			}
			d.forgetCdpEndpoint(sdkTarget.Key)
			return "", sdkruntime.Error("TARGET_UNAVAILABLE", "Page target is no longer unique")
		}
	}
	var node desktop.Node
	if element != nil {
		node = element.Native.(desktop.Node)
	}
	target := desktop.GlobalTarget{PID: native.App.PID, Title: native.Window.Title, Window: native.Window.Ref}
	requireWindowInput := func(availability sdkruntime.Availability) error {
		if err := d.requireGlobalInput(action, availability); err != nil {
			return err
		}
		if err := d.validateDisplayWindow(ctx, native); err != nil {
			return err
		}
		return sdkruntime.CheckInputGap(ctx)
	}
	switch action.Type {
	case "click":
		click, semantic := desktop.ClickAction(node.Actions)
		if element != nil && semantic && action.Button == "left" && action.Count == 1 {
			return "accessibility", sdkError(d.engine.DoAction(ctx, native.Window, node, click))
		}
		if err := requireWindowInput(d.pointerInput(ctx)); err != nil {
			return "", err
		}
		button := map[string]byte{"left": 1, "middle": 2, "right": 3}[action.Button]
		if element == nil {
			point, err := d.windowPoint(ctx, target, sdkruntime.Point{X: *action.X, Y: *action.Y})
			if err != nil {
				return "", err
			}
			return "global", sdkError(d.engine.PointerClick(ctx, target, point, button, action.Count))
		}
		if node.Extents == nil {
			return "", sdkruntime.Error("UNSUPPORTED_CAPABILITY", "Element has no bounds for a pointer click")
		}
		current, err := d.engine.Revalidate(ctx, native.Window, node)
		if err != nil {
			return "", sdkError(err)
		}
		center, err := d.engine.ElementCenter(ctx, target, current)
		if err != nil {
			return "", sdkError(err)
		}
		return "global", sdkError(d.engine.PointerClick(ctx, target, center, button, action.Count))
	case "performSecondaryAction":
		for _, candidate := range node.Actions {
			if strconv.Itoa(int(candidate.Index)) == action.ActionID {
				return "accessibility", sdkError(d.engine.DoAction(ctx, native.Window, node, candidate))
			}
		}
		return "", sdkruntime.Error("UNSUPPORTED_CAPABILITY", "Element does not expose this secondary action")
	case "setValue":
		return "accessibility", sdkError(d.engine.SetValue(ctx, native.Window, node, action.Value))
	case "typeText":
		err := d.engine.TypeText(ctx, native.Window, action.Text)
		var engineError *desktop.Error
		if !errors.As(err, &engineError) || engineError.Code != desktop.ErrNoFocusedText {
			return "accessibility", sdkError(err)
		}
		if err := requireWindowInput(d.keyboardInput(ctx)); err != nil {
			var domain *sdkruntime.DomainError
			errors.As(err, &domain)
			return "", sdkruntime.Error(domain.Code, engineError.Message+"; typing without one needs global input: "+domain.Message)
		}
		return "global", sdkError(d.engine.TypeKeys(ctx, target, action.Text))
	case "pressKey":
		if err := requireWindowInput(d.keyboardInput(ctx)); err != nil {
			return "", err
		}
		return "global", sdkError(d.engine.PressKey(ctx, target, action.Key))
	case "scroll":
		if err := requireWindowInput(d.keyboardInput(ctx)); err != nil {
			return "", err
		}
		return "global", sdkError(d.engine.PageScroll(ctx, target, action.Direction, action.Pages))
	case "drag":
		if err := requireWindowInput(d.pointerInput(ctx)); err != nil {
			return "", err
		}
		from, err := d.windowPoint(ctx, target, *action.From)
		if err != nil {
			return "", err
		}
		to, err := d.windowPoint(ctx, target, *action.To)
		if err != nil {
			return "", err
		}
		return "global", sdkError(d.engine.Drag(ctx, target, from, to))
	default:
		return "", sdkruntime.Error("UNSUPPORTED_CAPABILITY", "Unknown action")
	}
}

// requireGlobalInput refuses before dispatch unless the caller allowed global
// input and the session can deliver it.
func (d *linuxDesktop) requireGlobalInput(action sdkruntime.Action, availability sdkruntime.Availability) error {
	if availability.Status != "available" {
		return sdkruntime.Error(availability.Reason.Code, availability.Reason.Message)
	}
	if !action.AllowGlobalInput {
		return sdkruntime.Error("PERMISSION_REQUIRED", "This Linux action moves the shared pointer or keyboard; it needs allowGlobalInput: true")
	}
	return nil
}

// windowPoint maps screenshot coordinates, relative to the observed window, to
// the screen and refuses points outside that window.
func (d *linuxDesktop) windowPoint(ctx context.Context, target desktop.GlobalTarget, point sdkruntime.Point) (desktop.Point, error) {
	window, err := d.engine.WindowRect(ctx, target)
	if err != nil {
		return desktop.Point{}, sdkError(err)
	}
	if !insideWindowAxis(window.X, window.Width, point.X) || !insideWindowAxis(window.Y, window.Height, point.Y) {
		return desktop.Point{}, sdkruntime.Error("INVALID_ARGUMENT", "Point is outside the observed window")
	}
	return desktop.Point{X: window.X + point.X, Y: window.Y + point.Y}, nil
}

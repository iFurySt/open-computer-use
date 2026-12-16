package main

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"

	sdk "github.com/CherryHQ/cherry-computer-use/packages/runtime-go"
	"github.com/CherryHQ/cherry-computer-use/packages/runtime-go/webcdp"
)

//go:embed sdk.ps1
var sdkWindowsScript string

//go:embed sdk_apps.ps1
var sdkAppsScript string

type sdkBridge interface {
	Run(context.Context, any) (json.RawMessage, error)
	Close(context.Context) error
}
type windowsDesktop struct {
	bridge sdkBridge
}
type windowsTarget struct {
	PID      int    `json:"pid"`
	Started  string `json:"started"`
	HWND     int64  `json:"hwnd"`
	Name     string `json:"name"`
	Title    string `json:"title"`
	Identity string `json:"identity"`
}
type windowsObservation struct {
	Target   windowsTarget
	Bounds   *sdk.Rect
	Endpoint *webcdp.Endpoint
}

func (d *windowsDesktop) Capabilities(context.Context) map[string]sdk.Availability {
	availability := sdk.Availability{Status: "available"}
	if _, err := exec.LookPath("powershell.exe"); err != nil {
		availability = sdk.Unavailable("DEPENDENCY_MISSING", "Windows PowerShell is required for UI Automation")
	}
	capabilities := map[string]sdk.Availability{}
	for _, name := range []string{"accessibility", "screenshot", "click", "scroll", "drag", "typeText", "pressKey", "setValue", "performSecondaryAction"} {
		capabilities[name] = availability
	}
	return capabilities
}
func (d *windowsDesktop) run(ctx context.Context, operation any, result any) error {
	if d.bridge == nil {
		var err error
		d.bridge, err = newSDKBridge()
		if err != nil {
			return err
		}
	}
	data, err := d.bridge.Run(ctx, operation)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}
func (d *windowsDesktop) Apps(ctx context.Context) ([]sdk.Target, error) {
	var apps []windowsTarget
	if err := d.run(ctx, map[string]any{"method": "apps"}, &apps); err != nil {
		return nil, err
	}
	targets := make([]sdk.Target, 0, len(apps))
	for _, app := range apps {
		targets = append(targets, sdk.Target{Key: fmt.Sprintf("%d:%s:%s", app.PID, app.Started, app.Identity), Name: app.Name, Identity: app.Identity, Native: app})
	}
	return targets, nil
}

func (d *windowsDesktop) ListWindows(ctx context.Context, target sdk.Target, appSessionID string) ([]sdk.Window, error) {
	var windows []sdk.Window
	err := d.run(ctx, map[string]any{"method": "windows", "target": target.Native, "appSessionId": appSessionID}, &windows)
	return windows, err
}

func (d *windowsDesktop) ResolveAppIdentity(ctx context.Context, query string) (sdk.AppIdentity, error) {
	var identity sdk.AppIdentity
	err := d.run(ctx, map[string]any{"method": "resolveIdentity", "query": query}, &identity)
	return identity, err
}

func (d *windowsDesktop) ResolvePresentationIdentity(ctx context.Context, query string) (sdk.AppIdentity, error) {
	var identity sdk.AppIdentity
	err := d.run(ctx, map[string]any{"method": "resolveIdentity", "query": query, "allowShellItems": true}, &identity)
	return identity, err
}

func (d *windowsDesktop) AppIcon(ctx context.Context, identity string) ([]byte, error) {
	var encoded string
	if err := d.run(ctx, map[string]any{"method": "appIcon", "identity": identity}, &encoded); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(encoded)
}

func (d *windowsDesktop) LaunchApp(ctx context.Context, identity sdk.AppIdentity) error {
	current, err := d.ResolveAppIdentity(ctx, identity.Query)
	if err != nil {
		return err
	}
	if current.ID != identity.ID {
		return sdk.Error("TARGET_UNAVAILABLE", "Application identity changed before launch")
	}
	if ctx.Err() != nil {
		return sdk.Error("CANCELLED", "Application launch cancelled before dispatch")
	}
	if err := sdk.CheckInputGap(ctx); err != nil {
		return err
	}
	return launchWindowsApp(current)
}
func (d *windowsDesktop) Observe(ctx context.Context, target sdk.Target, options sdk.ObserveOptions) (sdk.Observation, error) {
	var result struct {
		sdk.Observation
		Target      windowsTarget              `json:"target"`
		Bounds      *sdk.Rect                  `json:"bounds"`
		WindowCount int                        `json:"windowCount"`
		References  map[string]json.RawMessage `json:"references"`
	}
	if err := d.run(ctx, map[string]any{"method": "observe", "target": target.Native, "options": options}, &result); err != nil {
		return sdk.Observation{}, err
	}
	for i := range result.Tree.Elements {
		result.Tree.Elements[i].Native = result.References[result.Tree.Elements[i].ID]
	}
	native := windowsObservation{Target: result.Target, Bounds: result.Bounds}
	// DevTools page titles cannot identify a particular HWND in a multi-window process.
	if result.WindowCount == 1 {
		native.Endpoint = resolveWebInput(ctx, result.Target)
	}
	result.Observation.Native = native
	return result.Observation, nil
}
func (d *windowsDesktop) Click(ctx context.Context, target sdk.Target, observation sdk.Observation, element sdk.Element) error {
	return d.Act(ctx, target, observation, &element, sdk.Action{Type: "click", Button: "left", Count: 1})
}
func (d *windowsDesktop) Act(ctx context.Context, sdkTarget sdk.Target, observation sdk.Observation, element *sdk.Element, action sdk.Action) error {
	_, err := d.ActWithDelivery(ctx, sdkTarget, observation, element, action)
	return err
}

func (d *windowsDesktop) ActWithDelivery(ctx context.Context, sdkTarget sdk.Target, observation sdk.Observation, element *sdk.Element, action sdk.Action) (string, error) {
	if ctx.Err() != nil {
		return "", sdk.Error("CANCELLED", "Action cancelled before dispatch")
	}
	native := observation.Native.(windowsObservation)
	// Web content in Chromium and Electron takes input through the page, not through window messages.
	// The endpoint was resolved while observing, so this path never sends input to find out.
	if native.Endpoint != nil && element == nil && (action.Type == "typeText" || action.Type == "pressKey") {
		var unique bool
		if err := d.run(ctx, map[string]any{"method": "validatePageTarget", "target": native.Target}, &unique); err != nil {
			return "", err
		}
		if unique {
			if err := sdk.CheckInputGap(ctx); err != nil {
				return "", err
			}
			err := deliverWebInput(ctx, native.Endpoint, action)
			switch {
			case err == nil:
				return "page", nil
			case errors.Is(err, webcdp.ErrNotDelivered):
				return "", &sdk.DomainError{Code: "TARGET_UNAVAILABLE", Message: "The page ignored the text; it may have blocked or replaced the input", Effect: "possible"}
			default:
				return "", &sdk.DomainError{Code: "TARGET_UNAVAILABLE", Message: "Page input outcome unknown", Effect: "possible"}
			}
		}
		return "", sdk.Error("TARGET_UNAVAILABLE", "Page target is no longer unique")
	}
	var reference any
	if element != nil {
		reference = element.Native
	}
	var delivery string
	err := d.run(ctx, map[string]any{"method": "act", "quietMs": sdk.QuietMilliseconds(ctx), "target": native.Target, "bounds": native.Bounds, "element": reference, "action": action}, &delivery)
	if err != nil {
		return "", err
	}
	if delivery != "accessibility" && delivery != "appPost" {
		return "", &sdk.DomainError{Code: "TARGET_UNAVAILABLE", Message: "Application did not confirm the action", Effect: "possible"}
	}
	return delivery, nil
}
func (d *windowsDesktop) Close(ctx context.Context) error {
	if d.bridge != nil {
		return d.bridge.Close(ctx)
	}
	return nil
}

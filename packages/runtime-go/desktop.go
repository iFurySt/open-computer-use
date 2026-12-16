package sdkruntime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type DomainError struct {
	Code, Message, Effect string
}

func (e *DomainError) Error() string { return e.Message }

func Error(code, message string) *DomainError {
	return &DomainError{Code: code, Message: message, Effect: "none"}
}

type Reason struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type Availability struct {
	Status string  `json:"status"`
	Reason *Reason `json:"reason,omitempty"`
}

func Unavailable(code, message string) Availability {
	return Availability{Status: "unavailable", Reason: &Reason{code, message}}
}

type App struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Identity string `json:"identity,omitempty"`
}

type Target struct {
	Key, Name, Identity string
	Native              any
}

type WindowList struct {
	AppSessionID string   `json:"appSessionId"`
	Windows      []Window `json:"windows"`
	Complete     bool     `json:"complete"`
}

type Window struct {
	CoordinationID string `json:"coordinationId,omitempty"`
	ID             string `json:"id"`
	Title          string `json:"title"`
}

type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type SecondaryAction struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type Element struct {
	ID               string            `json:"id"`
	ParentID         string            `json:"parentId,omitempty"`
	Role             string            `json:"role"`
	Name             string            `json:"name"`
	Value            string            `json:"value,omitempty"`
	Actions          []string          `json:"actions"`
	Bounds           *Rect             `json:"bounds,omitempty"`
	SecondaryActions []SecondaryAction `json:"secondaryActions"`
	Native           any               `json:"-"`
}

type Tree struct {
	Reason    *Reason   `json:"reason,omitempty"`
	Status    string    `json:"status"`
	Elements  []Element `json:"elements"`
	Truncated []string  `json:"truncated"`
}

func (t Tree) MarshalJSON() ([]byte, error) {
	if t.Status == "unavailable" {
		return json.Marshal(map[string]any{"status": t.Status, "reason": t.Reason})
	}
	type tree Tree
	return json.Marshal(tree(t))
}

type Image struct {
	MimeType   string `json:"mimeType"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	DataBase64 string `json:"dataBase64"`
}

type Capture struct {
	Status string  `json:"status"`
	Image  *Image  `json:"image,omitempty"`
	Reason *Reason `json:"reason,omitempty"`
}

// InputChannel reports where text and key input for this window actually goes, so callers can plan the
// action instead of falling back after the fact.
type InputChannel struct {
	Kind   string  `json:"kind"`
	Page   string  `json:"page,omitempty"`
	Reason *Reason `json:"reason,omitempty"`
}

// AccessibleInputChannel is the default: the platform accessibility tree plus window messages.
func AccessibleInputChannel() InputChannel { return InputChannel{Kind: "accessibility"} }

// PageInputChannel reports that input is delivered through the browser page (Chrome DevTools Protocol).
func PageInputChannel(page string) InputChannel { return InputChannel{Kind: "page", Page: page} }

// UnavailableInputChannel reports that text and key input cannot be delivered to this window.
func UnavailableInputChannel(code, message string) InputChannel {
	return InputChannel{Kind: "accessibility", Reason: &Reason{Code: code, Message: message}}
}

type Observation struct {
	Window     Window  `json:"window"`
	Tree       Tree    `json:"tree"`
	Screenshot Capture `json:"screenshot"`
	Native     any     `json:"-"`
}

type Snapshot struct {
	ID           string `json:"id"`
	AppSessionID string `json:"appSessionId"`
	App          App    `json:"app"`
	Observation
	InputChannel InputChannel `json:"inputChannel"`
}

type CaptureOptions struct {
	Format       string   `json:"format,omitempty"`
	MaxDimension int      `json:"maxDimension,omitempty"`
	JPEGQuality  *float64 `json:"jpegQuality,omitempty"`
}

type ObserveOptions struct {
	compact           bool
	IncludeAX         *bool           `json:"includeAX,omitempty"`
	Screenshot        *CaptureOptions `json:"screenshot,omitempty"`
	WindowID          string          `json:"windowId,omitempty"`
	WindowPlacement   string          `json:"windowPlacement,omitempty"`
	IncludeScreenshot *bool           `json:"includeScreenshot,omitempty"`
	AppSessionID      string          `json:"appSessionId"`
	Activation        string          `json:"activation"`
	MaxTreeNodes      int             `json:"maxTreeNodes"`
	MaxTreeDepth      int             `json:"maxTreeDepth"`
	TextLimit         any             `json:"textLimit"`
}

func (o ObserveOptions) LimitText(value string, tree *Tree) string {
	limit := 500
	if text, ok := o.TextLimit.(string); ok && text == "max" {
		return value
	}
	if number, ok := o.TextLimit.(float64); ok {
		limit = int(number)
	}
	characters := []rune(value)
	if len(characters) <= limit {
		return value
	}
	if !slices.Contains(tree.Truncated, "text") {
		tree.Truncated = append(tree.Truncated, "text")
	}
	return string(characters[:limit])
}

// PermissionDriver lets a desktop backend report and request OS permissions.
// RequestPermissions receives validated, unique IDs and returns the observed
// state; a declined request is a status, not an error.
type PermissionDriver interface {
	Permissions(context.Context) ([]Permission, error)
	RequestPermissions(context.Context, []string) ([]Permission, error)
}

// InputChannelDriver reports where text and key input for a window actually goes. Drivers that can
// deliver page input (Chromium/Electron over CDP) report it here instead of letting callers discover it
// by attempting input.
type InputChannelDriver interface {
	InputChannel(context.Context, Target, Observation) (InputChannel, error)
}

// WindowDriver lists and observes windows within the current app session.
type WindowDriver interface {
	ListWindows(context.Context, Target, string) ([]Window, error)
}

// Drivers retain platform references inside Native fields, never in the wire identity.
type DesktopDriver interface {
	Capabilities(context.Context) map[string]Availability
	Apps(context.Context) ([]Target, error)
	Observe(context.Context, Target, ObserveOptions) (Observation, error)
	Click(context.Context, Target, Observation, Element) error
	Close(context.Context) error
}

type desktopSnapshot struct {
	Snapshot
	options ObserveOptions
	pages   *controlPages
}

type Desktop struct {
	sharedWindowIDs bool
	configured      bool
	gap             *inputGap
	LifecycleBackend
	driver    DesktopDriver
	apps      map[string]Target
	mu        sync.Mutex
	sessions  map[string]*appSession
	uncertain atomic.Bool
}

func NewDesktop(driver DesktopDriver) *Desktop {
	return &Desktop{driver: driver, apps: map[string]Target{}, sessions: map[string]*appSession{}}
}

func NewID() string {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(id[:])
}

// AppID derives the opaque app ID from the driver's process key, so it survives runtime restarts.
func AppID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:16])
}

// Permissions reports the driver's permissions; drivers without any report none.
func (d *Desktop) Permissions(ctx context.Context) ([]Permission, error) {
	if driver, ok := d.driver.(PermissionDriver); ok {
		return driver.Permissions(ctx)
	}
	return []Permission{}, nil
}

func (d *Desktop) Capabilities(ctx context.Context) map[string]Availability {
	available := d.driver.Capabilities(ctx)
	if available == nil {
		available = map[string]Availability{}
	}
	if _, ok := d.driver.(WindowDriver); ok {
		for _, name := range []string{"windowSelection", "getWindowInventory", "compactAX", "queryControls"} {
			available[name] = available["accessibility"]
		}
	}
	if _, ok := d.driver.(DeliveryDriver); ok {
		available["actionDelivery"] = Availability{Status: "available"}
	}
	return available
}

func (d *Desktop) Close(ctx context.Context) error {
	clear(d.apps)
	d.mu.Lock()
	clear(d.sessions)
	d.mu.Unlock()
	return d.driver.Close(ctx)
}

func (d *Desktop) Call(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if d.uncertain.Load() {
		return nil, Error("CLOSED", "An earlier action has an uncertain outcome; start a new session")
	}
	if err := ctx.Err(); err != nil {
		return nil, Error("CANCELLED", "Request cancelled before execution")
	}
	if d.gap.protects(method, params) {
		if err := d.gap.requireQuiet(ctx); err != nil {
			return nil, err
		}
		ctx = context.WithValue(ctx, gapKey{}, d.gap)
	}
	switch method {
	case "configureTask":
		if d.configured || len(d.sessions) != 0 {
			return nil, Error("INVALID_ARGUMENT", "Configure once before opening application sessions")
		}
		var pending *inputGap
		var options struct {
			LockedUse       bool            `json:"lockedUse"`
			VirtualDisplay  bool            `json:"virtualDisplay"`
			InputGap        json.RawMessage `json:"inputGap"`
			PointerActivity *bool           `json:"pointerActivity"`
		}
		if decodeObject(params, &options) != nil || (options.PointerActivity != nil && !*options.PointerActivity) {
			return nil, Error("INVALID_ARGUMENT", "Invalid task options")
		}
		if options.InputGap != nil {
			var gap struct {
				QuietMs   int  `json:"quietMs"`
				MaxWaitMs *int `json:"maxWaitMs"`
			}
			if decodeObject(options.InputGap, &gap) != nil || gap.QuietMs < 1 || gap.QuietMs > 5000 ||
				gap.MaxWaitMs == nil || *gap.MaxWaitMs < 0 || *gap.MaxWaitMs > 10000 {
				return nil, Error("INVALID_ARGUMENT", "Invalid input gap")
			}
			if support := d.inputGapSupport(ctx); support.Status != "available" {
				return nil, Error(support.Reason.Code, support.Reason.Message)
			}
			pending = &inputGap{d.driver.(InputAgeDriver), time.Duration(gap.QuietMs) * time.Millisecond, time.Duration(*gap.MaxWaitMs) * time.Millisecond}
		}
		if options.PointerActivity != nil {
			return nil, Error("UNSUPPORTED_CAPABILITY", "Pointer activity is only supported on macOS")
		}
		if options.LockedUse || options.VirtualDisplay {
			return nil, Error("UNSUPPORTED_CAPABILITY", "Locked Use and virtual displays are only supported on macOS")
		}
		d.gap, d.configured = pending, true
		return map[string]any{"status": "configured"}, nil
	case "queryControls":
		return d.queryControls(ctx, params)
	case "query":
		return nil, Error("UNSUPPORTED_CAPABILITY", "Direct control lookup is only supported on macOS")
	case "getAppIcon":
		var input struct {
			Identity string `json:"identity"`
		}
		if decodeObject(params, &input) != nil || input.Identity == "" || len([]rune(input.Identity)) > 512 {
			return nil, Error("INVALID_ARGUMENT", "Expected an application identity")
		}
		return d.appIcon(ctx, input.Identity)
	case "listApps":
		if decodeObject(params, &struct{}{}) != nil {
			return nil, Error("INVALID_ARGUMENT", "Expected empty parameters")
		}
		targets, err := d.driver.Apps(ctx)
		if err != nil {
			return nil, err
		}
		apps := make([]App, 0, len(targets))
		present := map[string]bool{}
		for _, target := range targets {
			id := AppID(target.Key)
			d.apps[id] = target
			present[id] = true
			apps = append(apps, App{ID: id, Name: target.Name, Identity: target.Identity})
		}
		for id := range d.apps {
			if !present[id] {
				delete(d.apps, id)
				d.mu.Lock()
				for _, session := range d.sessions {
					if session.App.ID == id {
						clear(session.snapshots)
						session.keyboardTarget = nil
						session.Status = "stopped"
					}
				}
				d.mu.Unlock()
			}
		}
		return apps, nil
	case "requestPermissions":
		driver, ok := d.driver.(PermissionDriver)
		if !ok {
			return nil, Error("UNSUPPORTED_CAPABILITY", "This backend has no permission requests")
		}
		var input struct {
			IDs []string `json:"ids"`
		}
		if decodeObject(params, &input) != nil || len(input.IDs) == 0 {
			return nil, Error("INVALID_ARGUMENT", "Expected permission IDs")
		}
		for i, id := range input.IDs {
			if id == "" || slices.Contains(input.IDs[:i], id) {
				return nil, Error("INVALID_ARGUMENT", "Permission IDs must be unique and non-empty")
			}
		}
		permissions, err := driver.RequestPermissions(ctx, input.IDs)
		if err != nil {
			return nil, err
		}
		return map[string]any{"permissions": permissions}, nil
	case "resolveAppIdentity":
		var input struct {
			Query string `json:"query"`
		}
		if decodeObject(params, &input) != nil || !validAppQuery(input.Query) {
			return nil, Error("INVALID_ARGUMENT", "Expected an application name, ID or path")
		}
		query := strings.TrimSpace(input.Query)
		if driver, ok := d.driver.(PresentationIdentityDriver); ok {
			return driver.ResolvePresentationIdentity(ctx, query)
		}
		launcher, ok := d.driver.(ApplicationDriver)
		if !ok {
			return nil, Error("UNSUPPORTED_CAPABILITY", "Installed application identity resolution is unavailable on this platform")
		}
		return launcher.ResolveAppIdentity(ctx, query)
	case "resolveApp":
		var input resolveAppInput
		if decodeObject(params, &input) != nil || !validAppQuery(input.Query) ||
			(input.ExpectedIdentity != nil && *input.ExpectedIdentity == "") {
			return nil, Error("INVALID_ARGUMENT", "Expected an application name, ID or path and a non-empty expected identity")
		}
		return d.resolveApp(ctx, input)
	case "openAppSession":
		var input struct {
			AppID string `json:"appId"`
		}
		if decodeObject(params, &input) != nil || input.AppID == "" {
			return nil, Error("INVALID_ARGUMENT", "Expected an application ID")
		}
		return d.openAppSession(input.AppID)
	case "listWindows", "getWindowInventory":
		driver, ok := d.driver.(WindowDriver)
		if !ok {
			return nil, Error("UNSUPPORTED_CAPABILITY", "Window listing is unavailable on this platform")
		}
		var input struct {
			AppSessionID string `json:"appSessionId"`
		}
		if decodeObject(params, &input) != nil || input.AppSessionID == "" {
			return nil, Error("INVALID_ARGUMENT", "Expected an application session ID")
		}
		session, ctx, finish, err := d.beginAppRequest(ctx, input.AppSessionID)
		if err != nil {
			return nil, err
		}
		defer finish()
		windows, err := driver.ListWindows(ctx, session.target, session.ID)
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, Error("CANCELLED", "Window listing cancelled")
		}
		if windows == nil {
			windows = []Window{}
		}
		seen := map[string]bool{}
		for _, window := range windows {
			if window.ID == "" || seen[window.ID] {
				return nil, Error("TARGET_UNAVAILABLE", "Window identity is missing or ambiguous")
			}
			seen[window.ID] = true
		}
		if method == "listWindows" {
			if !d.sharedWindowIDs {
				for i := range windows {
					windows[i].CoordinationID = ""
				}
			}
			return windows, nil
		}
		return WindowList{session.ID, windows[:min(len(windows), 100)], len(windows) <= 100}, nil
	case "getAppState", "getAXState":
		options := ObserveOptions{Activation: "never", MaxTreeNodes: 1200, MaxTreeDepth: 64}
		if decodeObject(params, &options) != nil || options.AppSessionID == "" ||
			(options.Activation != "never" && options.Activation != "allow") ||
			options.MaxTreeNodes < 1 || options.MaxTreeDepth < 1 || !validTextLimit(options.TextLimit) {
			return nil, Error("INVALID_ARGUMENT", "Invalid observation parameters")
		}
		if method == "getAXState" {
			if options.WindowID == "" || options.Activation != "never" || options.IncludeScreenshot == nil || *options.IncludeScreenshot ||
				options.IncludeAX != nil && !*options.IncludeAX || options.Screenshot != nil || options.WindowPlacement != "" && options.WindowPlacement != "keep" ||
				options.MaxTreeNodes > 5000 || options.MaxTreeDepth > 256 {
				return nil, Error("INVALID_ARGUMENT", "Expected a bounded read-only window observation")
			}
			options.compact = true
		}
		if options.IncludeAX != nil && !*options.IncludeAX && options.IncludeScreenshot != nil && !*options.IncludeScreenshot {
			return nil, Error("INVALID_ARGUMENT", "At least one observation channel must be requested")
		}
		if options.WindowPlacement != "" && options.WindowPlacement != "keep" || options.Screenshot != nil {
			return nil, Error("UNSUPPORTED_CAPABILITY", "Window placement and screenshot configuration are only supported on macOS")
		}
		if _, ok := d.driver.(WindowDriver); options.WindowID != "" && !ok {
			return nil, Error("UNSUPPORTED_CAPABILITY", "Window selection is unavailable on this platform")
		}
		options.MaxTreeNodes = min(options.MaxTreeNodes, 10000)
		options.MaxTreeDepth = min(options.MaxTreeDepth, 128)
		session, ctx, finish, err := d.beginAppRequest(ctx, options.AppSessionID)
		if err != nil {
			return nil, err
		}
		defer finish()
		snapshot, err := d.observe(ctx, session, options)
		if !d.sharedWindowIDs && method == "getAppState" {
			snapshot.Window.CoordinationID = ""
		}
		return snapshot, err
	case "act", "perform", "actWithDelivery", "performWithDelivery":
		includeDelivery := strings.HasSuffix(method, "WithDelivery")
		method = strings.TrimSuffix(method, "WithDelivery")
		reporter, supported := d.driver.(DeliveryDriver)
		if includeDelivery && !supported {
			return nil, Error("UNSUPPORTED_CAPABILITY", "Delivery reports are unavailable")
		}
		action, err := decodeAction(params)
		if err != nil {
			return nil, err
		}
		if action.Type == "selectText" || action.KeyMethod == "skyKey" {
			return nil, Error("UNSUPPORTED_CAPABILITY", "This action is only supported on macOS")
		}
		engine, fullActions := d.driver.(ActionDriver)
		if !fullActions && (action.Type != "click" || action.ElementID == "" || action.Button != "left" || action.Count != 1) {
			return nil, Error("UNSUPPORTED_CAPABILITY", "This backend supports one semantic left click on an element")
		}
		session, ctx, finish, err := d.beginAppRequest(ctx, action.AppSessionID)
		if err != nil {
			return nil, err
		}
		defer finish()
		snapshot, exists := session.snapshots[action.SnapshotID]
		if !exists && method == "perform" && (action.Type == "typeText" || action.Type == "pressKey") && session.keyboardTarget != nil && session.keyboardTarget.ID == action.SnapshotID {
			snapshot, exists = *session.keyboardTarget, true
		}
		if !exists {
			return nil, Error("STALE_SNAPSHOT", "Snapshot is expired or belongs to another session")
		}
		if snapshot.pages != nil && (snapshot.pages.uniqueID == "" || action.ElementID != snapshot.pages.uniqueID) {
			return nil, Error("STALE_SNAPSHOT", "A complete, unique control query is required")
		}
		if snapshot.options.IncludeScreenshot != nil && !*snapshot.options.IncludeScreenshot && (action.X != nil || action.Type == "drag") {
			return nil, Error("STALE_SNAPSHOT", "Observe with a screenshot before coordinate input")
		}
		var element *Element
		for i := range snapshot.Tree.Elements {
			if snapshot.Tree.Elements[i].ID == action.ElementID {
				element = &snapshot.Tree.Elements[i]
				break
			}
		}
		if action.ElementID != "" && element == nil {
			return nil, Error("STALE_SNAPSHOT", "Element does not belong to this snapshot")
		}
		if element != nil && !slices.Contains(element.Actions, action.Type) {
			return nil, Error("UNSUPPORTED_CAPABILITY", "Element does not support the requested action")
		}
		if action.Type == "performSecondaryAction" && !slices.ContainsFunc(element.SecondaryActions, func(a SecondaryAction) bool { return a.ID == action.ActionID }) {
			return nil, Error("UNSUPPORTED_CAPABILITY", "Element does not expose this secondary action")
		}
		if err := d.gap.requireQuiet(ctx); err != nil {
			return nil, err
		}
		clear(session.snapshots)
		session.keyboardTarget = nil
		var delivery string
		if includeDelivery {
			delivery, err = reporter.ActWithDelivery(ctx, session.target, snapshot.Observation, element, action)
			if err == nil && !slices.Contains([]string{"accessibility", "page", "appPost", "global"}, delivery) {
				err = &DomainError{"PROTOCOL_ERROR", "Driver did not confirm a delivery channel", "possible"}
			}
		} else if fullActions {
			err = engine.Act(ctx, session.target, snapshot.Observation, element, action)
		} else {
			err = d.driver.Click(ctx, session.target, snapshot.Observation, *element)
		}
		if err != nil {
			var domain *DomainError
			if !errors.As(err, &domain) {
				err = &DomainError{"TARGET_UNAVAILABLE", err.Error(), "possible"}
				domain = err.(*DomainError)
			}
			if domain.Effect != "none" {
				d.uncertain.Store(true)
			}
			return nil, err
		}
		receipt := func(result any) any {
			if !includeDelivery {
				return result
			}
			return map[string]any{"appSessionId": session.ID, "delivery": delivery, "result": result}
		}
		if method == "perform" {
			snapshot.pages = nil
			session.keyboardTarget = &snapshot
			return receipt(map[string]string{"status": "completed", "appSessionId": session.ID}), nil
		}
		observation := map[string]any{}
		refresh := snapshot.options
		if _, ok := d.driver.(WindowDriver); ok {
			refresh.WindowID = snapshot.Window.ID
		}
		updated, err := d.observe(ctx, session, refresh)
		if err != nil {
			observation["status"], observation["reason"] = "unavailable", errorReason(err)
		} else {
			if !d.sharedWindowIDs && !includeDelivery {
				updated.Window.CoordinationID = ""
			}
			observation["status"], observation["snapshot"] = "available", updated
		}
		return receipt(map[string]any{"status": "completed", "observation": observation}), nil
	default:
		return nil, Error("UNSUPPORTED_CAPABILITY", "Method is not connected to this desktop backend")
	}
}

func validTextLimit(value any) bool {
	if value == nil {
		return true
	}
	if text, ok := value.(string); ok {
		return text == "max"
	}
	number, ok := value.(float64)
	return ok && number >= 1 && number <= 1e9 && number == float64(int(number))
}

func errorReason(err error) Reason {
	var domain *DomainError
	if errors.As(err, &domain) {
		return Reason{domain.Code, domain.Message}
	}
	if errors.Is(err, context.Canceled) {
		return Reason{"CANCELLED", "Observation cancelled"}
	}
	return Reason{"TARGET_UNAVAILABLE", err.Error()}
}

func (d *Desktop) observe(ctx context.Context, session *appSession, options ObserveOptions) (Snapshot, error) {
	clear(session.snapshots)
	session.keyboardTarget = nil
	if ctx.Err() != nil {
		return Snapshot{}, Error("CANCELLED", "Observation cancelled")
	}
	observation, err := d.driver.Observe(ctx, session.target, options)
	if err != nil {
		return Snapshot{}, err
	}
	if ctx.Err() != nil {
		return Snapshot{}, Error("CANCELLED", "Observation cancelled")
	}
	if _, ok := d.driver.(WindowDriver); ok && (observation.Window.ID == "" || options.WindowID != "" && observation.Window.ID != options.WindowID) {
		return Snapshot{}, Error("TARGET_UNAVAILABLE", "Observation no longer belongs to the requested window")
	}
	id := NewID()
	// Compact frames compare stable tree slots. The enclosing snapshot still gates every action.
	prefix := id + ":"
	if options.compact {
		prefix = ""
	}
	for i := range observation.Tree.Elements {
		element := &observation.Tree.Elements[i]
		element.ID = prefix + element.ID
		if element.ParentID != "" {
			element.ParentID = prefix + element.ParentID
		}
		if element.Actions == nil {
			element.Actions = []string{}
		}
		if element.SecondaryActions == nil {
			element.SecondaryActions = []SecondaryAction{}
		}
	}
	if observation.Tree.Elements == nil {
		observation.Tree.Elements = []Element{}
	}
	if observation.Tree.Truncated == nil {
		observation.Tree.Truncated = []string{}
	}
	if _, ok := d.driver.(WindowDriver); !ok {
		observation.Window.ID = NewID()
	}
	channel := AccessibleInputChannel()
	if driver, ok := d.driver.(InputChannelDriver); ok {
		if reported, err := driver.InputChannel(ctx, session.target, observation); err == nil && reported.Kind != "" {
			channel = reported
		}
	}
	snapshot := Snapshot{ID: id, AppSessionID: session.ID, App: session.App, Observation: observation, InputChannel: channel}
	session.snapshots[id] = desktopSnapshot{Snapshot: snapshot, options: options}
	return snapshot, nil
}

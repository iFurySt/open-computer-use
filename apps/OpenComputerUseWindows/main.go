package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var version = "1.1.7"

var clickMethodValues = []string{"auto", "accessibility", "app_post", "sky_click", "global"}

var keyMethodValues = []string{"auto", "sky_key"}

var pressKeyMethodValues = []string{"auto", "sky_key", "global"}

var windowPlacementValues = []string{"keep", "agent_display", "restore"}

const (
	minimumScreenshotDimension = 24
	minimumScreenshotArea      = 20_000
)

//go:embed runtime.ps1
var windowsRuntimeScript string

const serverInstructions = "Computer Use tools let you interact with Windows apps by performing UI actions.\n\nBegin by calling `get_app_state` every turn you want to use Computer Use to get the latest state before acting. The available tools are list_apps, list_windows, get_app_state, click, hover, perform_secondary_action, scroll, drag, type_text, press_key, select_text, set_value, perform_actions, screenshot, and zoom. The Windows taskbar is the app \"Taskbar\"; other monitors' taskbars are \"Taskbar 2\", \"Taskbar 3\", and so on, left to right. list_windows returns JSON for the selected app's visible windows with their window_id; pass window_id to get_app_state to observe a window other than the app's main one, and later actions act on the window observed last. A window_id can also be passed as app. When the app's window is disabled behind a dialog, get_app_state and actions go to that dialog, even one another process shows for it (a browser's file dialog). Open menus, dropdown lists and other popups of the observed app appear in get_app_state as extra \"Popup window\" sections whose elements accept element actions, and the screenshot shows them where they overlap the window. perform_actions runs several actions in one call, all against the last get_app_state. screenshot shows the whole screen or one monitor, with terminals, password managers, Windows Security and sign-in prompts blacked out, and zoom shows part of it in detail; their coordinates are for looking only. Action tools take return_state=false to leave out the state after acting; element indexes stay current. The first time get_app_state observes an app, the user is asked to allow it for the session, always, or deny it; terminals, password managers, Windows Security and sign-in prompts are always refused. A refusal returns nothing from the app: ask the user instead of retrying.\n\nPrefer element-targeted interactions over coordinate clicks when an index for the targeted element is available. Screenshot-coordinate actions require get_app_state to return a usable image; hidden, minimized, cloaked, off-screen, or degenerate windows may return only the accessibility tree. Windows actions use UI Automation patterns first and fall back to window messages when an app does not expose the needed pattern. The Windows runtime does not auto-launch apps, perform SetFocus, or use UIA text fallback by default, so background-capable actions do not intentionally steal the user's foreground focus. Setting OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1 enables click_method 'global' plus real-pointer scroll/drag fallbacks; real keyboard input additionally requires press_key key_method=global. Physical input may move the system pointer and change foreground focus; leave the environment flag unset to keep every action on UI Automation patterns and window messages. OPEN_COMPUTER_USE_STRICT_BACKGROUND=1 refuses global input, app launch and SetFocus even when their flags are set, and an action that brings the target app to the foreground says so. Auto press_key uses window messages sent to the control that has keyboard focus. Window messages cannot carry modifier keys, so auto press_key carries out ctrl+a, ctrl+c, ctrl+x, ctrl+v and ctrl+z as the editing commands they stand for, says what it did, and refuses other key combinations. Global input verifies the observed process/window, current geometry, foreground and pointer hit target, and refuses delivery if these cannot be confirmed."

type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Annotations map[string]any `json:"annotations,omitempty"`
	InputSchema map[string]any `json:"inputSchema"`
}

type contentItem struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

type toolCallResult struct {
	Content []contentItem `json:"content"`
	IsError bool          `json:"isError"`
}

func textResult(text string, isError bool) toolCallResult {
	return toolCallResult{Content: []contentItem{{Type: "text", Text: text}}, IsError: isError}
}

type appDescriptor struct {
	Name             string `json:"name"`
	BundleIdentifier string `json:"bundleIdentifier,omitempty"`
	PID              int    `json:"pid"`
}

type frame struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func (f frame) renderedLocalFrame() string {
	return fmt.Sprintf("{{x: %.0f, y: %.0f, width: %.0f, height: %.0f}}", f.X, f.Y, f.Width, f.Height)
}

type elementRecord struct {
	Index                int      `json:"index"`
	RuntimeID            []int    `json:"runtimeId,omitempty"`
	AutomationID         string   `json:"automationId,omitempty"`
	Name                 string   `json:"name,omitempty"`
	NameDigest           string   `json:"nameDigest,omitempty"`
	ControlType          string   `json:"controlType,omitempty"`
	LocalizedControlType string   `json:"localizedControlType,omitempty"`
	ClassName            string   `json:"className,omitempty"`
	Value                string   `json:"value,omitempty"`
	NativeWindowHandle   int64    `json:"nativeWindowHandle,omitempty"`
	WindowHandle         int64    `json:"windowHandle,omitempty"`
	Frame                *frame   `json:"frame,omitempty"`
	Actions              []string `json:"actions,omitempty"`
}

type appSnapshot struct {
	WindowHandle        int64           `json:"windowHandle,omitempty"`
	WindowBound         bool            `json:"windowBound,omitempty"`
	ScreenshotOmitted   bool            `json:"-"`
	App                 appDescriptor   `json:"app"`
	WindowTitle         string          `json:"windowTitle,omitempty"`
	WindowBounds        *frame          `json:"windowBounds,omitempty"`
	ScreenshotPNGBase64 string          `json:"screenshotPngBase64,omitempty"`
	TreeLines           []string        `json:"treeLines,omitempty"`
	FocusedSummary      string          `json:"focusedSummary,omitempty"`
	SelectedText        string          `json:"selectedText,omitempty"`
	Elements            []elementRecord `json:"elements,omitempty"`
	// notice is what the action that produced this snapshot actually did, shown once above the snapshot.
	notice string
}

func (s *appSnapshot) renderedText() string {
	if s == nil {
		return ""
	}
	appRef := s.App.BundleIdentifier
	if appRef == "" {
		appRef = s.App.Name
	}
	title := s.WindowTitle
	if strings.TrimSpace(title) == "" {
		title = s.App.Name
	}

	lines := []string{
		fmt.Sprintf("App=%s (pid %d)", appRef, s.App.PID),
		fmt.Sprintf("Window: %q, App: %s.", title, s.App.Name),
	}
	if s.WindowBounds != nil {
		lines = append(lines, fmt.Sprintf("On screen at %.0f,%.0f %.0fx%.0f; element frames and screenshot coordinates are relative to its top-left corner.", s.WindowBounds.X, s.WindowBounds.Y, s.WindowBounds.Width, s.WindowBounds.Height))
	}
	lines = append(lines, s.TreeLines...)
	if s.ScreenshotOmitted {
		lines = append(lines, "", "Screenshot omitted by include_screenshot=false")
	} else if !s.hasUsableScreenshot() {
		lines = append(lines, "", "Screenshot unavailable. Restore a visible, non-minimized, on-screen window before using screenshot-coordinate actions; element_index actions may still work.")
	}
	if strings.TrimSpace(s.SelectedText) != "" {
		lines = append(lines, "", fmt.Sprintf("Selected text: [%s]", s.SelectedText))
	} else if strings.TrimSpace(s.FocusedSummary) != "" {
		lines = append(lines, "", fmt.Sprintf("The focused UI element is %s.", s.FocusedSummary))
	}
	return strings.Join(lines, "\n")
}

func (s *appSnapshot) result() toolCallResult {
	s.sanitizeScreenshot()
	result := toolCallResult{
		Content: []contentItem{{Type: "text", Text: s.renderedText()}},
	}
	if screenshot := s.usableScreenshotPNGBase64(); screenshot != "" {
		result.Content = append(result.Content, contentItem{
			Type:     "image",
			Data:     screenshot,
			MimeType: "image/png",
		})
	}
	return result
}

func (s *appSnapshot) usableScreenshotPNGBase64() string {
	if !s.hasUsableScreenshot() {
		return ""
	}
	return s.ScreenshotPNGBase64
}

func (s *appSnapshot) hasUsableScreenshot() bool {
	return s != nil && isUsableScreenshotFrame(s.WindowBounds) && s.ScreenshotPNGBase64 != ""
}

func (s *appSnapshot) sanitizeScreenshot() {
	if s == nil {
		return
	}
	if !isUsableScreenshotFrame(s.WindowBounds) {
		s.ScreenshotPNGBase64 = ""
		return
	}
	s.ScreenshotPNGBase64 = validateScreenshotPNGBase64(s.ScreenshotPNGBase64)
}

func isUsableScreenshotFrame(bounds *frame) bool {
	if bounds == nil || math.IsNaN(bounds.Width) || math.IsNaN(bounds.Height) || math.IsInf(bounds.Width, 0) || math.IsInf(bounds.Height, 0) {
		return false
	}
	return bounds.Width >= minimumScreenshotDimension &&
		bounds.Height >= minimumScreenshotDimension &&
		bounds.Width*bounds.Height >= minimumScreenshotArea
}

func validateScreenshotPNGBase64(encoded string) string {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return ""
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	configuration, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || configuration.Width < minimumScreenshotDimension || configuration.Height < minimumScreenshotDimension {
		return ""
	}
	if int64(configuration.Width)*int64(configuration.Height) < minimumScreenshotArea {
		return ""
	}
	return encoded
}

type psRequest struct {
	ExpectedPID       int            `json:"expected_pid,omitempty"`
	WindowHandle      int64          `json:"windowHandle,omitempty"`
	WindowID          int64          `json:"window_id,omitempty"`
	KeyMethod         string         `json:"key_method,omitempty"`
	IncludeAX         *bool          `json:"include_ax,omitempty"`
	IncludeScreenshot *bool          `json:"include_screenshot,omitempty"`
	Tool              string         `json:"tool"`
	App               string         `json:"app,omitempty"`
	Element           *elementRecord `json:"element,omitempty"`
	X                 *float64       `json:"x,omitempty"`
	Y                 *float64       `json:"y,omitempty"`
	FromX             *float64       `json:"from_x,omitempty"`
	FromY             *float64       `json:"from_y,omitempty"`
	ToX               *float64       `json:"to_x,omitempty"`
	ToY               *float64       `json:"to_y,omitempty"`
	ClickCount        int            `json:"click_count,omitempty"`
	MouseButton       string         `json:"mouse_button,omitempty"`
	ClickMethod       string         `json:"click_method,omitempty"`
	Action            string         `json:"action,omitempty"`
	Direction         string         `json:"direction,omitempty"`
	Pages             float64        `json:"pages,omitempty"`
	Text              string         `json:"text,omitempty"`
	Key               string         `json:"key,omitempty"`
	Value             string         `json:"value,omitempty"`
	WindowBounds      *frame         `json:"windowBounds,omitempty"`
	TextLimit         any            `json:"text_limit,omitempty"`
	MaxTreeNodes      int            `json:"max_tree_nodes,omitempty"`
	MaxTreeDepth      int            `json:"max_tree_depth,omitempty"`
	SkipObservation   bool           `json:"skip_observation,omitempty"`
	Monitor           int            `json:"monitor,omitempty"`
	Area              *frame         `json:"area,omitempty"`
}

type textLimit struct {
	max   bool
	count int
}

func (limit textLimit) runtimeValue() any {
	if limit.max {
		return "max"
	}
	return limit.count
}

type psResponse struct {
	OK       bool         `json:"ok"`
	Text     string       `json:"text,omitempty"`
	Error    string       `json:"error,omitempty"`
	Snapshot *appSnapshot `json:"snapshot,omitempty"`
	// ObservationError is set when an action was delivered but reading the window afterwards failed.
	ObservationError string `json:"observationError,omitempty"`
	// Notice says what an action actually did when that differs from the tool name (a chord carried out as an
	// edit command, a posted click whose receiver may ignore it).
	Notice string `json:"notice,omitempty"`
	// Image and Capture carry a full-screen screenshot or zoom.
	Image   string       `json:"image,omitempty"`
	Capture *captureInfo `json:"capture,omitempty"`
}

type service struct {
	snapshots map[string]*appSnapshot
	runBridge func(psRequest) (*psResponse, error)
	// skipObservation is set while perform_actions runs a step that is not its last.
	skipObservation bool
	// lastCapture is the screen area and scale of the last screenshot, for zoom.
	lastCapture *captureInfo
	// approvals, when set, asks the user before an app is observed for the first time.
	approvals *appApprovals
}

func newService() *service {
	return &service{snapshots: map[string]*appSnapshot{}, runBridge: runPowerShell}
}

func (s *service) callTool(name string, args map[string]any) toolCallResult {
	if containsString(stateReturningActions, name) {
		returnState, err := optionalBool(args, "return_state")
		if err != nil {
			return textResult(err.Error(), true)
		}
		if returnState != nil && !*returnState {
			delete(args, "return_state")
			return withoutState(s.callTool(name, args))
		}
		delete(args, "return_state")
	}
	switch name {
	case "list_apps":
		return s.listApps()
	case "list_windows":
		app := requiredString(args, "app")
		if app == "" {
			return textResult("Missing required argument: app", true)
		}
		return s.listWindows(app)
	case "get_app_state":
		maxTreeNodes, err := optionalPositiveInt(args, "max_tree_nodes")
		if err != nil {
			return textResult(err.Error(), true)
		}
		maxTreeDepth, err := optionalPositiveInt(args, "max_tree_depth")
		if err != nil {
			return textResult(err.Error(), true)
		}
		textLimit, err := optionalTextLimit(args, "text_limit")
		if err != nil {
			return textResult(err.Error(), true)
		}
		windowPlacement, err := parseWindowPlacement(optionalString(args, "window_placement"))
		if err != nil {
			return textResult(err.Error(), true)
		}
		if windowPlacement != "keep" {
			return textResult("window_placement '"+windowPlacement+"' is not supported on Windows", true)
		}
		includeAX, err := optionalBool(args, "include_ax")
		if err != nil {
			return textResult(err.Error(), true)
		}
		includeScreenshot, err := optionalBool(args, "include_screenshot")
		if err != nil {
			return textResult(err.Error(), true)
		}
		if includeAX != nil && !*includeAX && includeScreenshot != nil && !*includeScreenshot {
			return textResult("At least one of include_ax or include_screenshot must be true", true)
		}
		windowID, err := optionalWindowID(args)
		if err != nil {
			return textResult(err.Error(), true)
		}
		return s.getAppState(requiredString(args, "app"), windowID, textLimit, maxTreeNodes, maxTreeDepth, includeAX, includeScreenshot)
	case "click":
		clickMethod, err := parseClickMethod(optionalString(args, "click_method"))
		if err != nil {
			return textResult(err.Error(), true)
		}
		return s.click(
			requiredString(args, "app"),
			optionalElementIndex(args),
			optionalFloat(args, "x"),
			optionalFloat(args, "y"),
			intValue(optionalFloat(args, "click_count"), 1),
			defaultString(optionalString(args, "mouse_button"), "left"),
			clickMethod,
		)
	case "screenshot":
		monitor, err := optionalMonitor(args)
		if err != nil {
			return textResult(err.Error(), true)
		}
		return s.screenshot(monitor)
	case "zoom":
		return s.zoom(optionalFloat(args, "x"), optionalFloat(args, "y"), optionalFloat(args, "width"), optionalFloat(args, "height"))
	case "perform_actions":
		return s.performActions(requiredString(args, "app"), args["actions"])
	case "hover":
		return s.hover(requiredString(args, "app"), optionalElementIndex(args), optionalFloat(args, "x"), optionalFloat(args, "y"))
	case "perform_secondary_action":
		return s.performSecondaryAction(
			requiredString(args, "app"),
			requiredElementIndex(args),
			requiredString(args, "action"),
		)
	case "scroll":
		return s.scroll(
			requiredString(args, "app"),
			requiredString(args, "direction"),
			requiredElementIndex(args),
			floatValue(optionalFloat(args, "pages"), 1),
		)
	case "drag":
		return s.drag(
			requiredString(args, "app"),
			requiredFloat(args, "from_x"),
			requiredFloat(args, "from_y"),
			requiredFloat(args, "to_x"),
			requiredFloat(args, "to_y"),
		)
	case "type_text":
		keyMethod, err := parseKeyMethod(optionalString(args, "key_method"))
		if err != nil {
			return textResult(err.Error(), true)
		}
		return s.typeText(requiredString(args, "app"), requiredString(args, "text"), keyMethod)
	case "press_key":
		keyMethod, err := parsePressKeyMethod(optionalString(args, "key_method"))
		if err != nil {
			return textResult(err.Error(), true)
		}
		return s.pressKey(requiredString(args, "app"), requiredString(args, "key"), keyMethod)
	case "select_text":
		text, ok := args["text"].(string)
		if _, present := args["text"]; present && !ok {
			return textResult("select_text text must be a string", true)
		}
		return s.selectText(requiredString(args, "app"), requiredElementIndex(args), text)
	case "set_value":
		value, ok := args["value"].(string)
		if !ok {
			return textResult("set_value value must be a string", true)
		}
		return s.setValue(requiredString(args, "app"), requiredElementIndex(args), value)
	default:
		return textResult(fmt.Sprintf("unsupportedTool(%q)", name), true)
	}
}

// stateReturningActions return the app's state after acting; return_state=false leaves it out.
var stateReturningActions = []string{"click", "hover", "perform_secondary_action", "scroll", "drag", "type_text", "press_key", "set_value", "select_text", "perform_actions"}

// withoutState keeps what the action did and drops the tree and screenshot, which stay cached for element indexes.
func withoutState(result toolCallResult) toolCallResult {
	if result.IsError || len(result.Content) == 0 {
		return result
	}
	text := result.Content[0].Text
	if index := strings.Index(text, "\nApp="); index >= 0 {
		text = text[:index]
	} else if strings.HasPrefix(text, "App=") {
		text = ""
	}
	text = strings.TrimSpace(text)
	if text != "" {
		text += "\n"
	}
	text += "Done. The state was observed but not returned (return_state=false); element indexes are current. Run get_app_state to see it."
	return textResult(text, false)
}

func (s *service) listApps() toolCallResult {
	response, err := s.runBridge(psRequest{Tool: "list_apps"})
	if err != nil {
		return textResult(err.Error(), true)
	}
	if !response.OK {
		return textResult(response.Error, true)
	}
	if strings.TrimSpace(response.Text) == "" {
		response.Text = "No running top-level apps are visible to this Windows runtime."
	}
	return textResult(response.Text, false)
}

func (s *service) listWindows(app string) toolCallResult {
	response, err := s.runBridge(psRequest{Tool: "list_windows", App: app})
	if err != nil {
		return textResult(err.Error(), true)
	}
	if !response.OK {
		return textResult(response.Error, true)
	}
	if strings.TrimSpace(response.Text) == "" {
		response.Text = `{"windows":[]}`
	}
	return textResult(response.Text, false)
}

func optionalWindowID(args map[string]any) (int64, error) {
	id, err := optionalPositiveInt(args, "window_id")
	if err != nil {
		return 0, err
	}
	if id == nil {
		return 0, nil
	}
	if *id < 1 || uint64(*id) > math.MaxUint32 {
		return 0, errors.New("window_id must be an integer from 1 to 4294967295")
	}
	return int64(*id), nil
}

func (s *service) getAppState(app string, windowID int64, textLimit *textLimit, maxTreeNodes, maxTreeDepth *int, includeAX, includeScreenshot *bool) toolCallResult {
	if app == "" {
		return textResult("Missing required argument: app", true)
	}
	request := psRequest{Tool: "get_app_state", App: app, WindowID: windowID, IncludeAX: includeAX, IncludeScreenshot: includeScreenshot}
	if textLimit != nil {
		request.TextLimit = textLimit.runtimeValue()
	}
	if maxTreeNodes != nil {
		request.MaxTreeNodes = *maxTreeNodes
	}
	if maxTreeDepth != nil {
		request.MaxTreeDepth = *maxTreeDepth
	}
	snapshot, result := s.refreshSnapshot(app, request)
	if result.IsError {
		return result
	}
	result = snapshot.result()
	if includeAX != nil && !*includeAX {
		result.Content[0].Text += "\nAccessibility omitted; previous element indexes invalidated. Read AX before element-targeted actions."
	}
	return result
}

func (s *service) click(app, elementIndex string, x, y *float64, clickCount int, mouseButton, clickMethod string) toolCallResult {
	if app == "" {
		return textResult("Missing required argument: app", true)
	}
	if elementIndex == "" && (x == nil || y == nil) {
		return textResult("click requires either element_index or x/y", true)
	}
	if clickMethod == "accessibility" && elementIndex == "" {
		return textResult("click_method 'accessibility' requires element_index", true)
	}
	if clickMethod == "sky_click" {
		return textResult("click_method 'sky_click' is not supported on Windows", true)
	}
	if clickMethod == "global" && strictBackgroundEnabled() {
		return textResult(strictBackgroundRefusal("click_method 'global'"), true)
	}
	if clickMethod == "global" && !globalPointerFallbacksEnabled() {
		return textResult("click_method 'global' requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1 because it may move the system pointer and change foreground focus", true)
	}
	snapshot := s.currentSnapshot(app)
	if snapshot == nil {
		return textResult("No app state is available for "+app+". Run get_app_state before action tools.", true)
	}
	if (elementIndex == "" || clickMethod == "app_post" || clickMethod == "global") && !snapshot.hasUsableScreenshot() {
		return screenshotCoordinatesUnavailableResult(app)
	}
	request := psRequest{
		Tool:         "click",
		App:          app,
		X:            x,
		Y:            y,
		ClickCount:   clickCount,
		MouseButton:  mouseButton,
		ClickMethod:  clickMethod,
		WindowBounds: snapshot.WindowBounds,
	}
	if elementIndex != "" {
		record, err := lookupElement(snapshot, elementIndex)
		if err != nil {
			return textResult(err.Error(), true)
		}
		request.Element = record
	}
	return s.actionResult(app, request)
}

func (s *service) hover(app, elementIndex string, x, y *float64) toolCallResult {
	if app == "" {
		return textResult("Missing required argument: app", true)
	}
	if elementIndex == "" && (x == nil || y == nil) {
		return textResult("hover requires either element_index or x/y", true)
	}
	snapshot := s.currentSnapshot(app)
	if snapshot == nil {
		return textResult("No app state is available for "+app+". Run get_app_state before action tools.", true)
	}
	if elementIndex == "" && !snapshot.hasUsableScreenshot() {
		return screenshotCoordinatesUnavailableResult(app)
	}
	request := psRequest{Tool: "hover", App: app, X: x, Y: y, WindowBounds: snapshot.WindowBounds}
	if elementIndex != "" {
		record, err := lookupElement(snapshot, elementIndex)
		if err != nil {
			return textResult(err.Error(), true)
		}
		request.Element = record
	}
	return s.actionResult(app, request)
}

func (s *service) performSecondaryAction(app, elementIndex, action string) toolCallResult {
	if app == "" {
		return textResult("Missing required argument: app", true)
	}
	if elementIndex == "" {
		return textResult("Missing required argument: element_index", true)
	}
	if action == "" {
		return textResult("Missing required argument: action", true)
	}
	snapshot := s.currentSnapshot(app)
	if snapshot == nil {
		return textResult("No app state is available for "+app+". Run get_app_state before action tools.", true)
	}
	record, err := lookupElement(snapshot, elementIndex)
	if err != nil {
		return textResult(err.Error(), true)
	}
	return s.actionResult(app, psRequest{Tool: "perform_secondary_action", App: app, Element: record, Action: action})
}

func (s *service) scroll(app, direction, elementIndex string, pages float64) toolCallResult {
	if app == "" {
		return textResult("Missing required argument: app", true)
	}
	if elementIndex == "" {
		return textResult("Missing required argument: element_index", true)
	}
	normalized := strings.ToLower(direction)
	if normalized != "up" && normalized != "down" && normalized != "left" && normalized != "right" {
		return textResult("Invalid scroll direction: "+direction, true)
	}
	if pages <= 0 {
		return textResult("pages must be > 0", true)
	}
	snapshot := s.currentSnapshot(app)
	if snapshot == nil {
		return textResult("No app state is available for "+app+". Run get_app_state before action tools.", true)
	}
	record, err := lookupElement(snapshot, elementIndex)
	if err != nil {
		return textResult(err.Error(), true)
	}
	return s.actionResult(app, psRequest{Tool: "scroll", App: app, Element: record, Direction: normalized, Pages: pages, WindowBounds: snapshot.WindowBounds})
}

func (s *service) drag(app string, fromX, fromY, toX, toY *float64) toolCallResult {
	if app == "" {
		return textResult("Missing required argument: app", true)
	}
	if fromX == nil {
		return textResult("Missing required argument: from_x", true)
	}
	if fromY == nil {
		return textResult("Missing required argument: from_y", true)
	}
	if toX == nil {
		return textResult("Missing required argument: to_x", true)
	}
	if toY == nil {
		return textResult("Missing required argument: to_y", true)
	}
	snapshot := s.currentSnapshot(app)
	if snapshot == nil {
		return textResult("No app state is available for "+app+". Run get_app_state before action tools.", true)
	}
	if !snapshot.hasUsableScreenshot() {
		return screenshotCoordinatesUnavailableResult(app)
	}
	return s.actionResult(app, psRequest{Tool: "drag", App: app, FromX: fromX, FromY: fromY, ToX: toX, ToY: toY, WindowBounds: snapshot.WindowBounds})
}

func screenshotCoordinatesUnavailableResult(app string) toolCallResult {
	return textResult("No usable screenshot is available for "+app+". Run get_app_state with include_screenshot=true on a visible, non-minimized, on-screen window before using screenshot coordinates.", true)
}

func (s *service) typeText(app, text, keyMethod string) toolCallResult {
	if app == "" {
		return textResult("Missing required argument: app", true)
	}
	if text == "" {
		return textResult("Missing required argument: text", true)
	}
	if keyMethod == "sky_key" {
		return textResult("key_method 'sky_key' is not supported on Windows", true)
	}
	if s.currentSnapshot(app) == nil {
		return textResult("No app state is available for "+app+". Run get_app_state before action tools.", true)
	}
	return s.actionResult(app, psRequest{Tool: "type_text", App: app, Text: text})
}

func (s *service) pressKey(app, key, keyMethod string) toolCallResult {
	if app == "" {
		return textResult("Missing required argument: app", true)
	}
	if key == "" {
		return textResult("Missing required argument: key", true)
	}
	if keyMethod == "sky_key" {
		return textResult("key_method 'sky_key' is not supported on Windows", true)
	}
	if keyMethod == "global" && strictBackgroundEnabled() {
		return textResult(strictBackgroundRefusal("key_method global"), true)
	}
	if keyMethod == "global" && !globalPointerFallbacksEnabled() {
		return textResult("key_method global requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1", true)
	}
	if s.currentSnapshot(app) == nil {
		return textResult("No app state is available for "+app+". Run get_app_state before action tools.", true)
	}
	return s.actionResult(app, psRequest{Tool: "press_key", App: app, Key: key, KeyMethod: keyMethod})
}

func (s *service) setValue(app, elementIndex, value string) toolCallResult {
	if app == "" {
		return textResult("Missing required argument: app", true)
	}
	if elementIndex == "" {
		return textResult("Missing required argument: element_index", true)
	}
	snapshot := s.currentSnapshot(app)
	if snapshot == nil {
		return textResult("No app state is available for "+app+". Run get_app_state before action tools.", true)
	}
	record, err := lookupElement(snapshot, elementIndex)
	if err != nil {
		return textResult(err.Error(), true)
	}
	return s.actionResult(app, psRequest{Tool: "set_value", App: app, Element: record, Value: value})
}

func (s *service) selectText(app, elementIndex, text string) toolCallResult {
	if app == "" {
		return textResult("Missing required argument: app", true)
	}
	if elementIndex == "" {
		return textResult("Missing required argument: element_index", true)
	}
	snapshot := s.currentSnapshot(app)
	if snapshot == nil {
		return textResult("No app state is available for "+app+". Run get_app_state before action tools.", true)
	}
	record, err := lookupElement(snapshot, elementIndex)
	if err != nil {
		return textResult(err.Error(), true)
	}
	return s.actionResult(app, psRequest{Tool: "select_text", App: app, Element: record, Text: text})
}

func (s *service) actionResult(app string, request psRequest) toolCallResult {
	if previous := s.currentSnapshot(app); previous != nil {
		latest := s.snapshots[strconv.Itoa(previous.App.PID)]
		if latest != nil && (previous.WindowBound || latest.WindowBound) &&
			(previous.WindowHandle != latest.WindowHandle || previous.WindowBound != latest.WindowBound) {
			return textResult("The observed window changed. Run get_app_state again.", true)
		}
		request.ExpectedPID = previous.App.PID
		request.WindowHandle = previous.WindowHandle
		if previous.WindowBound {
			request.WindowID = previous.WindowHandle
		}
	}
	request.SkipObservation = s.skipObservation
	snapshot, result := s.refreshSnapshot(app, request)
	if result.IsError || snapshot == nil {
		return result
	}
	result = snapshot.result()
	if snapshot.notice != "" {
		result.Content[0].Text = snapshot.notice + "\n\n" + result.Content[0].Text
		snapshot.notice = ""
	}
	return result
}

func (s *service) currentSnapshot(app string) *appSnapshot {
	return s.snapshots[strings.ToLower(app)]
}

// Without a trustworthy post-operation observation, no alias may retain the old indexes.
func (s *service) invalidateSnapshot(app string) {
	previous := s.currentSnapshot(app)
	for alias, cached := range s.snapshots {
		if alias == strings.ToLower(app) || (previous != nil && (cached == previous || cached.App.PID == previous.App.PID)) {
			delete(s.snapshots, alias)
		}
	}
}

func (s *service) refreshSnapshot(app string, request psRequest) (*appSnapshot, toolCallResult) {
	response, err := s.runBridge(request)
	if err != nil {
		s.invalidateSnapshot(app)
		message := err.Error()
		if request.Tool != "get_app_state" {
			message += "\nThe action outcome is unknown; it may already have been delivered. Run get_app_state before retrying."
		}
		return nil, textResult(message, true)
	}
	if response == nil {
		s.invalidateSnapshot(app)
		return nil, textResult("Windows runtime did not return a response. Run get_app_state before retrying.", true)
	}
	if !response.OK {
		s.invalidateSnapshot(app)
		return nil, textResult(response.Error, true)
	}
	if response.ObservationError != "" {
		s.invalidateSnapshot(app)
		if request.Tool == "get_app_state" {
			return nil, textResult(response.ObservationError, true)
		}
		delivered := "The " + request.Tool + " action was delivered"
		if response.Notice != "" {
			delivered = response.Notice + "\n" + delivered
		}
		return nil, textResult(delivered+", but reading "+app+" afterwards failed: "+response.ObservationError+"\nRun get_app_state before the next action instead of repeating this one.", false)
	}
	if request.SkipObservation && response.Snapshot == nil {
		if response.Notice != "" {
			return nil, textResult(response.Notice, false)
		}
		return nil, textResult("delivered.", false)
	}
	if response.Snapshot == nil {
		s.invalidateSnapshot(app)
		return nil, textResult("Windows runtime did not return an app snapshot. Run get_app_state before retrying.", true)
	}
	if request.IncludeScreenshot != nil && !*request.IncludeScreenshot {
		response.Snapshot.ScreenshotPNGBase64 = ""
		response.Snapshot.ScreenshotOmitted = true
	}
	if request.IncludeAX != nil && !*request.IncludeAX {
		// A screenshot cannot validate AX indexes, even if the window title matches.
		// Invalidate every alias of the prior observation, including PID queries.
		previous := s.currentSnapshot(app)
		for alias, cached := range s.snapshots {
			if cached == previous || cached.App.PID == response.Snapshot.App.PID ||
				(previous != nil && cached.App.PID == previous.App.PID) {
				delete(s.snapshots, alias)
			}
		}
		response.Snapshot.Elements = nil
		response.Snapshot.TreeLines = nil
		response.Snapshot.FocusedSummary = ""
		response.Snapshot.SelectedText = ""
	}
	if s.approvals != nil {
		// Before anything is cached or returned: a refused app leaves no observation behind.
		if refusal := s.approvals.check(response.Snapshot.App.Name, response.Snapshot.WindowTitle); refusal != "" {
			s.invalidateSnapshot(app)
			return nil, textResult(refusal, true)
		}
	}
	response.Snapshot.sanitizeScreenshot()
	response.Snapshot.notice = response.Notice
	s.rememberSnapshot(app, response.Snapshot)
	return response.Snapshot, toolCallResult{}
}

func (s *service) rememberSnapshot(query string, snapshot *appSnapshot) {
	keys := []string{query, snapshot.App.Name, snapshot.App.BundleIdentifier, strconv.Itoa(snapshot.App.PID)}
	for _, key := range keys {
		key = strings.ToLower(strings.TrimSpace(key))
		if key != "" {
			s.snapshots[key] = snapshot
		}
	}
}

func lookupElement(snapshot *appSnapshot, elementIndex string) (*elementRecord, error) {
	index, err := strconv.Atoi(elementIndex)
	if err != nil {
		return nil, fmt.Errorf("unknown element_index %q", elementIndex)
	}
	for _, record := range snapshot.Elements {
		if record.Index == index {
			copy := record
			return &copy, nil
		}
	}
	return nil, fmt.Errorf("unknown element_index %q", elementIndex)
}

func runPowerShell(request psRequest) (*psResponse, error) {
	if runtime.GOOS != "windows" {
		return nil, errors.New("Windows Computer Use runtime requires powershell.exe on Windows")
	}

	tempDir, err := os.MkdirTemp("", "open-computer-use-windows-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tempDir)

	scriptPath := filepath.Join(tempDir, "runtime.ps1")
	operationPath := filepath.Join(tempDir, "operation.json")
	if err := os.WriteFile(scriptPath, []byte(windowsRuntimeScript), 0o600); err != nil {
		return nil, err
	}
	operationData, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(operationPath, operationData, 0o600); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath, operationPath)
	hideConsoleWindow(cmd)
	output, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		if request.Tool != "list_apps" && request.Tool != "get_app_state" {
			return nil, errors.New("Windows runtime timed out after 30s; the " + request.Tool + " action may already have been delivered. Run get_app_state before retrying it.")
		}
		return nil, errors.New("Windows runtime timed out after 30s")
	}
	if err != nil {
		text := strings.TrimSpace(string(output))
		if text == "" {
			text = err.Error()
		}
		return nil, fmt.Errorf("Windows runtime failed: %s", text)
	}

	var response psResponse
	if err := json.Unmarshal(output, &response); err != nil {
		return nil, fmt.Errorf("Windows runtime returned invalid JSON: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return &response, nil
}

func requiredString(args map[string]any, key string) string {
	value, _ := args[key].(string)
	return strings.TrimSpace(value)
}

func optionalString(args map[string]any, key string) string {
	value, _ := args[key].(string)
	return value
}

func optionalBool(args map[string]any, key string) (*bool, error) {
	value, exists := args[key]
	if !exists {
		return nil, nil
	}
	boolean, ok := value.(bool)
	if !ok {
		return nil, fmt.Errorf("%s must be a boolean", key)
	}
	return &boolean, nil
}

func requiredElementIndex(args map[string]any) string {
	return strings.TrimSpace(optionalElementIndex(args))
}

func optionalElementIndex(args map[string]any) string {
	return elementIndexString(args["element_index"])
}

func elementIndexString(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case json.Number:
		if integer, err := value.Int64(); err == nil {
			return strconv.FormatInt(integer, 10)
		}
		if float, err := value.Float64(); err == nil {
			return integerElementIndexFloat(float)
		}
	case float64:
		return integerElementIndexFloat(value)
	case int:
		return strconv.Itoa(value)
	case int64:
		return strconv.FormatInt(value, 10)
	}
	return ""
}

func integerElementIndexFloat(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) || math.Trunc(value) != value {
		return ""
	}
	return strconv.FormatInt(int64(value), 10)
}

func requiredFloat(args map[string]any, key string) *float64 {
	return optionalFloat(args, key)
}

func optionalFloat(args map[string]any, key string) *float64 {
	switch value := args[key].(type) {
	case float64:
		return &value
	case int:
		float := float64(value)
		return &float
	case json.Number:
		float, err := value.Float64()
		if err == nil {
			return &float
		}
	}
	return nil
}

func optionalTextLimit(args map[string]any, key string) (*textLimit, error) {
	value, ok := args[key]
	if !ok {
		return nil, nil
	}
	return textLimitFromValue(value, key)
}

func textLimitFromValue(value any, key string) (*textLimit, error) {
	if stringValue, ok := value.(string); ok {
		if strings.EqualFold(stringValue, "max") {
			return &textLimit{max: true}, nil
		}
		return nil, fmt.Errorf("%s must be a positive integer or max", key)
	}
	integer, err := positiveIntFromValue(value, key)
	if err != nil {
		return nil, fmt.Errorf("%s must be a positive integer or max", key)
	}
	return &textLimit{count: *integer}, nil
}

func optionalPositiveInt(args map[string]any, key string) (*int, error) {
	value, ok := args[key]
	if !ok {
		return nil, nil
	}
	return positiveIntFromValue(value, key)
}

func positiveIntFromValue(value any, key string) (*int, error) {
	switch typed := value.(type) {
	case int:
		return positiveIntFromInt64(int64(typed), key)
	case float64:
		if !isWholeNumber(typed) {
			return nil, fmt.Errorf("%s must be a positive integer", key)
		}
		return positiveIntFromFloat64(typed, key)
	case json.Number:
		integer, err := typed.Int64()
		if err != nil {
			return nil, fmt.Errorf("%s must be a positive integer", key)
		}
		return positiveIntFromInt64(integer, key)
	default:
		return nil, fmt.Errorf("%s must be a positive integer", key)
	}
}

func positiveIntFromFloat64(value float64, key string) (*int, error) {
	if !isWholeNumber(value) || value <= 0 || value > float64(maxInt()) {
		return nil, fmt.Errorf("%s must be a positive integer", key)
	}
	integer := int(value)
	return &integer, nil
}

func positiveIntFromInt64(value int64, key string) (*int, error) {
	if value <= 0 || value > int64(maxInt()) {
		return nil, fmt.Errorf("%s must be a positive integer", key)
	}
	integer := int(value)
	return &integer, nil
}

func isWholeNumber(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && math.Trunc(value) == value
}

func maxInt() int {
	return int(^uint(0) >> 1)
}

func intValue(value *float64, fallback int) int {
	if value == nil {
		return fallback
	}
	return int(*value)
}

func floatValue(value *float64, fallback float64) float64 {
	if value == nil {
		return fallback
	}
	return *value
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func parseWindowPlacement(value string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "" {
		return "keep", nil
	}
	for _, candidate := range windowPlacementValues {
		if normalized == candidate {
			return normalized, nil
		}
	}
	return "", fmt.Errorf("Invalid window_placement %q. Expected one of: %s", value, strings.Join(windowPlacementValues, ", "))
}

func parseKeyMethod(value string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "" {
		return "auto", nil
	}
	for _, candidate := range keyMethodValues {
		if normalized == candidate {
			return normalized, nil
		}
	}
	return "", fmt.Errorf("Invalid key_method %q. Expected one of: %s", value, strings.Join(keyMethodValues, ", "))
}

func parseClickMethod(value string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "" {
		return "auto", nil
	}
	for _, candidate := range clickMethodValues {
		if normalized == candidate {
			return normalized, nil
		}
	}
	return "", fmt.Errorf("Invalid click_method %q. Expected one of: %s", value, strings.Join(clickMethodValues, ", "))
}

func parsePressKeyMethod(value string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "global" {
		return normalized, nil
	}
	method, err := parseKeyMethod(value)
	if err != nil {
		return "", fmt.Errorf("Invalid key_method %q. Expected one of: auto, sky_key, global", value)
	}
	return method, nil
}

// OPEN_COMPUTER_USE_STRICT_BACKGROUND=1 (as on macOS) overrides every switch that allows physical input, app
// launch or focus changes, so a host can rule them out whatever else is set.
func strictBackgroundEnabled() bool { return envFlagEnabled("OPEN_COMPUTER_USE_STRICT_BACKGROUND") }

func strictBackgroundRefusal(what string) string {
	return what + " is refused: OPEN_COMPUTER_USE_STRICT_BACKGROUND=1 rules out input that may move the system pointer or change foreground focus; nothing was sent"
}

func globalPointerFallbacksEnabled() bool {
	if strictBackgroundEnabled() {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func toolDefinitions() []toolDefinition {
	tools := baseToolDefinitions()
	for _, tool := range tools {
		if containsString(stateReturningActions, tool.Name) {
			tool.InputSchema["properties"].(map[string]any)["return_state"] = map[string]any{"type": "boolean", "default": true, "description": "Return the app's state after acting. False returns only what was done; the state is still observed, so element indexes stay current."}
		}
	}
	return tools
}

func baseToolDefinitions() []toolDefinition {
	return []toolDefinition{
		{
			Name:        "click",
			Description: "Click an element by index or pixel coordinates from screenshot. This tool is part of plugin `Computer Use`.",
			Annotations: defaultAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"app":           stringProperty("App name or bundle identifier"),
				"element_index": stringProperty("Element index to click"),
				"x":             numberProperty("X coordinate in screenshot pixel coordinates"),
				"y":             numberProperty("Y coordinate in screenshot pixel coordinates"),
				"click_count":   integerProperty("Number of clicks. Defaults to 1"),
				"mouse_button":  enumStringProperty("Mouse button to click. Defaults to left.", []string{"left", "right", "middle"}),
				"click_method":  enumStringProperty("Click implementation: auto (default), accessibility, app_post, sky_click, or global. Accessibility requires element_index. Windows supports app_post through HWND messages; sky_click is macOS-only, and global requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1 because it moves the real system pointer.", clickMethodValues),
			}, []string{"app"}),
		},
		{
			Name:        "drag",
			Description: "Drag from one point to another using pixel coordinates. This tool is part of plugin `Computer Use`.",
			Annotations: defaultAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"app":    stringProperty("App name or bundle identifier"),
				"from_x": numberProperty("Start X coordinate"),
				"from_y": numberProperty("Start Y coordinate"),
				"to_x":   numberProperty("End X coordinate"),
				"to_y":   numberProperty("End Y coordinate"),
			}, []string{"app", "from_x", "from_y", "to_x", "to_y"}),
		},
		{
			Name:        "get_app_state",
			Description: "Get the state of an already running app's key window. By default returns a screenshot and accessibility tree; include_ax/include_screenshot can opt out of either collection. This must be called once per assistant turn before interacting with the app. This tool is part of plugin `Computer Use`.",
			Annotations: readOnlyAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"include_ax":         map[string]any{"type": "boolean", "default": true, "description": "Include accessibility tree, focus and selection. False skips AX collection and invalidates prior element indexes; coordinate actions remain available."},
				"include_screenshot": map[string]any{"type": "boolean", "default": true, "description": "Capture and return a screenshot. False skips capture and PNG encoding."},
				"app":                stringProperty("App name or bundle identifier"),
				"text_limit":         textLimitProperty("Maximum text characters to return. Use \"max\" for full text. Defaults to 500."),
				"max_tree_nodes":     positiveIntegerProperty("Maximum accessibility tree nodes to render. Defaults to 1200."),
				"max_tree_depth":     positiveIntegerProperty("Maximum accessibility tree depth to render. Defaults to 64."),
				"window_id":          positiveIntegerProperty("A window_id from list_windows: observe that window of the app instead of its main window. Later actions on the app act on the window observed last."),
			}, []string{"app"}),
		},
		{
			Name:        "hover",
			Description: "Move the mouse over an element by index or pixel coordinates from screenshot, to reveal tooltips or hover menus, and return the state after a short wait. By default the movement is posted as window messages and the real pointer does not move; the result names the window that received it. With OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1 the real pointer moves. This tool is part of plugin `Computer Use`.",
			Annotations: defaultAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"app":           stringProperty("App name or bundle identifier"),
				"element_index": stringProperty("Element index to hover over"),
				"x":             numberProperty("X coordinate in screenshot pixel coordinates"),
				"y":             numberProperty("Y coordinate in screenshot pixel coordinates"),
			}, []string{"app"}),
		},
		{
			Name:        "list_apps",
			Description: "List the apps on this computer. Returns the set of apps that are currently running, as well as any that have been used in the last 14 days, including details on usage frequency. This tool is part of plugin `Computer Use`.",
			Annotations: readOnlyAnnotations(),
			InputSchema: objectSchema(map[string]any{}, nil),
		},
		{
			Name:        "list_windows",
			Description: "List an app's visible windows as JSON with their window_id, kind, title and bounds. Use a window_id with get_app_state to observe a specific window. This tool is part of plugin `Computer Use`.",
			Annotations: readOnlyAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"app": stringProperty("App name, window title or PID whose windows to list"),
			}, []string{"app"}),
		},
		{
			Name:        "perform_actions",
			Description: "Run several actions on one app in order in a single call. Each step is an object with tool (click, hover, type_text, press_key, set_value, select_text, scroll, drag, perform_secondary_action or wait) and that tool's arguments without app; wait takes ms (at most 5000). element_index values and screenshot coordinates refer to the get_app_state observed before this call, so an element that appears during the batch (a menu opened by an earlier step) cannot be targeted: end the batch there and observe again. The first failing step stops the batch; steps before it were delivered. Returns what each step did and the state after the last step. This tool is part of plugin `Computer Use`.",
			Annotations: defaultAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"app": stringProperty("App name or bundle identifier"),
				"actions": map[string]any{
					"type":        "array",
					"minItems":    1,
					"maxItems":    maxBatchSteps,
					"description": "Steps to run in order",
					"items": map[string]any{
						"type":       "object",
						"properties": map[string]any{"tool": enumStringProperty("Action to run", batchStepTools)},
						"required":   []string{"tool"},
					},
				},
			}, []string{"app", "actions"}),
		},
		{
			Name:        "perform_secondary_action",
			Description: "Invoke a secondary accessibility action exposed by an element. This tool is part of plugin `Computer Use`.",
			Annotations: defaultAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"app":           stringProperty("App name or bundle identifier"),
				"element_index": stringProperty("Element identifier"),
				"action":        stringProperty("Secondary accessibility action name"),
			}, []string{"app", "element_index", "action"}),
		},
		{
			Name:        "press_key",
			Description: "Press a key or key-combination on the keyboard, including modifier and navigation keys.\n  - This supports xdotool's `key` syntax.\n  - Examples: \"a\", \"Return\", \"Tab\", \"super+c\", \"Up\", \"KP_0\" (for the numpad 0). This tool is part of plugin `Computer Use`.",
			Annotations: defaultAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"app":        stringProperty("App name or bundle identifier"),
				"key":        stringProperty("Key or key-combination to press"),
				"key_method": enumStringProperty("Keyboard delivery: auto (default window messages to the focused control; ctrl+a, ctrl+c, ctrl+x, ctrl+v and ctrl+z run as editing commands, other key combinations need global), global (real keys, requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1), or macOS-only sky_key (unsupported on Windows).", pressKeyMethodValues),
			}, []string{"app", "key"}),
		},
		{
			Name:        "screenshot",
			Description: "Capture the whole screen, or one monitor, as it currently looks: every app, the taskbar and the desktop. Terminals, password managers, Windows Security and sign-in prompts are blacked out. Large captures are scaled down; the text gives the scale and the monitor layout. The image is for looking only: click, drag and hover take coordinates from a get_app_state screenshot. This tool is part of plugin `Computer Use`.",
			Annotations: readOnlyAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"monitor": integerProperty("0 (default) for all monitors, or a monitor number: 1 is the primary, the others follow left to right"),
			}, nil),
		},
		{
			Name:        "zoom",
			Description: "Show part of the last screenshot in detail, captured again at full resolution (small areas are enlarged). x, y, width and height are pixels in the last screenshot's image. This tool is part of plugin `Computer Use`.",
			Annotations: readOnlyAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"x":      numberProperty("Left edge in the last screenshot's image"),
				"y":      numberProperty("Top edge in the last screenshot's image"),
				"width":  numberProperty("Width in the last screenshot's image"),
				"height": numberProperty("Height in the last screenshot's image"),
			}, []string{"x", "y", "width", "height"}),
		},
		{
			Name:        "scroll",
			Description: "Scroll an element in a direction by a number of pages. This tool is part of plugin `Computer Use`.",
			Annotations: defaultAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"app":           stringProperty("App name or bundle identifier"),
				"direction":     stringProperty("Scroll direction: up, down, left, or right"),
				"element_index": stringProperty("Element identifier"),
				"pages":         numberProperty("Number of pages to scroll. Fractional values are supported. Defaults to 1"),
			}, []string{"app", "element_index", "direction"}),
		},
		{
			Name:        "select_text",
			Description: "Select text inside a text element, by its first exact match, or all of it when text is omitted, without moving keyboard focus. type_text and press_key act on the field that has keyboard focus, so typing replaces this selection only in that field. This tool is part of plugin `Computer Use`.",
			Annotations: defaultAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"app":           stringProperty("App name or bundle identifier"),
				"element_index": stringProperty("Element identifier of the text field or document"),
				"text":          stringProperty("Exact, case-sensitive text to select. Omit to select all text."),
			}, []string{"app", "element_index"}),
		},
		{
			Name:        "set_value",
			Description: "Set the value of a settable accessibility element and verify the actual value. Text is compared exactly, including whitespace; an empty string clears it. Unverified writes return an error. This tool is part of plugin `Computer Use`.",
			Annotations: defaultAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"app":           stringProperty("App name or bundle identifier"),
				"element_index": stringProperty("Element identifier"),
				"value":         stringProperty("Value to assign"),
			}, []string{"app", "element_index", "value"}),
		},
		{
			Name:        "type_text",
			Description: "Type literal text using keyboard input. This tool is part of plugin `Computer Use`.",
			Annotations: defaultAnnotations(),
			InputSchema: objectSchema(map[string]any{
				"app":        stringProperty("App name or bundle identifier"),
				"text":       stringProperty("Literal text to type"),
				"key_method": enumStringProperty("Keyboard delivery: auto (default) or sky_key. sky_key is the macOS SkyLight background-window path and is not supported on Windows.", keyMethodValues),
			}, []string{"app", "text"}),
		},
	}
}

func objectSchema(properties map[string]any, required []string) map[string]any {
	schema := map[string]any{
		"type":                 "object",
		"properties":           properties,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func defaultAnnotations() map[string]any {
	return map[string]any{"destructiveHint": false, "openWorldHint": false}
}

func readOnlyAnnotations() map[string]any {
	return map[string]any{"destructiveHint": false, "idempotentHint": true, "openWorldHint": false, "readOnlyHint": true}
}

func stringProperty(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func enumStringProperty(description string, values []string) map[string]any {
	property := stringProperty(description)
	property["enum"] = values
	return property
}

func numberProperty(description string) map[string]any {
	return map[string]any{"type": "number", "description": description}
}

func integerProperty(description string) map[string]any {
	return map[string]any{"type": "integer", "description": description}
}

func positiveIntegerProperty(description string) map[string]any {
	return map[string]any{"type": "integer", "minimum": 1, "description": description}
}

func textLimitProperty(description string) map[string]any {
	return map[string]any{
		"anyOf": []any{
			map[string]any{"type": "integer", "minimum": 1},
			map[string]any{"type": "string", "enum": []string{"max"}},
		},
		"description": description,
	}
}

func main() {
	if err := runCLI(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runCLI(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stdout, helpText(""))
		return nil
	}

	switch args[0] {
	case "-h", "--help", "help":
		topic := ""
		if len(args) > 1 {
			topic = args[1]
		}
		fmt.Fprint(stdout, helpText(topic))
		return nil
	case "-v", "--version", "version":
		fmt.Fprintln(stdout, version)
		return nil
	case "mcp":
		return runMCP(os.Stdin, stdout)
	case "doctor":
		if len(args) > 1 && args[1] == "--json" {
			return errors.New("doctor --json permission diagnostics are only supported on macOS")
		}
		fmt.Fprintln(stdout, "Windows runtime: UI Automation and Win32 window-message bridge are available when this process runs in the signed-in desktop session.")
		return nil
	case "list-apps":
		result := newService().callTool("list_apps", map[string]any{})
		if result.IsError {
			return errors.New(result.Content[0].Text)
		}
		fmt.Fprintln(stdout, result.Content[0].Text)
		return nil
	case "snapshot":
		snapshotArgs, observation, err := parseSnapshotObservationArgs(args[1:])
		if err != nil {
			return err
		}
		app, textLimit, maxTreeNodes, maxTreeDepth, err := parseSnapshotArgs(snapshotArgs)
		if err != nil {
			return err
		}
		toolArgs := observation
		toolArgs["app"] = app
		if textLimit != nil {
			toolArgs["text_limit"] = textLimit.runtimeValue()
		}
		if maxTreeNodes != nil {
			toolArgs["max_tree_nodes"] = *maxTreeNodes
		}
		if maxTreeDepth != nil {
			toolArgs["max_tree_depth"] = *maxTreeDepth
		}
		result := newCLIService().callTool("get_app_state", toolArgs)
		if result.IsError {
			return errors.New(result.Content[0].Text)
		}
		fmt.Fprintln(stdout, result.Content[0].Text)
		return nil
	case "call":
		output, hasError, err := runCallCommand(args[1:], newCLIService())
		if err != nil {
			return err
		}
		encoded, err := json.MarshalIndent(output, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, string(encoded))
		if hasError {
			return errors.New("tool call returned isError=true")
		}
		return nil
	default:
		return fmt.Errorf("unknown command: %s\n\n%s", args[0], helpText(""))
	}
}

func parseSnapshotObservationArgs(args []string) ([]string, map[string]any, error) {
	remaining := []string{}
	options := map[string]any{}
	for index := 0; index < len(args); index++ {
		option := args[index]
		if option != "--include-ax" && option != "--include-screenshot" {
			remaining = append(remaining, option)
			continue
		}
		index++
		if index >= len(args) {
			return nil, nil, fmt.Errorf("%s requires true or false", option)
		}
		var value bool
		switch strings.ToLower(args[index]) {
		case "true":
			value = true
		case "false":
			value = false
		default:
			return nil, nil, fmt.Errorf("%s requires true or false", option)
		}
		key := strings.ReplaceAll(strings.TrimPrefix(option, "--"), "-", "_")
		options[key] = value
	}
	if options["include_ax"] == false && options["include_screenshot"] == false {
		return nil, nil, errors.New("At least one of include_ax or include_screenshot must be true")
	}
	return remaining, options, nil
}

func parseSnapshotArgs(args []string) (string, *textLimit, *int, *int, error) {
	var app string
	var textLimit *textLimit
	var maxTreeNodes *int
	var maxTreeDepth *int
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch arg {
		case "--text-limit":
			index++
			if index >= len(args) {
				return "", nil, nil, nil, errors.New("--text-limit requires a positive integer or max value")
			}
			value, err := parseTextLimitOption(args[index], "--text-limit")
			if err != nil {
				return "", nil, nil, nil, err
			}
			textLimit = value
		case "--max-tree-nodes":
			index++
			if index >= len(args) {
				return "", nil, nil, nil, errors.New("--max-tree-nodes requires a positive integer value")
			}
			value, err := parsePositiveIntegerOption(args[index], "--max-tree-nodes")
			if err != nil {
				return "", nil, nil, nil, err
			}
			maxTreeNodes = &value
		case "--max-tree-depth":
			index++
			if index >= len(args) {
				return "", nil, nil, nil, errors.New("--max-tree-depth requires a positive integer value")
			}
			value, err := parsePositiveIntegerOption(args[index], "--max-tree-depth")
			if err != nil {
				return "", nil, nil, nil, err
			}
			maxTreeDepth = &value
		default:
			if strings.HasPrefix(arg, "-") {
				return "", nil, nil, nil, fmt.Errorf("unknown snapshot option: %s", arg)
			}
			if app != "" {
				return "", nil, nil, nil, errors.New("snapshot accepts exactly one app name, process name, window title, or pid")
			}
			app = arg
		}
	}
	if app == "" {
		return "", nil, nil, nil, errors.New("snapshot requires an app name, process name, window title, or pid")
	}
	return app, textLimit, maxTreeNodes, maxTreeDepth, nil
}

func parseTextLimitOption(value, option string) (*textLimit, error) {
	if strings.EqualFold(value, "max") {
		return &textLimit{max: true}, nil
	}
	integer, err := strconv.Atoi(value)
	if err != nil || integer <= 0 {
		return nil, fmt.Errorf("%s must be a positive integer or max", option)
	}
	return &textLimit{count: integer}, nil
}

func parsePositiveIntegerOption(value, option string) (int, error) {
	integer, err := strconv.Atoi(value)
	if err != nil || integer <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", option)
	}
	return integer, nil
}

func runCallCommand(args []string, svc *service) (any, bool, error) {
	if len(args) == 0 {
		return nil, false, errors.New("call requires a tool name or --calls/--calls-file")
	}

	var toolName, argsJSON, argsFile, callsJSON, callsFile string
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch arg {
		case "--args":
			index++
			if index >= len(args) {
				return nil, false, errors.New("--args requires a value")
			}
			argsJSON = args[index]
		case "--args-file":
			index++
			if index >= len(args) {
				return nil, false, errors.New("--args-file requires a value")
			}
			argsFile = args[index]
		case "--calls":
			index++
			if index >= len(args) {
				return nil, false, errors.New("--calls requires a value")
			}
			callsJSON = args[index]
		case "--calls-file":
			index++
			if index >= len(args) {
				return nil, false, errors.New("--calls-file requires a value")
			}
			callsFile = args[index]
		default:
			if strings.HasPrefix(arg, "-") {
				return nil, false, fmt.Errorf("unknown call option: %s", arg)
			}
			if toolName != "" {
				return nil, false, errors.New("call accepts at most one tool name")
			}
			toolName = arg
		}
	}

	if callsJSON != "" || callsFile != "" {
		if toolName != "" || argsJSON != "" || argsFile != "" {
			return nil, false, errors.New("call sequence does not accept a tool name, --args, or --args-file")
		}
		calls, err := readCallSequence(callsJSON, callsFile)
		if err != nil {
			return nil, false, err
		}
		var outputs []map[string]any
		hasError := false
		for _, call := range calls {
			result := svc.callTool(call.Tool, call.Args)
			outputs = append(outputs, map[string]any{"tool": call.Tool, "result": result})
			if result.IsError {
				hasError = true
				break
			}
		}
		return outputs, hasError, nil
	}

	if toolName == "" {
		return nil, false, errors.New("call requires a tool name or --calls/--calls-file")
	}
	arguments, err := readArguments(argsJSON, argsFile)
	if err != nil {
		return nil, false, err
	}
	result := svc.callTool(toolName, arguments)
	return result, result.IsError, nil
}

type callSpec struct {
	Tool string
	Args map[string]any
}

func readArguments(inline, file string) (map[string]any, error) {
	if inline != "" && file != "" {
		return nil, errors.New("Use either inline JSON or a JSON file, not both")
	}
	if inline == "" && file == "" {
		return map[string]any{}, nil
	}
	source, err := readJSONSource(inline, file)
	if err != nil {
		return nil, err
	}
	var args map[string]any
	decoder := json.NewDecoder(strings.NewReader(source))
	decoder.UseNumber()
	if err := decoder.Decode(&args); err != nil {
		return nil, fmt.Errorf("Invalid JSON input: %w", err)
	}
	if args == nil {
		return nil, errors.New("--args must be a JSON object")
	}
	return args, nil
}

func readCallSequence(inline, file string) ([]callSpec, error) {
	if inline != "" && file != "" {
		return nil, errors.New("Use either --calls or --calls-file, not both")
	}
	source, err := readJSONSource(inline, file)
	if err != nil {
		return nil, err
	}
	var raw []map[string]any
	decoder := json.NewDecoder(strings.NewReader(source))
	decoder.UseNumber()
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("Invalid JSON input: %w", err)
	}
	calls := make([]callSpec, 0, len(raw))
	for index, item := range raw {
		name, _ := item["tool"].(string)
		if name == "" {
			name, _ = item["name"].(string)
		}
		if name == "" {
			return nil, fmt.Errorf("call sequence item #%d requires a non-empty tool", index+1)
		}
		args, _ := item["args"].(map[string]any)
		if args == nil {
			args, _ = item["arguments"].(map[string]any)
		}
		if args == nil {
			args = map[string]any{}
		}
		calls = append(calls, callSpec{Tool: name, Args: args})
	}
	return calls, nil
}

func readJSONSource(inline, file string) (string, error) {
	if inline != "" {
		return inline, nil
	}
	if file == "" {
		return "", errors.New("JSON input is required")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func runMCP(stdin io.Reader, stdout io.Writer) error {
	svc := newService()
	if runtime.GOOS == "windows" && !envFlagEnabled("OPEN_COMPUTER_USE_WINDOWS_ONESHOT_RUNTIME") {
		bridge := &prewarmedBridge{start: startBridgeProcess}
		defer bridge.close()
		svc.runBridge = bridge.call
	}
	return runMCPWithService(stdin, stdout, svc, approvalsFilePath())
}

func runMCPWithService(stdin io.Reader, stdout io.Writer, svc *service, approvalsPath string) error {
	return serveMCP(stdin, stdout, func(client *mcpClient) func(map[string]any) map[string]any {
		if appApprovalsEnabled() {
			svc.approvals = newAppApprovals(approvalsPath)
			svc.approvals.prompt = func(message string, schema map[string]any) (map[string]any, error) {
				return client.request("elicitation/create", map[string]any{"message": message, "requestedSchema": schema}, approvalPromptTimeout)
			}
		}
		return func(request map[string]any) map[string]any { return handleMCPRequest(request, svc) }
	})
}

// newCLIService is the service behind the call and snapshot commands: approvals come only from the file.
func newCLIService() *service {
	svc := newService()
	if appApprovalsEnabled() {
		svc.approvals = newAppApprovals(approvalsFilePath())
	}
	return svc
}

func handleMCPRequest(request map[string]any, svc *service) map[string]any {
	// Notifications never execute request methods or produce a response.
	if _, hasID := request["id"]; !hasID {
		return nil
	}
	id := request["id"]
	method, _ := request["method"].(string)
	params, _ := request["params"].(map[string]any)
	switch method {
	case "initialize":
		protocolVersion := negotiatedProtocolVersion(params)
		if svc.approvals != nil {
			svc.approvals.ask = nil
			if protocolVersion != "2025-03-26" && clientShowsForms(params) {
				svc.approvals.ask = svc.approvals.prompt
			}
		}
		return jsonRPCResult(id, map[string]any{
			"protocolVersion": protocolVersion,
			"serverInfo": map[string]any{
				"name":    "open-computer-use",
				"version": version,
			},
			"capabilities": map[string]any{"tools": map[string]any{"listChanged": false}},
			"instructions": serverInstructions,
		})
	case "notifications/initialized", "notifications/turn-ended":
		return nil
	case "ping":
		return jsonRPCResult(id, map[string]any{})
	case "tools/list":
		return jsonRPCResult(id, map[string]any{"tools": toolDefinitions()})
	case "tools/call":
		name, _ := params["name"].(string)
		arguments, _ := params["arguments"].(map[string]any)
		if arguments == nil {
			arguments = map[string]any{}
		}
		return jsonRPCResult(id, svc.callTool(name, arguments))
	default:
		if method == "" {
			return nil
		}
		return jsonRPCError(id, -32601, "Method not found: "+method)
	}
}

func jsonRPCResult(id any, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
}

func jsonRPCError(id any, code int, message string) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": message},
	}
}

func helpText(command string) string {
	switch command {
	case "mcp":
		return "Usage:\n  open-computer-use.exe mcp\n\nStart the stdio MCP server.\n"
	case "call":
		return "Usage:\n  open-computer-use.exe call <tool> [--args '<json-object>']\n  open-computer-use.exe call --calls '<json-array>'\n\nThe JSON array form keeps all calls in one process so element_index state can be reused.\n"
	case "snapshot":
		return "Usage:\n  open-computer-use.exe snapshot [--include-ax true|false] [--include-screenshot true|false] [--text-limit <positive-int|max>] [--max-tree-nodes <positive-int>] [--max-tree-depth <positive-int>] <app>\n\nPrint the current Windows UI Automation snapshot for the target app.\n"
	default:
		return `Open Computer Use for Windows

Usage:
  open-computer-use.exe [command] [options]

Commands:
  mcp                  Start the stdio MCP server.
  doctor               Print Windows runtime notes.
  list-apps            Print running apps with top-level windows.
  snapshot <app>       Print the current UI Automation snapshot for an app.
  call <tool>           Call one tool, or run a JSON array of tool calls.
  help [command]       Show general or command-specific help.
  version              Print the CLI version.

Notes:
  The Windows runtime uses UI Automation first, then Win32 window messages for
  fallback input. Run it in the signed-in desktop session, not as a service.
`
	}
}

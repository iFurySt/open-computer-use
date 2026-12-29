package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestToolDefinitionCount(t *testing.T) {
	if got := len(toolDefinitions()); got != 9 {
		t.Fatalf("toolDefinitions() count = %d, want 9", got)
	}
}

func TestActionReadBackEnabled(t *testing.T) {
	for _, value := range []string{"", "1", "true", "yes", "on", "unexpected"} {
		t.Setenv("OPEN_COMPUTER_USE_ACTION_READ_BACK", value)
		if !actionReadBackEnabled() {
			t.Errorf("read-back should be enabled for %q", value)
		}
	}
	for _, value := range []string{"0", "false", "no", "off", " OFF ", "False"} {
		t.Setenv("OPEN_COMPUTER_USE_ACTION_READ_BACK", value)
		if actionReadBackEnabled() {
			t.Errorf("read-back should be disabled for %q", value)
		}
	}
}

// runtimeFake answers a service's runtime requests with response, parsed as JSON, and keeps the last request as JSON
// at requestPath: the front end's behavior without a live AT-SPI desktop.
type runtimeFake struct {
	requestPath string
	response    string
}

func fakeRuntime(t *testing.T, s *service, response string) *runtimeFake {
	t.Helper()
	fake := &runtimeFake{requestPath: filepath.Join(t.TempDir(), "request.json"), response: response}
	s.run = func(request linuxRequest) (*linuxResponse, error) {
		data, err := json.Marshal(request)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(fake.requestPath, data, 0o600); err != nil {
			return nil, err
		}
		var parsed linuxResponse
		if err := json.Unmarshal([]byte(fake.response), &parsed); err != nil {
			return nil, fmt.Errorf("Linux runtime returned invalid JSON: %w", err)
		}
		return &parsed, nil
	}
	return fake
}

func TestActionWithoutReadBackPreservesObservedSnapshot(t *testing.T) {
	t.Setenv("OPEN_COMPUTER_USE_ACTION_READ_BACK", "0")
	s := newService()
	requestPath := fakeRuntime(t, s, `{"ok":true}`).requestPath
	observed := &appSnapshot{App: appDescriptor{Name: "Editor", PID: 42}, Elements: []elementRecord{{Index: 7}}}
	s.rememberSnapshot("Editor", observed)
	result := s.pressKey("Editor", "Return", "auto")
	if result.IsError || len(result.Content) != 1 || result.Content[0].Text != "ok" {
		t.Fatalf("action result = %#v", result)
	}
	for _, alias := range []string{"Editor", "42"} {
		if s.currentSnapshot(alias) != observed {
			t.Fatalf("action replaced the observed snapshot for %s", alias)
		}
	}
	data, err := os.ReadFile(requestPath)
	if err != nil {
		t.Fatal(err)
	}
	var request linuxRequest
	if err := json.Unmarshal(data, &request); err != nil {
		t.Fatal(err)
	}
	if !request.SkipReadBack || request.Tool != "press_key" || request.Key != "Return" {
		t.Fatalf("bridge request = %#v", request)
	}
}

func TestActionReadBackStillRefreshesSnapshotByDefault(t *testing.T) {
	t.Setenv("OPEN_COMPUTER_USE_ACTION_READ_BACK", "")
	s := newService()
	requestPath := fakeRuntime(t, s, `{"ok":true,"snapshot":{"app":{"name":"Editor","pid":42},"treeLines":["updated"],"screenshotPngBase64":"aW1hZ2U="}}`).requestPath
	s.rememberSnapshot("Editor", &appSnapshot{App: appDescriptor{Name: "Editor", PID: 42}})
	result := s.pressKey("Editor", "Return", "auto")
	if result.IsError || len(result.Content) != 2 || result.Content[1].Type != "image" {
		t.Fatalf("default action result = %#v", result)
	}
	if got := s.currentSnapshot("Editor").TreeLines; len(got) != 1 || got[0] != "updated" {
		t.Fatalf("snapshot was not refreshed: %#v", got)
	}
	data, err := os.ReadFile(requestPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "skip_read_back") {
		t.Fatalf("default action unexpectedly requested no read-back: %s", data)
	}
}

func TestReadBackFlagDoesNotSuppressExplicitObservation(t *testing.T) {
	t.Setenv("OPEN_COMPUTER_USE_ACTION_READ_BACK", "0")
	s := newService()
	fakeRuntime(t, s, `{"ok":true,"snapshot":{"app":{"name":"Editor","pid":42}}}`)
	_, result := s.refreshSnapshot("Editor", linuxRequest{Tool: "get_app_state", App: "Editor"})
	if result.IsError || s.currentSnapshot("Editor") == nil {
		t.Fatalf("explicit observation failed: %#v", result)
	}
}

func TestActionWithoutReadBackPropagatesBridgeErrors(t *testing.T) {
	for _, response := range []string{`{"ok":false,"error":"input failed"}`, `not json`} {
		t.Run(response, func(t *testing.T) {
			t.Setenv("OPEN_COMPUTER_USE_ACTION_READ_BACK", "0")
			s := newService()
			fakeRuntime(t, s, response)
			if result := s.actionResult("Editor", linuxRequest{Tool: "press_key"}); !result.IsError {
				t.Fatalf("bridge failure reported as success: %#v", result)
			}
		})
	}
}

func TestSelectiveObservationRequestAndDefaultCompatibility(t *testing.T) {
	for _, flags := range []map[string]any{{}, {"include_ax": false}, {"include_screenshot": false}, {"include_ax": true, "include_screenshot": true}} {
		t.Run(fmt.Sprint(flags), func(t *testing.T) {
			s := newService()
			path := fakeRuntime(t, s, `{"ok":true,"snapshot":{"app":{"name":"Editor","pid":42}}}`).requestPath
			args := map[string]any{"app": "Editor"}
			for key, value := range flags {
				args[key] = value
			}
			if result := s.callTool("get_app_state", args); result.IsError {
				t.Fatalf("observation failed: %#v", result)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var request map[string]any
			if err := json.Unmarshal(data, &request); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"include_ax", "include_screenshot"} {
				want, present := flags[key]
				got, sent := request[key]
				if present != sent || got != want {
					t.Fatalf("%s serialized as %#v (%v), want %#v (%v)", key, got, sent, want, present)
				}
			}
		})
	}
}

// Why there is no picture is not part of the tree, so a read without the tree still says it.
func TestScreenshotNoteSurvivesAReadWithoutTheTree(t *testing.T) {
	const note = "Screenshot unavailable: other windows cover this one"
	for _, c := range []struct {
		flags map[string]any
		want  bool
	}{{map[string]any{}, true}, {map[string]any{"include_ax": false}, true}, {map[string]any{"include_screenshot": false}, false}} {
		s := newService()
		fakeRuntime(t, s, `{"ok":true,"snapshot":{"app":{"name":"Editor","pid":42},"treeLines":["0 frame Editor"],"screenshotNote":"other windows cover this one"}}`)
		c.flags["app"] = "Editor"
		result := s.callTool("get_app_state", c.flags)
		if result.IsError || len(result.Content) != 1 || strings.Contains(result.Content[0].Text, note) != c.want {
			t.Errorf("%v: %#v", c.flags, result)
		}
	}
}

func TestSelectiveObservationRejectsInvalidOptions(t *testing.T) {
	for _, args := range []map[string]any{
		{"app": "Editor", "include_ax": "false"},
		{"app": "Editor", "include_screenshot": nil},
		{"app": "Editor", "include_ax": false, "include_screenshot": false},
	} {
		if result := newService().callTool("get_app_state", args); !result.IsError {
			t.Fatalf("invalid options accepted: %#v", args)
		}
	}
}

func TestSelectiveObservationSchemaKeepsFullDefaults(t *testing.T) {
	tool := findToolDefinition(t, "get_app_state")
	properties := tool.InputSchema["properties"].(map[string]any)
	for _, name := range []string{"include_ax", "include_screenshot"} {
		property := properties[name].(map[string]any)
		if property["type"] != "boolean" || property["default"] != true {
			t.Fatalf("%s schema = %#v", name, property)
		}
	}
	if required := tool.InputSchema["required"].([]string); len(required) != 1 || required[0] != "app" {
		t.Fatalf("observation options should be optional: %#v", required)
	}
}

func TestScreenshotOnlyInvalidatesIndexesAcrossWindowAndProcessChanges(t *testing.T) {
	for _, pid := range []int{42, 43} {
		t.Run(strconv.Itoa(pid), func(t *testing.T) {
			s := newService()
			fake := fakeRuntime(t, s, fmt.Sprintf(`{"ok":true,"snapshot":{"app":{"name":"Editor","pid":%d},"windowTitle":"New Window","windowBounds":{"width":300,"height":200},"screenshotPngBase64":"cG5n"}}`, pid))
			path := fake.requestPath
			old := &appSnapshot{App: appDescriptor{Name: "Editor", PID: 42}, WindowTitle: "Old Window", Elements: []elementRecord{{Index: 7}}}
			s.rememberSnapshot("old-window-query", old)
			s.snapshots["editor"] = old
			other := &appSnapshot{App: appDescriptor{Name: "Other", PID: 99}}
			s.rememberSnapshot("Other", other)
			result := s.callTool("get_app_state", map[string]any{"app": "Editor", "include_ax": false})
			if result.IsError || len(result.Content) != 2 || !strings.Contains(result.Content[0].Text, "indexes invalidated") {
				t.Fatalf("screenshot-only result = %#v", result)
			}
			if s.currentSnapshot("old-window-query") != nil || s.currentSnapshot("Other") != other {
				t.Fatal("old alias retained or unrelated app modified")
			}
			if pid != 42 && s.currentSnapshot("42") != nil {
				t.Fatal("old PID alias retained across process change")
			}
			if _, err := lookupElement(s.currentSnapshot("Editor"), "7"); err == nil {
				t.Fatal("stale index remains usable")
			}
			if result := s.setValue("Editor", "7", "bad"); !result.IsError {
				t.Fatal("stale element action accepted")
			}
			x, y := 10.0, 20.0
			if result := s.click("Editor", "", &x, &y, 1, "left", "auto"); result.IsError {
				t.Fatalf("coordinate action unavailable: %#v", result)
			}
			data, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(data), `"tool":"click"`) {
				t.Fatalf("coordinate click not sent: %s, %v", data, err)
			}
			fake.response = fmt.Sprintf(`{"ok":true,"snapshot":{"app":{"name":"Editor","pid":%d},"elements":[{"index":8}]}}`, pid)
			if result := s.callTool("get_app_state", map[string]any{"app": "Editor"}); result.IsError {
				t.Fatalf("AX refresh failed: %#v", result)
			}
			if _, err := lookupElement(s.currentSnapshot("Editor"), "8"); err != nil {
				t.Fatal("explicit AX did not restore indexes")
			}
		})
	}
}

func TestScreenshotOnlyInvalidatesOlderAliasesWhenProcessChanges(t *testing.T) {
	s := newService()
	fakeRuntime(t, s, `{"ok":true,"snapshot":{"app":{"name":"Editor","pid":43},"windowBounds":{"width":300,"height":200},"screenshotPngBase64":"cG5n"}}`)
	older := &appSnapshot{App: appDescriptor{Name: "Editor", PID: 42}, Elements: []elementRecord{{Index: 6}}}
	s.rememberSnapshot("older-query", older)
	s.rememberSnapshot("Editor", &appSnapshot{App: appDescriptor{Name: "Editor", PID: 42}, Elements: []elementRecord{{Index: 7}}})
	unrelated := &appSnapshot{App: appDescriptor{Name: "Other", PID: 99}}
	s.rememberSnapshot("Other", unrelated)
	result := s.callTool("get_app_state", map[string]any{"app": "Editor", "include_ax": false})
	if result.IsError {
		t.Fatalf("screenshot-only observation failed: %#v", result)
	}
	for _, alias := range []string{"older-query", "42"} {
		if s.currentSnapshot(alias) != nil {
			t.Fatalf("stale AX alias %q survived process replacement", alias)
		}
	}
	if s.currentSnapshot("Other") != unrelated {
		t.Fatal("unrelated app observation invalidated")
	}
}

func TestClickMethodSchemaAndParser(t *testing.T) {
	tool := findToolDefinition(t, "click")
	properties := tool.InputSchema["properties"].(map[string]any)
	method := properties["click_method"].(map[string]any)
	values := method["enum"].([]string)
	if strings.Join(values, ",") != "auto,accessibility,app_post,sky_click,global" {
		t.Fatalf("click_method enum = %#v", values)
	}

	for input, want := range map[string]string{
		"":              "auto",
		" AUTO ":        "auto",
		"Accessibility": "accessibility",
		"app_post":      "app_post",
		"SKY_CLICK":     "sky_click",
		"GLOBAL":        "global",
	} {
		got, err := parseClickMethod(input)
		if err != nil {
			t.Fatalf("parseClickMethod(%q): %v", input, err)
		}
		if got != want {
			t.Fatalf("parseClickMethod(%q) = %q, want %q", input, got, want)
		}
	}

	for _, input := range []string{"physical", "targeted"} {
		if _, err := parseClickMethod(input); err == nil || !strings.Contains(err.Error(), "Expected one of: auto, accessibility, app_post, sky_click, global") {
			t.Fatalf("parseClickMethod(%s) error = %v", input, err)
		}
	}
}

func TestLinuxClickMethodSafetyAndPlatformSupport(t *testing.T) {
	x, y := 10.0, 20.0
	service := newService()

	result := service.click("Text Editor", "", &x, &y, 1, "left", "app_post")
	if !result.IsError || result.Content[0].Text != "click_method 'app_post' is not supported on Linux" {
		t.Fatalf("app_post click result = %#v", result)
	}

	result = service.click("Text Editor", "", &x, &y, 1, "left", "sky_click")
	if !result.IsError || result.Content[0].Text != "click_method 'sky_click' is not supported on Linux" {
		t.Fatalf("sky_click result = %#v", result)
	}

	t.Setenv("OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS", "")
	result = service.click("Text Editor", "", &x, &y, 1, "left", "global")
	if !result.IsError || !strings.Contains(result.Content[0].Text, "requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1") {
		t.Fatalf("unauthorized global click result = %#v", result)
	}

	t.Setenv("OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS", "yes")
	if !globalPointerFallbacksEnabled() {
		t.Fatal("global pointer authorization should accept yes")
	}
}

func TestGetAppStateSchemaIncludesTextLimit(t *testing.T) {
	tool := findToolDefinition(t, "get_app_state")
	properties := tool.InputSchema["properties"].(map[string]any)
	if _, ok := properties["show_full_text"]; ok {
		t.Fatal("get_app_state schema should not expose show_full_text")
	}
	textLimit := properties["text_limit"].(map[string]any)
	anyOf := textLimit["anyOf"].([]any)
	integerLimit := anyOf[0].(map[string]any)
	if got := integerLimit["type"]; got != "integer" {
		t.Fatalf("text_limit integer type = %v, want integer", got)
	}
	if got := integerLimit["minimum"]; got != 1 {
		t.Fatalf("text_limit integer minimum = %v, want 1", got)
	}
	maxLimit := anyOf[1].(map[string]any)
	if got := maxLimit["type"]; got != "string" {
		t.Fatalf("text_limit max type = %v, want string", got)
	}
	enum := maxLimit["enum"].([]string)
	if len(enum) != 1 || enum[0] != "max" {
		t.Fatalf("text_limit enum = %#v, want [max]", enum)
	}
	maxTreeNodes := properties["max_tree_nodes"].(map[string]any)
	if got := maxTreeNodes["type"]; got != "integer" {
		t.Fatalf("max_tree_nodes type = %v, want integer", got)
	}
	if got := maxTreeNodes["minimum"]; got != 1 {
		t.Fatalf("max_tree_nodes minimum = %v, want 1", got)
	}
	maxTreeDepth := properties["max_tree_depth"].(map[string]any)
	if got := maxTreeDepth["type"]; got != "integer" {
		t.Fatalf("max_tree_depth type = %v, want integer", got)
	}
	if got := maxTreeDepth["minimum"]; got != 1 {
		t.Fatalf("max_tree_depth minimum = %v, want 1", got)
	}
	required := tool.InputSchema["required"].([]string)
	if len(required) != 1 || required[0] != "app" {
		t.Fatalf("required = %#v, want [app]", required)
	}
}

func TestParseSnapshotArgsSupportsTextLimit(t *testing.T) {
	app, textLimit, maxTreeNodes, maxTreeDepth, err := parseSnapshotArgs([]string{"--text-limit", "1000", "Text Editor"})
	if err != nil {
		t.Fatal(err)
	}
	if app != "Text Editor" || textLimit == nil || textLimit.runtimeValue() != 1000 || maxTreeNodes != nil || maxTreeDepth != nil {
		t.Fatalf("parseSnapshotArgs = (%q, %#v, %v, %v), want (Text Editor, 1000, nil, nil)", app, textLimit, maxTreeNodes, maxTreeDepth)
	}

	app, textLimit, maxTreeNodes, maxTreeDepth, err = parseSnapshotArgs([]string{"Text Editor", "--text-limit", "max"})
	if err != nil {
		t.Fatal(err)
	}
	if app != "Text Editor" || textLimit == nil || textLimit.runtimeValue() != "max" || maxTreeNodes != nil || maxTreeDepth != nil {
		t.Fatalf("parseSnapshotArgs max = (%q, %#v, %v, %v), want (Text Editor, max, nil, nil)", app, textLimit, maxTreeNodes, maxTreeDepth)
	}

	app, textLimit, maxTreeNodes, maxTreeDepth, err = parseSnapshotArgs([]string{"Text Editor"})
	if err != nil {
		t.Fatal(err)
	}
	if app != "Text Editor" || textLimit != nil || maxTreeNodes != nil || maxTreeDepth != nil {
		t.Fatalf("parseSnapshotArgs default = (%q, %#v, %v, %v), want (Text Editor, nil, nil, nil)", app, textLimit, maxTreeNodes, maxTreeDepth)
	}

	app, textLimit, maxTreeNodes, maxTreeDepth, err = parseSnapshotArgs([]string{"--max-tree-nodes", "3000", "--max-tree-depth", "96", "Text Editor"})
	if err != nil {
		t.Fatal(err)
	}
	if app != "Text Editor" || textLimit != nil || maxTreeNodes == nil || *maxTreeNodes != 3000 || maxTreeDepth == nil || *maxTreeDepth != 96 {
		t.Fatalf("parseSnapshotArgs custom tree budget = (%q, %#v, %v, %v), want (Text Editor, nil, 3000, 96)", app, textLimit, maxTreeNodes, maxTreeDepth)
	}
}

func TestParseSnapshotArgsRejectsInvalidTextLimit(t *testing.T) {
	for _, value := range []string{"0", "-1", "1.5", "full"} {
		if _, _, _, _, err := parseSnapshotArgs([]string{"--text-limit", value, "Text Editor"}); err == nil || err.Error() != "--text-limit must be a positive integer or max" {
			t.Fatalf("invalid text_limit %q error = %v", value, err)
		}
	}
	if _, _, _, _, err := parseSnapshotArgs([]string{"--text-limit"}); err == nil || err.Error() != "--text-limit requires a positive integer or max value" {
		t.Fatalf("missing text_limit error = %v", err)
	}
	if _, _, _, _, err := parseSnapshotArgs([]string{"--show-full-text", "Text Editor"}); err == nil || err.Error() != "unknown snapshot option: --show-full-text" {
		t.Fatalf("old show_full_text flag error = %v", err)
	}
}

func TestParseSnapshotArgsRejectsInvalidTreeBudget(t *testing.T) {
	if _, _, _, _, err := parseSnapshotArgs([]string{"--max-tree-nodes", "0", "Text Editor"}); err == nil || err.Error() != "--max-tree-nodes must be a positive integer" {
		t.Fatalf("invalid max_tree_nodes error = %v", err)
	}
	if _, _, _, _, err := parseSnapshotArgs([]string{"--max-tree-depth", "1.5", "Text Editor"}); err == nil || err.Error() != "--max-tree-depth must be a positive integer" {
		t.Fatalf("invalid max_tree_depth error = %v", err)
	}
	if _, _, _, _, err := parseSnapshotArgs([]string{"--max-tree-nodes"}); err == nil || err.Error() != "--max-tree-nodes requires a positive integer value" {
		t.Fatalf("missing max_tree_nodes error = %v", err)
	}
}

func TestCallSequenceStopsAfterFirstToolError(t *testing.T) {
	output, hasError, err := runCallCommand([]string{
		"--calls",
		`[{"tool":"not_a_tool"},{"tool":"list_apps"}]`,
	}, newService())
	if err != nil {
		t.Fatal(err)
	}
	if !hasError {
		t.Fatal("expected hasError")
	}
	items, ok := output.([]map[string]any)
	if !ok {
		t.Fatalf("output type = %T", output)
	}
	if len(items) != 1 {
		t.Fatalf("sequence output count = %d, want 1", len(items))
	}
}

func TestReadArgumentsAcceptsJSONObject(t *testing.T) {
	args, err := readArguments(`{"app":"Text Editor","pages":2}`, "")
	if err != nil {
		t.Fatal(err)
	}
	if args["app"] != "Text Editor" {
		t.Fatalf("app = %v", args["app"])
	}
	if args["pages"].(json.Number).String() != "2" {
		t.Fatalf("pages = %v", args["pages"])
	}
}

func TestElementIndexAcceptsStringAndJSONNumber(t *testing.T) {
	args, err := readArguments(`{"app":"Text Editor","element_index":0}`, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := optionalElementIndex(args); got != "0" {
		t.Fatalf("numeric element_index = %q, want 0", got)
	}
	if got := optionalElementIndex(map[string]any{"element_index": "14"}); got != "14" {
		t.Fatalf("string element_index = %q, want 14", got)
	}
	if got := optionalElementIndex(map[string]any{"element_index": json.Number("1.5")}); got != "" {
		t.Fatalf("fractional element_index = %q, want empty", got)
	}
}

func TestMCPInitializeResponseContainsToolsCapability(t *testing.T) {
	request := map[string]any{
		"jsonrpc": "2.0",
		"id":      float64(1),
		"method":  "initialize",
		"params":  map[string]any{},
	}
	response := handleMCPRequest(request, newService())
	result, ok := response["result"].(map[string]any)
	if !ok {
		t.Fatalf("missing result: %#v", response)
	}
	capabilities := result["capabilities"].(map[string]any)
	if _, ok := capabilities["tools"]; !ok {
		t.Fatalf("missing tools capability: %#v", capabilities)
	}
}

func TestCLIHelpMentionsLinuxRuntime(t *testing.T) {
	var out bytes.Buffer
	if err := runCLI([]string{"--help"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Open Computer Use for Linux") {
		t.Fatalf("help text did not mention Linux runtime:\n%s", out.String())
	}
}

func TestLinuxRuntimeDocumentsFallbackBoundary(t *testing.T) {
	if !strings.Contains(serverInstructions, "not a universal Wayland background input model") {
		t.Fatal("MCP instructions must document the Linux background-input boundary")
	}
}

func TestLinuxRuntimeTextLimitSupportsMaxMode(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want int
	}{{nil, 500}, {"max", -1}, {"MAX", -1}, {120, 120}, {0, 500}, {-3, 500}, {float64(80), 80}, {2.5, 500}, {"12", 500}} {
		if got := snapshotTextLimit(tc.in); got != tc.want {
			t.Errorf("snapshotTextLimit(%#v) = %d, want %d", tc.in, got, tc.want)
		}
	}
	if got := limitText("abcdef", 3); got != "abc..." {
		t.Errorf("limitText cut = %q, want an ellipsis after the limit", got)
	}
	if got := limitText("abcdef", -1); got != "abcdef" {
		t.Errorf("limitText max = %q, want the whole string", got)
	}
}

func TestLinuxRuntimeTreeBudgetDefaultsMatchMacOS(t *testing.T) {
	if defaultMaxTreeNodes != 1200 || defaultMaxTreeDepth != 64 || defaultTextLimit != 500 {
		t.Fatalf("defaults = %d nodes, %d levels, %d characters; want 1200, 64, 500", defaultMaxTreeNodes, defaultMaxTreeDepth, defaultTextLimit)
	}
}

func TestSnapshotKeepsControlsFirstAndPrintsInDocumentOrder(t *testing.T) {
	window := &frame{Width: 800, Height: 600}
	label := &axNode{atspiRole: "label", title: "Name", frame: &frame{X: 10, Y: 10, Width: 60, Height: 20}}
	button := &axNode{atspiRole: "push button", title: "Save", frame: &frame{X: 10, Y: 40, Width: 80, Height: 24}}
	panel := &axNode{atspiRole: "panel", frame: &frame{Width: 400, Height: 100}, children: []*axNode{label, button}}
	row := &axNode{atspiRole: "list item", title: "Row", frame: &frame{X: 0, Y: 200, Width: 400, Height: 20}}
	list := &axNode{atspiRole: "list", frame: &frame{Y: 200, Width: 400, Height: 200}, children: []*axNode{row}}
	entry := &axNode{atspiRole: "entry", title: "Search", frame: &frame{X: 500, Y: 10, Width: 200, Height: 24}}
	root := &axNode{atspiRole: "frame", title: "Main", frame: &frame{Width: 800, Height: 600}, children: []*axNode{panel, list, entry}}

	picks, truncated := prioritizedNodes(root, 4, 64, scanLimit(4), window)
	var got []string
	for _, pick := range picks {
		got = append(got, pick.node.atspiRole)
	}
	// The window, then the entry (a control), the panel (a node), and the button (a control under it) before the
	// list (a collection) and the label; printed in document order.
	if strings.Join(got, ",") != "frame,panel,push button,entry" || !truncated {
		t.Fatalf("picks = %v (truncated %v)", got, truncated)
	}
	_, lines := renderTree(picks, atspiRef{}, "GTK")
	if lines[0] != "\t0 frame Main Frame: {x: 0, y: 0, width: 800, height: 600}" || lines[2] != "\t\t\t2 push button Save Frame: {x: 10, y: 40, width: 80, height: 24}" {
		t.Fatalf("lines = %q", lines)
	}
	if picks, truncated := prioritizedNodes(root, 1200, 64, scanLimit(1200), window); len(picks) != 7 || truncated {
		t.Fatalf("a budget over the tree kept %d nodes (truncated %v), want all 7", len(picks), truncated)
	}
}

func TestTreeLineMatchesTheSharedFormat(t *testing.T) {
	record := elementRecord{Index: 3, LocalizedControlType: "push button", Name: "OK", Value: "a\nb",
		Actions: []string{"click", "press"}, Frame: &frame{X: 10.5, Y: 2.5, Width: 80, Height: 24}}
	// Frames round half to even, as the shared runtimes' round does.
	want := `3 push button OK Value: a\nb Secondary Actions: click, press Frame: {x: 10, y: 2, width: 80, height: 24}`
	if got := treeLine(record, nil); got != want {
		t.Fatalf("treeLine = %q\nwant      %q", got, want)
	}
	if got := treeLine(elementRecord{Index: 0, AutomationID: "save-button"}, nil); got != "0 element save-button" {
		t.Fatalf("unnamed line = %q", got)
	}
	if got := treeLine(elementRecord{Index: 1, LocalizedControlType: "label", Name: "Done", Value: "Done"}, nil); got != "1 label Done" {
		t.Fatalf("a value equal to the name is printed once: %q", got)
	}
	box := &axNode{atspiRole: "check box", title: "Wrap", atspiNames: []string{"click", "clipboard.copy", "win.close"},
		states: states(stateChecked, stateEnabled, stateFocusable)}
	actions := shownActions(box)
	if got := treeLine(elementRecord{Index: 2, LocalizedControlType: "check box", Name: "Wrap", Actions: actions}, nodeFlags(box, actions)); got != "2 check box Wrap (checked) Secondary Actions: click" {
		t.Fatalf("checked box line = %q", got)
	}
}

func TestPasswordValueIsNeverPrinted(t *testing.T) {
	secret := &axNode{atspiRole: passwordRole, title: "Password", value: "hunter2"}
	records, lines := renderTree([]treePick{{node: secret, path: []int{0}}}, atspiRef{}, "GTK")
	if records[0].Value != "" || strings.Contains(lines[0], "hunter2") {
		t.Fatalf("password text printed: %+v %q", records[0], lines[0])
	}
}

func TestLinuxRuntimeEnvironmentDiscoversDesktopSession(t *testing.T) {
	runtimeDir := shortTempDir(t)
	listenUnixSocket(t, filepath.Join(runtimeDir, "bus"))
	listenUnixSocket(t, filepath.Join(runtimeDir, "wayland-0"))

	env := envSliceToMap(linuxRuntimeEnvironmentFrom(
		[]string{"PATH=/usr/bin"},
		os.Getuid(),
		[]map[string]string{{
			"XDG_RUNTIME_DIR":     runtimeDir,
			"DISPLAY":             ":1",
			"XAUTHORITY":          "/tmp/open-computer-use-xauth",
			"XDG_SESSION_TYPE":    "wayland",
			"XDG_CURRENT_DESKTOP": "GNOME",
		}},
	))

	if got := env["XDG_RUNTIME_DIR"]; got != runtimeDir {
		t.Fatalf("XDG_RUNTIME_DIR = %q, want %q", got, runtimeDir)
	}
	if got, want := env["DBUS_SESSION_BUS_ADDRESS"], "unix:path="+filepath.Join(runtimeDir, "bus"); got != want {
		t.Fatalf("DBUS_SESSION_BUS_ADDRESS = %q, want %q", got, want)
	}
	if got := env["WAYLAND_DISPLAY"]; got != "wayland-0" {
		t.Fatalf("WAYLAND_DISPLAY = %q, want wayland-0", got)
	}
	if got := env["DISPLAY"]; got != ":1" {
		t.Fatalf("DISPLAY = %q, want :1", got)
	}
	if got := env["XDG_CURRENT_DESKTOP"]; got != "GNOME" {
		t.Fatalf("XDG_CURRENT_DESKTOP = %q, want GNOME", got)
	}
}

func TestLinuxRuntimeEnvironmentCanonicalizesRuntimeBus(t *testing.T) {
	runtimeDir := shortTempDir(t)
	listenUnixSocket(t, filepath.Join(runtimeDir, "bus"))

	env := envSliceToMap(linuxRuntimeEnvironmentFrom(
		[]string{
			"XDG_RUNTIME_DIR=" + runtimeDir,
			"DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(runtimeDir, "bus") + ",guid=stale",
		},
		os.Getuid(),
		nil,
	))

	if got, want := env["DBUS_SESSION_BUS_ADDRESS"], "unix:path="+filepath.Join(runtimeDir, "bus"); got != want {
		t.Fatalf("DBUS_SESSION_BUS_ADDRESS = %q, want %q", got, want)
	}
}

func listenUnixSocket(t *testing.T, path string) {
	t.Helper()
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen unix socket %s: %v", path, err)
	}
	t.Cleanup(func() {
		_ = listener.Close()
		_ = os.Remove(path)
	})
}

func findToolDefinition(t *testing.T, name string) toolDefinition {
	t.Helper()
	for _, tool := range toolDefinitions() {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("missing tool definition %q", name)
	return toolDefinition{}
}

func shortTempDir(t *testing.T) string {
	t.Helper()
	path, err := os.MkdirTemp("/tmp", "ocu-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(path)
	})
	return path
}

func TestLinuxKeyMethodSchemaAndUnsupportedSkyKey(t *testing.T) {
	for _, name := range []string{"type_text", "press_key"} {
		tool := findToolDefinition(t, name)
		properties := tool.InputSchema["properties"].(map[string]any)
		method := properties["key_method"].(map[string]any)
		values := method["enum"].([]string)
		if strings.Join(values, ",") != "auto,sky_key" {
			t.Fatalf("%s key_method enum = %#v", name, values)
		}
	}

	for input, want := range map[string]string{"": "auto", " SKY_KEY ": "sky_key"} {
		got, err := parseKeyMethod(input)
		if err != nil || got != want {
			t.Fatalf("parseKeyMethod(%q) = %q, %v", input, got, err)
		}
	}
	if _, err := parseKeyMethod("global"); err == nil || !strings.Contains(err.Error(), "Expected one of: auto, sky_key") {
		t.Fatalf("parseKeyMethod(global) error = %v", err)
	}

	service := newService()
	result := service.typeText("Text Editor", "hello", "sky_key")
	if !result.IsError || result.Content[0].Text != "key_method 'sky_key' is not supported on Linux" {
		t.Fatalf("type_text sky_key result = %#v", result)
	}
	result = service.pressKey("Text Editor", "Return", "sky_key")
	if !result.IsError || result.Content[0].Text != "key_method 'sky_key' is not supported on Linux" {
		t.Fatalf("press_key sky_key result = %#v", result)
	}
}

func TestLinuxWindowPlacementSchemaAndUnsupportedAgentDisplay(t *testing.T) {
	tool := findToolDefinition(t, "get_app_state")
	properties := tool.InputSchema["properties"].(map[string]any)
	if _, exposed := properties["window_placement"]; exposed {
		t.Fatal("unsupported window_placement must not be advertised")
	}

	if got, err := parseWindowPlacement(" AGENT_DISPLAY "); err != nil || got != "agent_display" {
		t.Fatalf("parseWindowPlacement = %q, %v", got, err)
	}
	if _, err := parseWindowPlacement("park"); err == nil {
		t.Fatal("parseWindowPlacement(park) should fail")
	}
	result := newService().callTool("get_app_state", map[string]any{"app": "Text Editor", "window_placement": "agent_display"})
	if !result.IsError || result.Content[0].Text != "window_placement 'agent_display' is not supported on Linux" {
		t.Fatalf("agent_display result = %#v", result)
	}
	result = newService().callTool("get_app_state", map[string]any{"app": "Text Editor", "window_id": 41})
	if !result.IsError || result.Content[0].Text != "window_id is not supported on Linux" {
		t.Fatalf("window_id result = %#v", result)
	}
}

func TestDoctorJSONRejectsUnsupportedPermissionDiagnostics(t *testing.T) {
	var out bytes.Buffer
	if err := runCLI([]string{"doctor", "--json"}, &out); err == nil {
		t.Fatal("expected unsupported permission diagnostics error")
	}
	if out.Len() != 0 {
		t.Fatal("unsupported JSON mode must not emit text on stdout")
	}
}

func TestAccessibilityBusDiscoveryNeverImportsAnotherProcessOverride(t *testing.T) {
	dir := shortTempDir(t)
	socket := filepath.Join(dir, "a11y.sock")
	listenUnixSocket(t, socket)
	for _, address := range []string{"unix:path=/run/flatpak/at-spi-bus", "unix:path=" + socket, "unix:abstract=private-sandbox", "tcp:host=localhost,port=1234"} {
		env := envSliceToMap(linuxRuntimeEnvironmentFrom([]string{"PATH=/usr/bin"}, os.Getuid(), []map[string]string{{"AT_SPI_BUS_ADDRESS": address}}))
		if got := env["AT_SPI_BUS_ADDRESS"]; got != "" {
			t.Fatalf("Imported another process bus %q", got)
		}
		explicit := envSliceToMap(linuxRuntimeEnvironmentFrom([]string{"AT_SPI_BUS_ADDRESS=" + address}, os.Getuid(), nil))
		if explicit["AT_SPI_BUS_ADDRESS"] != address {
			t.Fatal("Explicit caller address changed")
		}
	}
}

func TestSandboxSessionVariablesDoNotWinDiscovery(t *testing.T) {
	for _, marker := range []string{"FLATPAK_ID", "container"} {
		env := envSliceToMap(linuxRuntimeEnvironmentFrom(nil, os.Getuid(), []map[string]string{
			{marker: "sandbox", "DISPLAY": ":99", "XAUTHORITY": "/private/auth", "AT_SPI_BUS_ADDRESS": "unix:path=/private/bus"},
			{"DISPLAY": ":1", "XAUTHORITY": "/host/auth"},
		}))
		if env["DISPLAY"] != ":1" || env["XAUTHORITY"] != "/host/auth" || env["AT_SPI_BUS_ADDRESS"] != "" {
			t.Fatalf("Sandbox environment leaked into desktop discovery: %#v", env)
		}
	}
}

func TestProcessRankingIgnoresDesktopNamesInArguments(t *testing.T) {
	dir := t.TempDir()
	write := func(comm, cmdline string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "comm"), []byte(comm), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cmdline), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("WebKitNetworkPr\n", "/usr/libexec/WebKitNetworkProcess\x00--env=XAUTHORITY=/run/user/1000/.mutter-Xwaylandauth\x00gnome-shell\x00")
	if rank := desktopProcessRank(processSearchText(dir)); rank != 0 {
		t.Fatalf("Sandbox argv ranked as desktop: %d", rank)
	}
	write("gnome-shell\n", "/usr/bin/gnome-shell\x00--mode=user\x00")
	if rank := desktopProcessRank(processSearchText(dir)); rank != 95 {
		t.Fatalf("Host desktop rank = %d", rank)
	}
	write("gnome-terminal-\n", "/usr/libexec/gnome-terminal-server\x00--gapplication-service\x00")
	if rank := desktopProcessRank(processSearchText(dir)); rank != 65 {
		t.Fatalf("Truncated comm lost argv[0] identity: %d", rank)
	}
}

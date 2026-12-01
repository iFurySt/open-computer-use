package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWindowIDArgument(t *testing.T) {
	for _, value := range []any{float64(123), json.Number("123"), "123"} {
		id, err := optionalWindowID(map[string]any{"window_id": value})
		if err != nil || id != 123 {
			t.Fatalf("window_id %#v = %d, %v", value, id, err)
		}
	}
	if id, err := optionalWindowID(map[string]any{}); err != nil || id != 0 {
		t.Fatalf("absent window_id = %d, %v", id, err)
	}
	for _, value := range []any{float64(1.5), float64(0), "-4", "abc", true} {
		if _, err := optionalWindowID(map[string]any{"window_id": value}); err == nil {
			t.Fatalf("window_id %#v was accepted", value)
		}
	}
}

func TestActionsTargetTheObservedWindow(t *testing.T) {
	svc := newService()
	var requests []psRequest
	svc.runBridge = func(request psRequest) (*psResponse, error) {
		requests = append(requests, request)
		return &psResponse{OK: true, Snapshot: &appSnapshot{
			App:          appDescriptor{Name: "fixture", PID: 42},
			WindowHandle: 777,
			WindowBounds: &frame{Width: 400, Height: 300},
			Elements:     []elementRecord{{Index: 0, WindowHandle: 778}},
		}}, nil
	}
	if result := svc.callTool("get_app_state", map[string]any{"app": "fixture", "window_id": float64(777)}); result.IsError {
		t.Fatalf("get_app_state: %#v", result)
	}
	if requests[0].WindowID != 777 {
		t.Fatalf("get_app_state window_id = %d", requests[0].WindowID)
	}
	if result := svc.callTool("press_key", map[string]any{"app": "fixture", "key": "Return"}); result.IsError {
		t.Fatalf("press_key: %#v", result)
	}
	if requests[1].WindowID != 777 || requests[1].WindowHandle != 777 {
		t.Fatalf("an action did not target the observed window: %+v", requests[1])
	}
	if result := svc.callTool("perform_secondary_action", map[string]any{"app": "fixture", "element_index": "0", "action": "Invoke"}); result.IsError {
		t.Fatalf("perform_secondary_action: %#v", result)
	}
	if requests[2].Element == nil || requests[2].Element.WindowHandle != 778 {
		t.Fatalf("a popup element lost its window handle: %+v", requests[2].Element)
	}
}

func TestListWindowsTool(t *testing.T) {
	svc := newService()
	var request psRequest
	svc.runBridge = func(r psRequest) (*psResponse, error) {
		request = r
		return &psResponse{OK: true, Text: "window_id=1 -- fixture [pid=42, window, title=Main]"}, nil
	}
	result := svc.callTool("list_windows", map[string]any{"app": "fixture"})
	if result.IsError || request.Tool != "list_windows" || request.App != "fixture" || !strings.Contains(result.Content[0].Text, "window_id=1") {
		t.Fatalf("list_windows: %#v, %+v", result, request)
	}
	tool := findToolDefinition(t, "list_windows")
	if tool.InputSchema["required"] != nil {
		t.Fatalf("list_windows requires arguments: %#v", tool.InputSchema["required"])
	}
}

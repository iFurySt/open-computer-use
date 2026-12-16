package main

import (
	"encoding/json"
	"testing"
)

func TestWindowIDArgument(t *testing.T) {
	for _, value := range []any{123, float64(123), json.Number("123")} {
		id, err := optionalWindowID(map[string]any{"window_id": value})
		if err != nil || id != 123 {
			t.Fatalf("window_id %#v = %d, %v", value, id, err)
		}
	}
	if id, err := optionalWindowID(map[string]any{}); err != nil || id != 0 {
		t.Fatalf("absent window_id = %d, %v", id, err)
	}
	for _, value := range []any{float64(1.5), float64(0), "123", true, float64(4294967296), nil} {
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
			WindowBound:  request.WindowID == 777,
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

	if result := svc.callTool("get_app_state", map[string]any{"app": "42"}); result.IsError {
		t.Fatalf("reset to default window: %#v", result)
	}
	if result := svc.callTool("press_key", map[string]any{"app": "42", "key": "Return"}); result.IsError || requests[4].WindowID != 0 {
		t.Fatalf("default window action remains window-bound: %#v, %+v", result, requests[4])
	}
}

func TestListWindowsTool(t *testing.T) {
	svc := newService()
	var request psRequest
	svc.runBridge = func(r psRequest) (*psResponse, error) {
		request = r
		return &psResponse{OK: true, Text: `{"windows":[{"window_id":1,"title":"Main","pid":42}]}`}, nil
	}
	result := svc.callTool("list_windows", map[string]any{"app": "fixture"})
	if result.IsError || request.Tool != "list_windows" || request.App != "fixture" || !json.Valid([]byte(result.Content[0].Text)) {
		t.Fatalf("list_windows: %#v, %+v", result, request)
	}
	tool := findToolDefinition(t, "list_windows")
	if required, ok := tool.InputSchema["required"].([]string); !ok || len(required) != 1 || required[0] != "app" {
		t.Fatalf("list_windows must require app: %#v", tool.InputSchema["required"])
	}
	if result := svc.callTool("list_windows", nil); !result.IsError {
		t.Fatal("list_windows without app was accepted")
	}
}

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestListWindowsToolDefinitionAndValidation(t *testing.T) {
	var found *toolDefinition
	for _, tool := range toolDefinitions() {
		if tool.Name == "list_windows" {
			cp := tool
			found = &cp
			break
		}
	}
	if found == nil {
		t.Fatal("list_windows missing from toolDefinitions")
	}
	if found.Annotations["readOnlyHint"] != true {
		t.Fatalf("list_windows must be readOnlyHint=true, got %#v", found.Annotations)
	}
	if res := newService().callTool("list_windows", map[string]any{}); !res.IsError || !strings.Contains(res.Content[0].Text, "Missing required argument: app") {
		t.Fatalf("list_windows without app = %#v", res)
	}
}

func TestWindowIDStickyAcrossActionsAndClearedOnDefaultGetAppState(t *testing.T) {
	var seen []linuxRequest
	svc := newService()
	svc.run = func(req linuxRequest) (*linuxResponse, error) {
		seen = append(seen, req)
		if req.Tool == "list_windows" {
			return &linuxResponse{OK: true, Text: `{"windows":[{"window_id":101,"title":"Main","focused":true},{"window_id":202,"title":"Secondary","focused":false}]}`}, nil
		}
		return &linuxResponse{
			OK: true,
			Snapshot: &appSnapshot{
				App:          appDescriptor{Name: "Editor", PID: 1234},
				WindowID:     req.WindowID,
				WindowTitle:  "Secondary",
				WindowBounds: &frame{X: 10, Y: 20, Width: 600, Height: 400},
				Elements: []elementRecord{
					{Index: 1, Name: "Save", ControlType: "push button", Frame: &frame{X: 50, Y: 50, Width: 80, Height: 30}},
				},
			},
		}, nil
	}

	lw := svc.callTool("list_windows", map[string]any{"app": "Editor"})
	if lw.IsError {
		t.Fatalf("list_windows error: %#v", lw)
	}
	var parsed struct {
		Windows []listedWindowEntry `json:"windows"`
	}
	if err := json.Unmarshal([]byte(lw.Content[0].Text), &parsed); err != nil || len(parsed.Windows) != 2 {
		t.Fatalf("unexpected list_windows payload: %q err=%v", lw.Content[0].Text, err)
	}

	// Observe secondary window 202.
	if res := svc.callTool("get_app_state", map[string]any{"app": "Editor", "window_id": 202}); res.IsError {
		t.Fatalf("get_app_state(window_id=202) failed: %#v", res)
	}
	// Follow-up actions must carry window_id=202.
	if res := svc.callTool("click", map[string]any{"app": "Editor", "element_index": "1"}); res.IsError {
		t.Fatalf("click failed: %#v", res)
	}
	if res := svc.callTool("type_text", map[string]any{"app": "Editor", "text": "hello"}); res.IsError {
		t.Fatalf("type_text failed: %#v", res)
	}
	if res := svc.callTool("press_key", map[string]any{"app": "Editor", "key": "Return"}); res.IsError {
		t.Fatalf("press_key failed: %#v", res)
	}
	if res := svc.callTool("scroll", map[string]any{"app": "Editor", "element_index": "1", "direction": "down"}); res.IsError {
		t.Fatalf("scroll failed: %#v", res)
	}
	if res := svc.callTool("set_value", map[string]any{"app": "Editor", "element_index": "1", "value": "abc"}); res.IsError {
		t.Fatalf("set_value failed: %#v", res)
	}

	// Verify requests 1..6 all carried WindowID 202.
	for i := 1; i <= 6; i++ {
		if seen[i].WindowID != 202 {
			t.Fatalf("request %d (%s) WindowID = %d, want 202", i, seen[i].Tool, seen[i].WindowID)
		}
	}

	// Observing without window_id unpins back to 0.
	if res := svc.callTool("get_app_state", map[string]any{"app": "Editor"}); res.IsError {
		t.Fatalf("get_app_state without window_id failed: %#v", res)
	}
	if res := svc.callTool("type_text", map[string]any{"app": "Editor", "text": "main"}); res.IsError {
		t.Fatalf("type_text after unpin failed: %#v", res)
	}
	if got := seen[len(seen)-1].WindowID; got != 0 {
		t.Fatalf("type_text after unpin WindowID = %d, want 0", got)
	}
}

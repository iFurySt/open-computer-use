package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestQueryToolValidationAndActionChaining(t *testing.T) {
	if res := newService().callTool("query", map[string]any{"app": "Editor"}); !res.IsError || !strings.Contains(res.Content[0].Text, "query requires text and/or role") {
		t.Fatalf("query without text/role = %#v", res)
	}

	var requests []linuxRequest
	svc := newService()
	svc.run = func(req linuxRequest) (*linuxResponse, error) {
		requests = append(requests, req)
		if req.Tool == "query" {
			return &linuxResponse{
				OK:   true,
				Text: `{"matches":[{"index":"1","role":"AXButton","title":"Save"}],"truncated":false,"stop_reason":"complete","visited_nodes":4,"window_id":77,"max_nodes":500,"limit":20}`,
				Snapshot: &appSnapshot{
					ScreenshotOmitted: true,
					App:               appDescriptor{Name: "Editor", PID: 500},
					WindowBounds:      &frame{X: 0, Y: 0, Width: 800, Height: 600},
					Elements: []elementRecord{
						{Index: 1, Name: "Save", ControlType: "push button", Frame: &frame{X: 40, Y: 40, Width: 80, Height: 30}},
					},
				},
			}, nil
		}
		return &linuxResponse{
			OK: true,
			Snapshot: &appSnapshot{
				App:          appDescriptor{Name: "Editor", PID: 500},
				WindowBounds: &frame{X: 0, Y: 0, Width: 800, Height: 600},
			},
		}, nil
	}

	res := svc.callTool("query", map[string]any{"app": "Editor", "text": "save", "role": "AXButton"})
	if res.IsError {
		t.Fatalf("query failed: %#v", res)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].Text), &payload); err != nil {
		t.Fatalf("query returned invalid JSON: %v", err)
	}
	if payload["stop_reason"] != "complete" {
		t.Fatalf("unexpected query payload: %#v", payload)
	}

	// Returned index "1" must immediately work for click without an intervening get_app_state.
	clickRes := svc.callTool("click", map[string]any{"app": "Editor", "element_index": "1"})
	if clickRes.IsError {
		t.Fatalf("click on queried index failed: %#v", clickRes)
	}
	if len(requests) != 2 || requests[1].Tool != "click" || requests[1].Element == nil || requests[1].Element.Name != "Save" {
		t.Fatalf("unexpected follow-up click request: %#v", requests)
	}
}

func TestScrollSupportsCenterAndCoordinatesWithoutElementIndex(t *testing.T) {
	var seen []linuxRequest
	svc := newService()
	svc.run = func(req linuxRequest) (*linuxResponse, error) {
		seen = append(seen, req)
		return &linuxResponse{
			OK: true,
			Snapshot: &appSnapshot{
				App:          appDescriptor{Name: "Browser", PID: 900},
				WindowBounds: &frame{X: 100, Y: 50, Width: 1000, Height: 700},
			},
		}, nil
	}

	if res := svc.callTool("get_app_state", map[string]any{"app": "Browser"}); res.IsError {
		t.Fatalf("get_app_state failed: %#v", res)
	}

	// Scroll without element_index or x/y -> valid (defaults to window center).
	if res := svc.callTool("scroll", map[string]any{"app": "Browser", "direction": "down", "pages": 1.5}); res.IsError {
		t.Fatalf("center scroll failed: %#v", res)
	}
	if got := seen[len(seen)-1]; got.Element != nil || got.X != nil || got.Y != nil || got.Pages != 1.5 {
		t.Fatalf("unexpected center scroll request: %#v", got)
	}

	// Scroll with x/y coordinates -> valid.
	if res := svc.callTool("scroll", map[string]any{"app": "Browser", "direction": "up", "x": 250.0, "y": 300.0}); res.IsError {
		t.Fatalf("coordinate scroll failed: %#v", res)
	}
	if got := seen[len(seen)-1]; got.X == nil || *got.X != 250 || got.Y == nil || *got.Y != 300 {
		t.Fatalf("unexpected coordinate scroll request: %#v", got)
	}

	// Unpaired x without y -> error.
	if res := svc.callTool("scroll", map[string]any{"app": "Browser", "direction": "down", "x": 100.0}); !res.IsError {
		t.Fatalf("expected error for unpaired scroll x, got %#v", res)
	}
}

func TestQueryNodeMatchingRules(t *testing.T) {
	node := &axNode{
		elem:        &accessible{Dest: ":1.1", Path: "/btn"},
		role:        "AXButton",
		atspiRole:   "push button",
		title:       "Save Document",
		description: "Writes file",
	}
	if !queryNodeMatches(node, "save", false, "button") {
		t.Fatal("expected substring + AXButton role match")
	}
	if queryNodeMatches(node, "save", true, "button") {
		t.Fatal("exact match should reject partial substring")
	}
	if !queryNodeMatches(node, "save document", true, "pushbutton") {
		t.Fatal("expected exact title + push button role match")
	}
	if queryNodeMatches(node, "save", false, "textfield") {
		t.Fatal("mismatched role should not match")
	}
}

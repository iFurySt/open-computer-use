package main

import (
	"strings"
	"testing"
)

func TestBatchStepsUseTheStartingObservation(t *testing.T) {
	svc := newService()
	var requests []psRequest
	svc.runBridge = func(request psRequest) (*psResponse, error) {
		requests = append(requests, request)
		if request.SkipObservation {
			return &psResponse{OK: true, Notice: "click: posted as window messages to a Button window"}, nil
		}
		snapshot := fixtureSnapshot()
		if request.Tool != "get_app_state" {
			snapshot.Elements = []elementRecord{{Index: 0, Name: "changed"}}
		}
		return &psResponse{OK: true, Snapshot: snapshot}, nil
	}
	svc.callTool("get_app_state", map[string]any{"app": "fixture"})
	result := svc.callTool("perform_actions", map[string]any{"app": "fixture", "actions": []any{
		map[string]any{"tool": "click", "element_index": "0"},
		map[string]any{"tool": "wait", "ms": 1.0},
		map[string]any{"tool": "set_value", "element_index": 0.0, "value": "x"},
	}})
	if result.IsError {
		t.Fatalf("perform_actions: %#v", result)
	}
	if len(requests) != 3 || !requests[1].SkipObservation || requests[2].SkipObservation {
		t.Fatalf("only the last step should observe: %+v", requests)
	}
	for _, request := range requests[1:] {
		if request.Element == nil || request.Element.Name != "field" || request.WindowHandle != 777 {
			t.Fatalf("a step did not use the starting observation: %+v", request)
		}
	}
	text := result.Content[0].Text
	for _, want := range []string{"Step 1 click: click: posted", "Step 2 wait: waited 1 ms.", "Step 3 set_value: done.", "App=fixture"} {
		if !strings.Contains(text, want) {
			t.Fatalf("result lacks %q:\n%s", want, text)
		}
	}
	if svc.currentSnapshot("fixture").Elements[0].Name != "changed" {
		t.Fatal("the state after the last step was not kept")
	}
}

func TestBatchStopsAtTheFirstFailure(t *testing.T) {
	svc := newService()
	calls := 0
	svc.runBridge = func(request psRequest) (*psResponse, error) {
		if request.Tool == "get_app_state" {
			return &psResponse{OK: true, Snapshot: fixtureSnapshot()}, nil
		}
		calls++
		if calls == 2 {
			return &psResponse{OK: false, Error: "The focused text field is read-only."}, nil
		}
		return &psResponse{OK: true}, nil
	}
	svc.callTool("get_app_state", map[string]any{"app": "fixture"})
	result := svc.callTool("perform_actions", map[string]any{"app": "fixture", "actions": []any{
		map[string]any{"tool": "press_key", "key": "Tab"},
		map[string]any{"tool": "type_text", "text": "a"},
		map[string]any{"tool": "press_key", "key": "Return"},
	}})
	text := result.Content[0].Text
	if !result.IsError || calls != 2 || !strings.Contains(text, "Step 2 type_text failed: The focused text field is read-only.") || !strings.Contains(text, "Steps 1-1 were delivered") {
		t.Fatalf("batch failure: calls=%d %#v", calls, result)
	}
	if svc.currentSnapshot("fixture") != nil {
		t.Fatal("a failed batch kept the old observation")
	}
}

func TestBatchStepsAreValidatedBeforeAnyRuns(t *testing.T) {
	svc := newService()
	calls := 0
	svc.runBridge = func(request psRequest) (*psResponse, error) {
		calls++
		return &psResponse{OK: true, Snapshot: fixtureSnapshot()}, nil
	}
	svc.callTool("get_app_state", map[string]any{"app": "fixture"})
	calls = 0
	tooMany := make([]any, maxBatchSteps+1)
	for i := range tooMany {
		tooMany[i] = map[string]any{"tool": "press_key", "key": "a"}
	}
	for name, actions := range map[string]any{
		"unknown tool":  []any{map[string]any{"tool": "press_key", "key": "a"}, map[string]any{"tool": "get_app_state"}},
		"too many":      tooMany,
		"long wait":     []any{map[string]any{"tool": "wait", "ms": 9000.0}},
		"only waits":    []any{map[string]any{"tool": "wait", "ms": 10.0}},
		"other app":     []any{map[string]any{"tool": "press_key", "key": "a", "app": "notepad"}},
		"not an array":  "click",
		"empty":         []any{},
		"not an object": []any{"click"},
	} {
		if result := svc.callTool("perform_actions", map[string]any{"app": "fixture", "actions": actions}); !result.IsError {
			t.Fatalf("%s was accepted", name)
		}
	}
	if calls != 0 {
		t.Fatalf("an invalid batch ran %d steps", calls)
	}
}

package main

import (
	"strings"
	"testing"
)

func fixtureSnapshot() *appSnapshot {
	return &appSnapshot{
		App:          appDescriptor{Name: "fixture", PID: 42},
		WindowHandle: 777,
		WindowBounds: &frame{Width: 400, Height: 300},
		Elements:     []elementRecord{{Index: 0, Name: "field"}},
	}
}

func TestActionNoticeIsShownOnce(t *testing.T) {
	svc := newService()
	notice := ""
	svc.runBridge = func(request psRequest) (*psResponse, error) {
		return &psResponse{OK: true, Notice: notice, Snapshot: fixtureSnapshot()}, nil
	}
	if result := svc.callTool("get_app_state", map[string]any{"app": "fixture"}); result.IsError {
		t.Fatalf("get_app_state: %#v", result)
	}
	notice = "ctrl+a: selected all 5 characters in the focused Edit field (EM_SETSEL)."
	result := svc.callTool("press_key", map[string]any{"app": "fixture", "key": "ctrl+a"})
	if result.IsError || !strings.HasPrefix(result.Content[0].Text, notice+"\n\n") {
		t.Fatalf("the notice did not lead the result: %#v", result)
	}
	if svc.currentSnapshot("fixture").notice != "" {
		t.Fatal("the notice stayed on the cached snapshot")
	}
}

func TestActionNoticeSurvivesAFailedObservation(t *testing.T) {
	svc := newService()
	svc.runBridge = func(request psRequest) (*psResponse, error) {
		if request.Tool == "get_app_state" {
			return &psResponse{OK: true, Snapshot: fixtureSnapshot()}, nil
		}
		return &psResponse{OK: true, Notice: "ctrl+v: pasted 3 characters", ObservationError: "window closed"}, nil
	}
	svc.callTool("get_app_state", map[string]any{"app": "fixture"})
	result := svc.callTool("press_key", map[string]any{"app": "fixture", "key": "ctrl+v"})
	text := result.Content[0].Text
	if result.IsError || !strings.HasPrefix(text, "ctrl+v: pasted 3 characters\n") || !strings.Contains(text, "was delivered") {
		t.Fatalf("delivered action with failed observation: %#v", result)
	}
}

func TestSelectTextSendsTheElementAndText(t *testing.T) {
	svc := newService()
	var last psRequest
	svc.runBridge = func(request psRequest) (*psResponse, error) {
		last = request
		return &psResponse{OK: true, Snapshot: fixtureSnapshot()}, nil
	}
	svc.callTool("get_app_state", map[string]any{"app": "fixture"})
	if result := svc.callTool("select_text", map[string]any{"app": "fixture", "element_index": "0", "text": "beta"}); result.IsError {
		t.Fatalf("select_text: %#v", result)
	}
	if last.Tool != "select_text" || last.Text != "beta" || last.Element == nil || last.Element.Name != "field" || last.WindowHandle != 777 {
		t.Fatalf("select_text request: %+v", last)
	}
	if result := svc.callTool("select_text", map[string]any{"app": "fixture", "element_index": "0", "text": 5.0}); !result.IsError {
		t.Fatal("a non-string text was accepted")
	}
	if result := svc.callTool("select_text", map[string]any{"app": "fixture"}); !result.IsError {
		t.Fatal("select_text without element_index was accepted")
	}
}

func TestHoverTargetsAnElementOrScreenshotPoint(t *testing.T) {
	svc := newService()
	var last psRequest
	svc.runBridge = func(request psRequest) (*psResponse, error) {
		last = request
		return &psResponse{OK: true, Snapshot: fixtureSnapshot()}, nil
	}
	svc.callTool("get_app_state", map[string]any{"app": "fixture", "include_screenshot": false})
	if result := svc.callTool("hover", map[string]any{"app": "fixture", "element_index": "0"}); result.IsError {
		t.Fatalf("hover by element: %#v", result)
	}
	if last.Tool != "hover" || last.Element == nil || last.WindowBounds == nil || last.WindowHandle != 777 {
		t.Fatalf("hover request: %+v", last)
	}
	svc.callTool("get_app_state", map[string]any{"app": "fixture", "include_screenshot": false})
	if result := svc.callTool("hover", map[string]any{"app": "fixture", "x": 10.0, "y": 20.0}); !result.IsError {
		t.Fatal("hover by coordinates was accepted without a screenshot")
	}
	if result := svc.callTool("hover", map[string]any{"app": "fixture"}); !result.IsError {
		t.Fatal("hover without a target was accepted")
	}
}

func TestReturnStateFalseLeavesOutTheTree(t *testing.T) {
	svc := newService()
	svc.runBridge = func(request psRequest) (*psResponse, error) {
		snapshot := fixtureSnapshot()
		snapshot.TreeLines = []string{"\t0 window fixture"}
		notice := ""
		if request.Tool == "click" {
			notice = "click: sent BM_CLICK to the Button window"
		}
		return &psResponse{OK: true, Notice: notice, Snapshot: snapshot}, nil
	}
	svc.callTool("get_app_state", map[string]any{"app": "fixture"})
	result := svc.callTool("click", map[string]any{"app": "fixture", "element_index": "0", "return_state": false})
	text := result.Content[0].Text
	if result.IsError || len(result.Content) != 1 || strings.Contains(text, "App=") || !strings.HasPrefix(text, "click: sent BM_CLICK") || !strings.Contains(text, "return_state=false") {
		t.Fatalf("return_state=false: %#v", result)
	}
	if svc.currentSnapshot("fixture") == nil {
		t.Fatal("the state was not kept for element indexes")
	}
	if result := svc.callTool("click", map[string]any{"app": "fixture", "element_index": "0", "return_state": "no"}); !result.IsError {
		t.Fatal("a non-boolean return_state was accepted")
	}
	full := svc.callTool("press_key", map[string]any{"app": "fixture", "key": "Return"})
	if !strings.Contains(full.Content[0].Text, "On screen at 0,0 400x300") {
		t.Fatalf("the state does not say where the window is: %s", full.Content[0].Text)
	}
	properties := findToolDefinition(t, "click").InputSchema["properties"].(map[string]any)
	if _, ok := properties["return_state"]; !ok {
		t.Fatal("click has no return_state")
	}
	if _, ok := findToolDefinition(t, "get_app_state").InputSchema["properties"].(map[string]any)["return_state"]; ok {
		t.Fatal("get_app_state has return_state")
	}
}

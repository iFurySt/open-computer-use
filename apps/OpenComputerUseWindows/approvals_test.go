package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func approvalService(t *testing.T, answer func() (map[string]any, error)) (*service, *int, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "approved-apps.txt")
	svc := newService()
	svc.runBridge = func(request psRequest) (*psResponse, error) {
		return &psResponse{OK: true, Snapshot: fixtureSnapshot()}, nil
	}
	svc.approvals = newAppApprovals(path)
	asked := 0
	if answer != nil {
		svc.approvals.ask = func(message string, schema map[string]any) (map[string]any, error) {
			asked++
			if !strings.Contains(message, "fixture") {
				t.Fatalf("the prompt does not name the app: %q", message)
			}
			return answer()
		}
	}
	return svc, &asked, path
}

func accept(decision string) func() (map[string]any, error) {
	return func() (map[string]any, error) {
		return map[string]any{"action": "accept", "content": map[string]any{"decision": decision}}, nil
	}
}

func TestApprovalForTheSessionAsksOnce(t *testing.T) {
	svc, asked, path := approvalService(t, accept("allow"))
	for i := 0; i < 2; i++ {
		if result := svc.callTool("get_app_state", map[string]any{"app": "fixture"}); result.IsError {
			t.Fatalf("get_app_state %d: %#v", i, result)
		}
	}
	if *asked != 1 {
		t.Fatalf("asked %d times", *asked)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a session approval was written to the file")
	}
}

func TestDeniedAppLeavesNoObservation(t *testing.T) {
	svc, asked, _ := approvalService(t, accept("deny"))
	for i := 0; i < 2; i++ {
		result := svc.callTool("get_app_state", map[string]any{"app": "fixture"})
		if !result.IsError || !strings.Contains(result.Content[0].Text, "denied access to fixture") || len(result.Content) != 1 {
			t.Fatalf("denied get_app_state %d: %#v", i, result)
		}
	}
	if *asked != 1 || svc.currentSnapshot("fixture") != nil {
		t.Fatalf("asked %d times; cached %v", *asked, svc.currentSnapshot("fixture"))
	}
	if result := svc.callTool("press_key", map[string]any{"app": "fixture", "key": "Return"}); !result.IsError {
		t.Fatal("an action ran on a denied app")
	}
}

func TestDeclinedPromptHoldsForTheSession(t *testing.T) {
	svc, asked, _ := approvalService(t, func() (map[string]any, error) { return map[string]any{"action": "decline"}, nil })
	for i := 0; i < 2; i++ {
		result := svc.callTool("get_app_state", map[string]any{"app": "fixture"})
		if !result.IsError || !strings.Contains(result.Content[0].Text, "denied access to fixture") {
			t.Fatalf("declined get_app_state %d: %#v", i, result)
		}
	}
	if *asked != 1 {
		t.Fatalf("asked %d times", *asked)
	}
}

// T3 Code fills the form itself: on Approve it picks the enum value that reads as plain approval
// ("allow", "accept", "approve", "once") and cancels the prompt unseen if none does.
func TestPromptOffersAPlainApproveValue(t *testing.T) {
	var schema map[string]any
	svc, _, _ := approvalService(t, accept("allow"))
	svc.approvals.ask = func(message string, s map[string]any) (map[string]any, error) {
		schema = s
		return map[string]any{"action": "accept", "content": map[string]any{"decision": "allow"}}, nil
	}
	if result := svc.callTool("get_app_state", map[string]any{"app": "fixture"}); result.IsError {
		t.Fatalf("get_app_state: %#v", result)
	}
	decision := schema["properties"].(map[string]any)["decision"].(map[string]any)
	values := decision["enum"].([]string)
	if values[0] != "allow" || decision["default"] != nil {
		t.Fatalf("enum %v, default %v", values, decision["default"])
	}
}

func TestDismissedPromptAsksAgain(t *testing.T) {
	svc, asked, _ := approvalService(t, func() (map[string]any, error) { return map[string]any{"action": "cancel"}, nil })
	svc.callTool("get_app_state", map[string]any{"app": "fixture"})
	result := svc.callTool("get_app_state", map[string]any{"app": "fixture"})
	if !result.IsError || !strings.Contains(result.Content[0].Text, "dismissed") || !strings.Contains(result.Content[0].Text, "approved-apps.txt") || *asked != 2 {
		t.Fatalf("dismissed prompt: asked %d, %#v", *asked, result)
	}
	svc.approvals.ask = func(string, map[string]any) (map[string]any, error) {
		return map[string]any{"action": "accept", "content": map[string]any{}}, nil
	}
	for i := 0; i < 2; i++ {
		if result := svc.callTool("get_app_state", map[string]any{"app": "fixture"}); !result.IsError || !strings.Contains(result.Content[0].Text, "without a choice") {
			t.Fatalf("an answer without a choice: %#v", result)
		}
	}
	if svc.approvals.session["fixture"] != "" {
		t.Fatal("an answer without a choice was kept as a decision")
	}
	svc.approvals.ask = func(string, map[string]any) (map[string]any, error) { return nil, errClientRequestTimedOut }
	if result := svc.callTool("get_app_state", map[string]any{"app": "fixture"}); !result.IsError || !strings.Contains(result.Content[0].Text, "in time") {
		t.Fatalf("timed-out prompt: %#v", result)
	}
}

func TestAlwaysAllowIsKeptInTheFile(t *testing.T) {
	svc, _, path := approvalService(t, accept("always"))
	if result := svc.callTool("get_app_state", map[string]any{"app": "fixture"}); result.IsError {
		t.Fatalf("get_app_state: %#v", result)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "\nfixture\n") {
		t.Fatalf("approved-apps file: %q, %v", data, err)
	}
	next := newAppApprovals(path)
	if refusal := next.check("Fixture.exe", ""); refusal != "" {
		t.Fatalf("a new session did not read the file: %s", refusal)
	}
}

func TestClientsWithoutPromptsUseTheFile(t *testing.T) {
	svc, _, path := approvalService(t, nil)
	result := svc.callTool("get_app_state", map[string]any{"app": "fixture"})
	if !result.IsError || !strings.Contains(result.Content[0].Text, `"fixture"`) || !strings.Contains(result.Content[0].Text, path) {
		t.Fatalf("no-prompt refusal: %#v", result)
	}
	if err := os.WriteFile(path, []byte("# comment\nFixture.exe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if result := svc.callTool("get_app_state", map[string]any{"app": "fixture"}); result.IsError {
		t.Fatalf("an app in the file was refused: %#v", result)
	}
}

func TestPromptCapabilityAndProtocolVersion(t *testing.T) {
	for _, c := range []struct {
		params map[string]any
		want   bool
	}{
		{map[string]any{"capabilities": map[string]any{"elicitation": map[string]any{}}}, true},
		{map[string]any{"capabilities": map[string]any{"elicitation": map[string]any{"form": map[string]any{}, "url": map[string]any{}}}}, true},
		{map[string]any{"capabilities": map[string]any{"elicitation": map[string]any{"url": map[string]any{}}}}, false},
		{map[string]any{"capabilities": map[string]any{}}, false},
	} {
		if got := clientShowsForms(c.params); got != c.want {
			t.Fatalf("clientShowsForms(%v) = %v", c.params, got)
		}
	}
	for requested, want := range map[string]string{"2025-11-25": "2025-11-25", "2025-06-18": "2025-06-18", "2024-11-05": "2025-03-26", "": "2025-03-26"} {
		if got := negotiatedProtocolVersion(map[string]any{"protocolVersion": requested}); got != want {
			t.Fatalf("protocol %q -> %q", requested, got)
		}
	}
}

// A client that shows prompts: the server asks mid-call over the same stdio, and the call finishes after the answer.
func TestApprovalPromptOverMCP(t *testing.T) {
	t.Setenv("OPEN_COMPUTER_USE_APP_APPROVALS", "")
	clientIn, serverOut := io.Pipe()
	serverIn, clientOut := io.Pipe()
	svc := newService()
	svc.runBridge = func(request psRequest) (*psResponse, error) {
		return &psResponse{OK: true, Snapshot: fixtureSnapshot()}, nil
	}
	done := make(chan error, 1)
	go func() { done <- runMCPWithService(serverIn, serverOut, svc, filepath.Join(t.TempDir(), "approved-apps.txt")) }()
	lines := bufio.NewScanner(clientIn)
	lines.Buffer(make([]byte, 1<<16), 1<<24)
	read := func() map[string]any {
		t.Helper()
		result := make(chan map[string]any, 1)
		go func() {
			var message map[string]any
			if lines.Scan() {
				_ = json.Unmarshal(lines.Bytes(), &message)
			}
			result <- message
		}()
		select {
		case message := <-result:
			return message
		case <-time.After(5 * time.Second):
			t.Fatal("no message from the server")
			return nil
		}
	}
	send := func(message string) { _, _ = io.WriteString(clientOut, message+"\n") }

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{"elicitation":{"form":{}}}}}`)
	if initialized := read(); initialized["result"].(map[string]any)["protocolVersion"] != "2025-11-25" {
		t.Fatalf("initialize: %v", initialized)
	}
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_app_state","arguments":{"app":"fixture"}}}`)
	prompt := read()
	if prompt["method"] != "elicitation/create" || prompt["id"] == nil {
		t.Fatalf("expected a prompt, got %v", prompt)
	}
	send(`{"jsonrpc":"2.0","id":"` + prompt["id"].(string) + `","result":{"action":"accept","content":{"decision":"allow"}}}`)
	answer := read()
	if answer["id"] != float64(2) || answer["result"].(map[string]any)["isError"] == true {
		t.Fatalf("tool call after approval: %v", answer)
	}

	// A call cancelled while its prompt is open stops waiting and sends no result; a late answer is ignored.
	svc.approvals.session = map[string]string{}
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_app_state","arguments":{"app":"fixture"}}}`)
	prompt = read()
	send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":3}}`)
	send(`{"jsonrpc":"2.0","id":"` + prompt["id"].(string) + `","result":{"action":"accept","content":{"decision":"allow"}}}`)
	send(`{"jsonrpc":"2.0","id":4,"method":"ping"}`)
	if pong := read(); pong["id"] != float64(4) {
		t.Fatalf("expected only the ping answer after a cancelled prompt, got %v", pong)
	}
	if svc.approvals.session["fixture"] != "" {
		t.Fatal("a late answer to a cancelled prompt was applied")
	}
	clientOut.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not stop")
	}
}

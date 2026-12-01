//go:build windows

package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRealPrewarmedBridgeUsesAFreshProcessPerCall(t *testing.T) {
	started := make(chan *bridgeProcess, 4)
	bridge := &prewarmedBridge{start: func() (*bridgeProcess, error) {
		process, err := startBridgeProcess()
		if err == nil {
			started <- process
		}
		return process, err
	}}
	defer bridge.close()

	response, err := bridge.call(psRequest{Tool: "list_apps"})
	if err != nil || !response.OK {
		t.Fatalf("first list_apps: %#v, %v", response, err)
	}
	first := <-started
	second := <-started
	response, err = bridge.call(psRequest{Tool: "list_apps"})
	if err != nil || !response.OK {
		t.Fatalf("second list_apps: %#v, %v", response, err)
	}
	if first.cmd.Process.Pid == second.cmd.Process.Pid {
		t.Fatal("calls did not get their own processes")
	}
	<-started // The third process handles the non-ASCII request below.
	select {
	case <-first.done:
	case <-time.After(5 * time.Second):
		t.Fatal("a used process kept running")
	}

	// Non-ASCII text survives the stdin protocol: the runtime echoes the query in its error.
	response, err = bridge.call(psRequest{Tool: "get_app_state", App: "不存在的应用 café"})
	if err != nil || response.OK || !strings.Contains(response.Error, `appNotFound("不存在的应用 café")`) {
		t.Fatalf("non-ASCII query: %#v, %v", response, err)
	}

	// A spare that died while idle never read the request, so even an action falls back to the one-shot runtime.
	spare := <-started
	_ = spare.cmd.Process.Kill()
	<-spare.done
	_, err = bridge.call(psRequest{Tool: "press_key", App: "不存在的应用", Key: "Return"})
	if err != nil {
		t.Fatalf("action after the spare died: %v", err)
	}
}

func TestMCPPrewarmedBridgeCleansUpOnEOF(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TMP", root)
	t.Setenv("TEMP", root)
	t.Setenv("OPEN_COMPUTER_USE_WINDOWS_ONESHOT_RUNTIME", "")
	request := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_apps","arguments":{}}}` + "\n")
	var stdout bytes.Buffer
	if err := runMCP(request, &stdout); err != nil || !strings.Contains(stdout.String(), `"id":1`) || strings.Contains(stdout.String(), `"isError":true`) {
		t.Fatalf("MCP list_apps failed: %v, %s", err, stdout.String())
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("MCP exit left temporary files: %v (%v)", entries, err)
	}
}

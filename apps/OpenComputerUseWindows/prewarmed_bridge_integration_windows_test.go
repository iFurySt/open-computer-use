//go:build windows

package main

import (
	"strings"
	"testing"
	"time"
)

func TestRealPrewarmedBridgeUsesAFreshProcessPerCall(t *testing.T) {
	var started []*bridgeProcess
	bridge := &prewarmedBridge{start: func() (*bridgeProcess, error) {
		process, err := startBridgeProcess()
		if err == nil {
			started = append(started, process)
		}
		return process, err
	}}
	defer bridge.close()

	response, err := bridge.call(psRequest{Tool: "list_apps"})
	if err != nil || !response.OK {
		t.Fatalf("first list_apps: %#v, %v", response, err)
	}
	// The next process was started while the first call ran; once it is ready a call skips startup.
	time.Sleep(3 * time.Second)
	begin := time.Now()
	response, err = bridge.call(psRequest{Tool: "list_apps"})
	elapsed := time.Since(begin)
	if err != nil || !response.OK {
		t.Fatalf("second list_apps: %#v, %v", response, err)
	}
	if elapsed > 700*time.Millisecond {
		t.Fatalf("a prewarmed call took %v", elapsed)
	}
	if len(started) < 2 || started[0].cmd.Process.Pid == started[1].cmd.Process.Pid {
		t.Fatalf("calls did not get their own processes: %d started", len(started))
	}
	select {
	case <-started[0].done:
	case <-time.After(5 * time.Second):
		t.Fatal("a used process kept running")
	}

	// Non-ASCII text survives the stdin protocol: the runtime echoes the query in its error.
	response, err = bridge.call(psRequest{Tool: "get_app_state", App: "不存在的应用 café"})
	if err != nil || response.OK || !strings.Contains(response.Error, `appNotFound("不存在的应用 café")`) {
		t.Fatalf("non-ASCII query: %#v, %v", response, err)
	}

	// A spare that died while idle never read the request, so even an action falls back to the one-shot runtime.
	time.Sleep(3 * time.Second)
	spare := started[len(started)-1]
	_ = spare.cmd.Process.Kill()
	<-spare.done
	_, err = bridge.call(psRequest{Tool: "press_key", App: "不存在的应用", Key: "Return"})
	if err != nil {
		t.Fatalf("action after the spare died: %v", err)
	}
}

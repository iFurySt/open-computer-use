package main

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestBridgeRequestIsOneASCIILine(t *testing.T) {
	text := "café 中文 🙂"
	line, err := encodeBridgeRequest(psRequest{Tool: "type_text", App: "fixture", Text: text})
	if err != nil {
		t.Fatal(err)
	}
	if line[len(line)-1] != '\n' || strings.Count(string(line), "\n") != 1 {
		t.Fatalf("request is not one line: %q", line)
	}
	for _, b := range line {
		if b >= 0x80 {
			t.Fatalf("request has a non-ASCII byte: %q", line)
		}
	}
	var decoded psRequest
	if err := json.Unmarshal(line, &decoded); err != nil || decoded.Text != text {
		t.Fatalf("round trip = %q, %v", decoded.Text, err)
	}
}

func TestBridgeFallsBackWhenTheRuntimeCannotStart(t *testing.T) {
	bridge := &prewarmedBridge{start: func() (*bridgeProcess, error) { return nil, errors.New("no runtime") }}
	// A failed start never delivered the request, so the call goes to the one-shot runtime. Off Windows that
	// runtime reports itself unavailable, which proves the fallback ran.
	_, err := bridge.call(psRequest{Tool: "list_apps"})
	bridge.close()
	if err == nil {
		return
	}
	if !strings.Contains(err.Error(), "Windows") {
		t.Fatalf("unexpected fallback error: %v", err)
	}
}

type partialRequestPipe struct{ done chan struct{} }

func (p partialRequestPipe) Write(data []byte) (int, error) {
	return len(data) / 2, io.ErrClosedPipe
}
func (p partialRequestPipe) Close() error {
	close(p.done)
	return nil
}

func TestPrewarmedActionDoesNotRetryAfterPartialWrite(t *testing.T) {
	done := make(chan struct{})
	process := &bridgeProcess{stdin: partialRequestPipe{done}, done: done, dir: t.TempDir()}
	bridge := &prewarmedBridge{start: func() (*bridgeProcess, error) { return nil, errors.New("no spare needed") }}
	defer bridge.close()
	bridge.next = make(chan spareProcess, 1)
	bridge.next <- spareProcess{process: process}
	_, err := bridge.call(psRequest{Tool: "type_text", Text: "disposable fixture"})
	if err == nil || !strings.Contains(err.Error(), "may already have been delivered") {
		t.Fatalf("expected unknown outcome without retry, got %v", err)
	}
}

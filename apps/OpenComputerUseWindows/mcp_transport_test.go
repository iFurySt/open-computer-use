package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestMCPNotificationsDoNotDispatch(t *testing.T) {
	svc := newService()
	for _, method := range []string{"notifications/initialized", "notifications/cancelled", "notifications/unknown", "tools/call", "ping", "initialize"} {
		if got := handleMCPRequest(map[string]any{"jsonrpc": "2.0", "method": method}, svc); got != nil {
			t.Fatalf("notification %s answered: %v", method, got)
		}
	}
}

func TestMCPTransportRecoversAfterMalformedLine(t *testing.T) {
	var output bytes.Buffer
	input := "{broken\n" + `{"jsonrpc":"2.0","method":"unknown"}` + "\n" + `{"jsonrpc":"2.0","id":9007199254740993,"method":"ping"}` + "\n"
	if err := runMCP(strings.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 2 {
		t.Fatal(output.String())
	}
	if !strings.Contains(lines[0], "-32700") || !strings.Contains(lines[1], "9007199254740993") {
		t.Fatal(output.String())
	}
}

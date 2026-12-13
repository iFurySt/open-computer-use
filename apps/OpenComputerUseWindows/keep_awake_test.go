package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKeepAwakeOptions(t *testing.T) {
	unexpected := func(sleepOptions) (func(), error) { t.Fatal("unexpected acquisition"); return nil, nil }
	for _, args := range [][]string{{"--seconds"}, {"--seconds", "0"}, {"--seconds", "-1"}, {"--seconds", "1.5"}, {"--seconds", "4294967296"}, {"--seconds", "1", "extra"}, {"--other"}} {
		if err := runKeepAwake(args, io.Discard, unexpected); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
	var buf bytes.Buffer
	if err := runKeepAwake([]string{"--help"}, &buf, unexpected); err != nil || !strings.Contains(buf.String(), "--seconds") {
		t.Fatalf("help: %v %q", err, buf.String())
	}
	buf.Reset()
	t.Setenv("OPEN_COMPUTER_USE_KEEP_AWAKE", "1")
	if err := runCLI([]string{"mcp", "--help"}, &buf); err != nil || !strings.Contains(buf.String(), "OPEN_COMPUTER_USE_KEEP_AWAKE=1") {
		t.Fatal("missing MCP help")
	}
}

func TestKeepAwakeTimeout(t *testing.T) {
	releases := 0
	acquire := func(sleepOptions) (func(), error) { return func() { releases++ }, nil }
	var out bytes.Buffer
	if err := runKeepAwake([]string{"--seconds", "1"}, &out, acquire); err != nil || releases != 1 || !strings.Contains(out.String(), "Preventing") {
		t.Fatalf("timeout: %v, %d releases, output %q", err, releases, out.String())
	}
}

func TestSleepPreventionErrors(t *testing.T) {
	denied := errors.New("denied")
	fail := func(sleepOptions) (func(), error) { return nil, denied }
	var out bytes.Buffer
	if err := runKeepAwake(nil, &out, fail); !errors.Is(err, denied) || out.Len() != 0 {
		t.Fatalf("failed acquisition: %v, output %q", err, out.String())
	}
	released := false
	acquire := func(sleepOptions) (func(), error) { return func() { released = true }, nil }
	if err := runWithSleepPrevention(sleepOptions{idle: true}, acquire, func() error { return io.ErrUnexpectedEOF }); !errors.Is(err, io.ErrUnexpectedEOF) || !released {
		t.Fatalf("server error: %v, released %v", err, released)
	}
}

func TestMCPKeepAwakeConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OPEN_COMPUTER_USE_KEEP_AWAKE", "")
	t.Setenv("OPEN_COMPUTER_USE_CONFIG_FILE", "")
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", "")
	if ocuConfigPath() != filepath.Join(dir, ".config", "ocu", "config.json") || mcpSleepOptions().idle {
		t.Fatal("expected default home path and no request")
	}
	t.Setenv("XDG_CONFIG_HOME", dir)
	if ocuConfigPath() != filepath.Join(dir, "ocu", "config.json") {
		t.Fatal("XDG path")
	}
	file := filepath.Join(dir, "custom.json")
	t.Setenv("OPEN_COMPUTER_USE_CONFIG_FILE", file)
	for _, tc := range []struct {
		json, env string
		want      bool
	}{
		{`{}`, "", false},
		{`{"power":{"keepAwake":true},"image":{"format":"png"}}`, "", true},
		{`{"power":{"keepAwake":true}}`, "0", false},
		{`{"power":{"keepAwake":true}}`, "false", false},
		{`{"power":{"keepAwake":true}}`, "invalid", true},
		{`{"power":{"keepAwake":false}}`, "1", true},
		{`{"power":{"keepAwake":"true"}}`, "", false},
		{`{"power":{"keepAwake":1}}`, "", false},
		{`{"power":{"keepawake":true}}`, "", false},
		{`broken`, "", false},
		{`broken`, "true", true},
	} {
		if err := os.WriteFile(file, []byte(tc.json), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("OPEN_COMPUTER_USE_KEEP_AWAKE", tc.env)
		if got := mcpSleepOptions().idle; got != tc.want {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}

func TestLidOptions(t *testing.T) {
	file := filepath.Join(t.TempDir(), "power.json")
	t.Setenv("OPEN_COMPUTER_USE_CONFIG_FILE", file)
	t.Setenv("OPEN_COMPUTER_USE_KEEP_AWAKE", "")
	t.Setenv("OPEN_COMPUTER_USE_PREVENT_LID_SLEEP", "")
	if mcpSleepOptions().lid {
		t.Fatal("lid prevention must default to off")
	}
	if err := os.WriteFile(file, []byte(`{"power":{"preventLidSleep":true,"keepAwake":"bad"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if mcpSleepOptions() != (sleepOptions{lid: true}) {
		t.Fatal("lid-only request")
	}
	t.Setenv("OPEN_COMPUTER_USE_PREVENT_LID_SLEEP", "0")
	t.Setenv("OPEN_COMPUTER_USE_KEEP_AWAKE", "1")
	if mcpSleepOptions() != (sleepOptions{idle: true}) {
		t.Fatal("explicit lid opt-out")
	}
	t.Setenv("OPEN_COMPUTER_USE_PREVENT_LID_SLEEP", "true")
	if mcpSleepOptions() != (sleepOptions{idle: true, lid: true}) {
		t.Fatal("combined request")
	}

	denied := errors.New("denied")
	calls := 0
	acquire := func(options sleepOptions) (func(), error) {
		calls++
		if !options.lid || !options.idle {
			t.Fatalf("incomplete request %+v", options)
		}
		return nil, denied
	}
	for _, args := range [][]string{{"--prevent-lid-sleep"}, {"--seconds", "2", "--prevent-lid-sleep"}, {"--prevent-lid-sleep", "--seconds", "2"}} {
		if err := runKeepAwake(args, io.Discard, acquire); !errors.Is(err, denied) {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"--prevent-lid-sleep", "--prevent-lid-sleep"}, {"--seconds", "1", "--seconds", "1"}} {
		if err := runKeepAwake(args, io.Discard, acquire); err == nil {
			t.Fatal("accepted duplicate flags")
		}
	}
	if calls != 3 {
		t.Fatalf("unexpected acquisitions: %d", calls)
	}
}

package main

// Internal clipboard helpers used by paste.go: wl-paste / wl-copy on Wayland
// when installed, otherwise the in-process X11 CLIPBOARD selection (clipboard_x11.go).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

func readClipboard() (string, error) {
	if path, ok := waylandClipboardTool("wl-paste"); ok {
		return wlPaste(path)
	}
	return clipboardX.read()
}

func waylandClipboardTool(name string) (string, bool) {
	if !isWaylandSession() {
		return "", false
	}
	path, err := exec.LookPath(name)
	return path, err == nil
}

// pipeGrace bounds how long output still in a pipe may take after the tool exits.
const pipeGrace = 100 * time.Millisecond

// wlRun runs a wl-clipboard tool with stderr in a temp file: wl-copy forks a
// background server that inherits stdio, so a stderr pipe would never reach EOF.
func wlRun(cmd *exec.Cmd, output bool) ([]byte, string, error) {
	errFile, err := os.CreateTemp("", "ocu-wl-*")
	if err != nil {
		return nil, "", err
	}
	defer os.Remove(errFile.Name())
	defer errFile.Close()
	cmd.Stderr, cmd.WaitDelay = errFile, pipeGrace
	var out []byte
	if output {
		out, err = cmd.Output()
	} else {
		err = cmd.Run()
	}
	_, _ = errFile.Seek(0, io.SeekStart)
	stderr, _ := io.ReadAll(io.LimitReader(errFile, 4096))
	return out, strings.TrimSpace(string(stderr)), err
}

func wlPaste(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), clipboardWait)
	defer cancel()
	out, stderr, err := wlRun(exec.CommandContext(ctx, path, "--no-newline", "--type", "text"), true)
	switch {
	case err == nil:
		return string(out), nil
	case ctx.Err() != nil:
		return "", errors.New("wl-paste did not answer: the clipboard owner may be stopped")
	case strings.Contains(stderr, "Nothing is copied") || strings.Contains(stderr, "No selection") ||
		strings.Contains(stderr, "not available as requested type") || strings.Contains(stderr, "No suitable type of content copied"):
		return "", nil
	}
	return "", fmt.Errorf("wl-paste failed: %s", defaultString(stderr, err.Error()))
}

func wlCopy(path, text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), clipboardWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, path)
	cmd.Stdin = strings.NewReader(text)
	if _, stderr, err := wlRun(cmd, false); err != nil {
		if ctx.Err() != nil {
			return uncertain("wl-copy did not finish in time; the clipboard may or may not hold the text")
		}
		return fmt.Errorf("wl-copy failed: %s", defaultString(stderr, err.Error()))
	}
	return nil
}

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// A one-shot runtime pays PowerShell startup and the C# type compilation on
// every call, about a second. The bridge starts the next runtime process ahead
// of time in -Serve mode, so a call only waits for its own work. Each process
// still answers exactly one operation: UI Automation caches each window's
// provider for the life of the client process, and a provider lookup that
// timed out once (an app busy at that moment) would otherwise leave every
// later call seeing a bare HWND pane instead of the app's real controls.

const (
	bridgeResponsePrefix = "\x1eOCU "
	bridgeCallTimeout    = 30 * time.Second
	bridgeStartTimeout   = 30 * time.Second
)

var errBridgeDied = errors.New("Windows runtime process exited")

type prewarmedBridge struct {
	mu sync.Mutex
	// next delivers the prewarmed process for the next call.
	next chan spareProcess
	// start launches a runtime process; replaced in tests.
	start func() (*bridgeProcess, error)
}

type spareProcess struct {
	process *bridgeProcess
	err     error
}

type bridgeProcess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan string
	stderr *lockedBuffer
	dir    string
	done   chan struct{}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() < 64*1024 {
		b.buf.Write(p)
	}
	return len(p), nil
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

func envFlagEnabled(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func (b *prewarmedBridge) prewarm() {
	next := make(chan spareProcess, 1)
	b.next = next
	go func() {
		process, err := b.start()
		next <- spareProcess{process: process, err: err}
	}()
}

// close stops the prewarmed process, if any.
func (b *prewarmedBridge) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.next != nil {
		if spare := <-b.next; spare.process != nil {
			spare.process.stop()
		}
		b.next = nil
	}
}

func (b *prewarmedBridge) call(request psRequest) (*psResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.next == nil {
		b.prewarm()
	}
	spare := <-b.next
	b.prewarm()
	if spare.err != nil {
		// The runtime never saw the request, so the one-shot path is safe for any tool.
		return runPowerShell(request)
	}
	process := spare.process
	defer process.stop()

	line, err := encodeBridgeRequest(request)
	if err != nil {
		return nil, err
	}
	select {
	case <-process.done:
		// This process exited before we attempted any write.
		return runPowerShell(request)
	default:
	}
	output, err := process.exchange(line, bridgeCallTimeout)
	if err != nil {
		readOnly := request.Tool == "list_apps" || request.Tool == "list_windows" || request.Tool == "get_app_state"
		if errors.Is(err, errBridgeTimeout) {
			if !readOnly {
				return nil, errors.New("Windows runtime timed out after 30s; the " + request.Tool + " action may already have been delivered. Run get_app_state before retrying it.")
			}
			return nil, errors.New("Windows runtime timed out after 30s")
		}
		if readOnly {
			return runPowerShell(request)
		}
		return nil, fmt.Errorf("Windows runtime failed during %s; the action may already have been delivered. Run get_app_state before retrying it: %v", request.Tool, err)
	}

	var response psResponse
	if err := json.Unmarshal([]byte(output), &response); err != nil {
		return nil, fmt.Errorf("Windows runtime returned invalid JSON: %w: %s", err, output)
	}
	return &response, nil
}

var errBridgeTimeout = errors.New("Windows runtime call timed out")

func (p *bridgeProcess) exchange(line []byte, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	written := make(chan error, 1)
	go func() {
		n, err := p.stdin.Write(line)
		if err == nil && n != len(line) {
			err = io.ErrShortWrite
		}
		written <- err
	}()
	select {
	case err := <-written:
		if err != nil {
			return "", err
		}
	case <-timer.C:
		return "", errBridgeTimeout
	}
	return p.nextResponse(time.Until(deadline))
}

func (p *bridgeProcess) nextResponse(timeout time.Duration) (string, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case response, ok := <-p.lines:
		if !ok {
			return "", p.exitError(errBridgeDied)
		}
		return response, nil
	case <-timer.C:
		return "", errBridgeTimeout
	}
}

func (p *bridgeProcess) exitError(err error) error {
	if text := p.stderr.String(); text != "" {
		return fmt.Errorf("%w: %s", err, text)
	}
	return err
}

func (p *bridgeProcess) stop() {
	_ = p.stdin.Close()
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		<-p.done
	}
	_ = os.RemoveAll(p.dir)
}

func startBridgeProcess() (*bridgeProcess, error) {
	dir, err := os.MkdirTemp("", "open-computer-use-windows-*")
	if err != nil {
		return nil, err
	}
	scriptPath := filepath.Join(dir, "runtime.ps1")
	if err := os.WriteFile(scriptPath, []byte(windowsRuntimeScript), 0o600); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath, "-Serve")
	hideConsoleWindow(cmd)
	return launchBridgeProcess(cmd, dir)
}

// launchBridgeProcess starts cmd and waits for its ready line.
func launchBridgeProcess(cmd *exec.Cmd, dir string) (*bridgeProcess, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	stderr := &lockedBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	process := &bridgeProcess{cmd: cmd, stdin: stdin, lines: make(chan string, 1), stderr: stderr, dir: dir, done: make(chan struct{})}
	go func() {
		process.readResponses(stdout)
		_ = cmd.Wait()
		close(process.done)
	}()
	ready, err := process.nextResponse(bridgeStartTimeout)
	if err != nil || !strings.Contains(ready, `"ready":true`) {
		process.stop()
		if err == nil {
			err = fmt.Errorf("unexpected first line %q", ready)
		}
		return nil, err
	}
	return process, nil
}

// readResponses forwards response lines and drops anything else the runtime
// prints. Screenshot lines can be several megabytes, so lines are unbounded.
func (p *bridgeProcess) readResponses(stdout io.Reader) {
	defer close(p.lines)
	reader := bufio.NewReaderSize(stdout, 1<<20)
	for {
		line, err := reader.ReadString('\n')
		if trimmed := strings.TrimRight(line, "\r\n"); strings.HasPrefix(trimmed, bridgeResponsePrefix) {
			p.lines <- strings.TrimPrefix(trimmed, bridgeResponsePrefix)
		}
		if err != nil {
			return
		}
	}
}

// encodeBridgeRequest renders the request as one ASCII line, escaping
// non-ASCII text so console code pages cannot alter it.
func encodeBridgeRequest(request psRequest) ([]byte, error) {
	data, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.Grow(len(data) + 16)
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		switch {
		case r < utf8.RuneSelf:
			out.WriteByte(data[0])
		case r > 0xFFFF:
			r1, r2 := utf16Surrogates(r)
			fmt.Fprintf(&out, `\u%04x\u%04x`, r1, r2)
		default:
			fmt.Fprintf(&out, `\u%04x`, r)
		}
		data = data[size:]
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

func utf16Surrogates(r rune) (rune, rune) {
	r -= 0x10000
	return 0xD800 + (r>>10)&0x3FF, 0xDC00 + r&0x3FF
}

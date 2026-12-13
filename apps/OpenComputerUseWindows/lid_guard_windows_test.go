package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWindowsLidSharedHandles(t *testing.T) {
	s, f := fakeSession(t)
	dir := filepath.Dir(s.journal)
	err := holdWindowsPlan(dir, s, func() error {
		err := holdWindowsPlan(dir, s, func() error { return nil })
		if err != nil {
			return err
		}
		if f.current != tempID || f.removals != 0 {
			return errors.New("restored while another holder was live")
		}
		return denied
	})
	if !errors.Is(err, denied) || f.current != originalID || f.removals != 1 || f.copies != 1 {
		t.Fatalf("lease cleanup: %v, %+v", err, f)
	}
}

// Only on an ephemeral Windows runner or by explicit local opt-in. No writes
// are made to the original plan. Exercise the production CLI and guardian.
func TestWindowsLidGuardRoundTrip(t *testing.T) {
	hosted := os.Getenv("GITHUB_ACTIONS") == "true" && os.Getenv("RUNNER_ENVIRONMENT") == "github-hosted"
	if !hosted && os.Getenv("OPEN_COMPUTER_USE_TEST_LID_SLEEP") != "1" {
		t.Skip("requires an isolated Windows power session")
	}
	p, err := systemPlans()
	if err != nil {
		t.Fatal(err)
	}
	original, err := p.active()
	if err != nil {
		t.Fatal(err)
	}
	actions, err := p.actions(original)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) || errors.Is(err, syscall.Errno(50)) {
		t.Skipf("no lid settings on this runner: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	exe := filepath.Join(dir, "ocu.exe")
	if output, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, output)
	}
	t.Setenv("LOCALAPPDATA", dir)
	journal := filepath.Join(dir, "OpenComputerUse", "Power", "session.json")
	s := lidSession{p, journal}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	defer func() {
		if err := recoverLidPlan(); err != nil {
			t.Error(err)
		}
	}()
	start := func() *exec.Cmd {
		t.Helper()
		cmd := exec.CommandContext(ctx, exe, "keep-awake", "--prevent-lid-sleep", "--seconds", "40")
		cmd.Stderr = os.Stderr
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(stdout).ReadString('\n')
		if err != nil || !strings.Contains(line, "lid protection") {
			cmd.Process.Kill()
			cmd.Wait()
			t.Fatalf("CLI failed: %v %q", err, line)
		}
		return cmd
	}
	first := start()
	defer func() {
		if first.ProcessState == nil {
			first.Process.Kill()
			first.Wait()
		}
	}()
	active, err := p.active()
	if err != nil {
		t.Fatal(err)
	}
	if actions != ([2]uint32{}) && active == original {
		t.Fatal("original plan still active")
	}
	if err := s.verify(active); err != nil {
		t.Fatal(err)
	}
	second := start()
	defer func() {
		if second.ProcessState == nil {
			second.Process.Kill()
			second.Wait()
		}
	}()
	first.Process.Kill()
	first.Wait()
	if err := s.verify(active); err != nil {
		t.Fatal(err)
	}
	second.Process.Kill()
	second.Wait()
	for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(journal); errors.Is(err, os.ErrNotExist) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := s.checkActive(original); err != nil {
		t.Fatal(err)
	}
	if got, err := p.actions(original); err != nil || got != actions {
		t.Fatalf("original plan changed: %v %v", got, err)
	}
	if _, err := os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("power plan cleanup incomplete")
	}
	fmt.Printf("Windows lid guard round trip passed, temporary plan used: %t\n", active != original)
}

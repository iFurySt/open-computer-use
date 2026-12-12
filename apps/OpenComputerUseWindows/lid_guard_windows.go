package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

const lidGuardArg = "--internal-windows-lid-guard"

// Every client has a separate console-less guard. The parent's pipe is the
// lease: EOF also arrives on abrupt termination. No PID files or service.
func startLidGuard() (func(), error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, lidGuardArg)
	hideConsoleWindow(cmd)
	cmd.Stderr = os.Stderr
	lifetime, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	ready, err := cmd.StdoutPipe()
	if err != nil {
		lifetime.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}

	started := make(chan bool, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		var reply [1]byte
		_, err := io.ReadFull(ready, reply[:])
		ok := err == nil && reply[0] == 1
		started <- ok
		if err := cmd.Wait(); err != nil && ok {
			fmt.Fprintf(os.Stderr, "Windows lid guard failed (%v); checking power plan recovery\n", err)
			if err := recoverLidPlan(); err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
		}
	}()
	select {
	case ok := <-started:
		if !ok {
			lifetime.Close()
			return nil, errors.New("Windows lid guard did not confirm protection")
		}
	case <-time.After(15 * time.Second):
		lifetime.Close()
		return nil, errors.New("timed out waiting for Windows lid guard")
	}
	return func() {
		lifetime.Close()
		select {
		case <-finished:
		case <-time.After(10 * time.Second):
			fmt.Fprintln(os.Stderr, "Windows power plan cleanup is still pending")
		}
	}, nil
}

func lidDirectory() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "OpenComputerUse", "Power"), nil
}

// Windows closes every shared handle on process death. An exclusive probe
// under the gate tells us whether any other instance still holds the plan.
func lidFile(dir, name string, share uint32) (syscall.Handle, error) {
	path, err := syscall.UTF16PtrFromString(filepath.Join(dir, name))
	if err != nil {
		return syscall.InvalidHandle, err
	}
	return syscall.CreateFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, share, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
}

func withLidGate(dir string, fn func(hasPeers bool) error) error {
	const sharingViolation = syscall.Errno(32)
	deadline := time.Now().Add(8 * time.Second)
	for {
		gate, err := lidFile(dir, "gate", 0)
		if err == nil {
			defer syscall.CloseHandle(gate)
			break
		}
		if !errors.Is(err, sharingViolation) || time.Now().After(deadline) {
			return fmt.Errorf("power plan gate: %w", err)
		}
		time.Sleep(40 * time.Millisecond)
	}
	probe, err := lidFile(dir, "holders", 0)
	if errors.Is(err, sharingViolation) {
		return fn(true)
	}
	if err != nil {
		return err
	}
	syscall.CloseHandle(probe)
	return fn(false)
}

func holdWindowsPlan(dir string, s lidSession, wait func() error) error {
	var member syscall.Handle
	err := withLidGate(dir, func(join bool) error {
		var err error
		member, err = lidFile(dir, "holders", syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE)
		if err != nil {
			return err
		}
		if err = s.begin(join); err != nil {
			syscall.CloseHandle(member)
		}
		return err
	})
	if err != nil {
		return err
	}
	err = wait()
	syscall.CloseHandle(member)
	return errors.Join(err, withLidGate(dir, func(others bool) error {
		if others {
			return nil
		}
		return s.restore()
	}))
}

func runLidGuard() error {
	if kind, err := syscall.GetFileType(syscall.Handle(os.Stdin.Fd())); err != nil || kind != syscall.FILE_TYPE_PIPE {
		return errors.New("lid guard requires a parent pipe")
	}
	dir, err := lidDirectory()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	plans, err := systemPlans()
	if err != nil {
		return err
	}
	return holdWindowsPlan(dir, lidSession{plans, filepath.Join(dir, "session.json")}, func() error {
		if _, err := os.Stdout.Write([]byte{1}); err != nil {
			return err
		}
		var b [1]byte
		os.Stdin.Read(b[:]) // EOF or a broken pipe both mean the parent is gone.
		return nil
	})
}

func recoverLidPlan() error {
	dir, err := lidDirectory()
	if err != nil {
		return err
	}
	journal := filepath.Join(dir, "session.json")
	if _, err := os.Stat(journal); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	return withLidGate(dir, func(live bool) error {
		if live {
			return nil
		}
		plans, err := systemPlans()
		if err != nil {
			return err
		}
		return (lidSession{plans, journal}).restore()
	})
}

func powerStartup(args []string) (bool, error) {
	if len(args) == 1 && args[0] == lidGuardArg {
		return true, runLidGuard()
	}
	// Retry an interrupted cleanup even if the lid option has since been disabled.
	if len(args) > 0 && (args[0] == "mcp" || args[0] == "keep-awake" || args[0] == "doctor") &&
		!(len(args) > 1 && (args[1] == "--help" || args[1] == "-h")) {
		if err := recoverLidPlan(); err != nil {
			fmt.Fprintf(os.Stderr, "Cannot recover OCU power plan: %v\n", err)
		}
	}
	return false, nil
}

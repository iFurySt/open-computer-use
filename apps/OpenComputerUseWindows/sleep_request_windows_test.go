package main

import (
	"runtime"
	"syscall"
	"testing"
)

// Setting a new state returns the old flags. Inspect them on the same thread
// and put the test runner back in its original state even on failure.
func TestSleepRequestWindowsState(t *testing.T) {
	const continuous = 0x80000000
	setState := syscall.NewLazyDLL("kernel32.dll").NewProc("SetThreadExecutionState")
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	original, _, err := setState.Call(continuous)
	if original == 0 {
		t.Fatal(err)
	}
	defer setState.Call(continuous | original)

	release, err := acquireSleepRequest(sleepOptions{idle: true})
	if err != nil {
		t.Fatal(err)
	}
	active, _, _ := setState.Call(continuous | 1)
	release()
	restored, _, _ := setState.Call(continuous)
	if active != continuous|1 || restored != continuous {
		t.Fatalf("expected only system required during request and no flags after, got %#x and %#x", active, restored)
	}
}

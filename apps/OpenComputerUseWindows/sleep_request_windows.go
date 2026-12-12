package main

import (
	"fmt"
	"runtime"
	"syscall"
)

func acquireSleepRequest(options sleepOptions) (func(), error) {
	releaseLid := func() {}
	if options.lid {
		var err error
		releaseLid, err = startLidGuard()
		if err != nil {
			return nil, err
		}
		if !options.idle {
			return releaseLid, nil
		}
	}
	const (
		continuous     = 0x80000000
		systemRequired = 0x00000001
	)
	setState := syscall.NewLazyDLL("kernel32.dll").NewProc("SetThreadExecutionState")
	// Execution state belongs to the calling OS thread, even while Go blocks on stdin.
	runtime.LockOSThread()
	previous, _, err := setState.Call(continuous | systemRequired)
	if previous == 0 {
		runtime.UnlockOSThread()
		releaseLid()
		return nil, fmt.Errorf("SetThreadExecutionState failed: %w", err)
	}
	return func() {
		setState.Call(continuous | previous)
		runtime.UnlockOSThread()
		releaseLid()
	}, nil
}

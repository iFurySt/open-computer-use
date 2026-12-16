package main

import (
	"context"
	"golang.org/x/sys/windows"
	"time"
	"unsafe"
)

var lastInput = windows.NewLazySystemDLL("user32.dll").NewProc("GetLastInputInfo")
var tickCount = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetTickCount")

func (*windowsDesktop) CheckInputSource(context.Context) error { return lastInput.Find() }

func (*windowsDesktop) InputAge(ctx context.Context) (time.Duration, error) {
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	var info struct{ Size, Tick uint32 }
	info.Size = uint32(unsafe.Sizeof(info))
	ok, _, err := lastInput.Call(uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return 0, err
	}
	now, _, _ := tickCount.Call()
	// DWORD subtraction also handles wraparound. Reject a future or ambiguous timestamp.
	age := uint32(now) - info.Tick
	if age > 1<<31-1 {
		return 0, windows.ERROR_INVALID_DATA
	}
	return time.Duration(age) * time.Millisecond, nil
}

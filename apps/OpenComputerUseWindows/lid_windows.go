package main

import (
	"fmt"
	"path/filepath"
	"syscall"
	"unsafe"
)

// Windows treats closing the lid as an explicit power action. Execution
// requests cannot override it. Inspect both power sources without modifying
// the user's power plan, including when the process is killed.
func checkLidPolicy() error {
	var dir [syscall.MAX_PATH + 1]uint16
	n, _, err := syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW").Call(
		uintptr(unsafe.Pointer(&dir[0])), uintptr(len(dir)))
	if n == 0 || n >= uintptr(len(dir)) {
		return fmt.Errorf("cannot locate system power APIs: %v", err)
	}
	dll := syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(dir[:]), "powrprof.dll"))
	active := dll.NewProc("PowerGetActiveScheme")
	if err := active.Find(); err != nil {
		return err
	}
	var scheme uintptr
	code, _, _ := active.Call(0, uintptr(unsafe.Pointer(&scheme)))
	if code != 0 {
		return fmt.Errorf("PowerGetActiveScheme: %w", syscall.Errno(code))
	}
	defer syscall.LocalFree(syscall.Handle(scheme))

	// GUID_SYSTEM_BUTTON_SUBGROUP and GUID_LIDCLOSE_ACTION.
	group := syscall.GUID{Data1: 0x4f971e89, Data2: 0xeebd, Data3: 0x4455, Data4: [8]byte{0xa8, 0xde, 0x9e, 0x59, 0x04, 0x0e, 0x73, 0x47}}
	lid := syscall.GUID{Data1: 0x5ca83367, Data2: 0x6e45, Data3: 0x459f, Data4: [8]byte{0xa2, 0x7b, 0x47, 0x6b, 0x1d, 0x01, 0xc9, 0x36}}
	return verifyLidActions(func(source string) (uint32, error) {
		read := dll.NewProc("PowerRead" + source + "ValueIndex")
		if err := read.Find(); err != nil {
			return 0, err
		}
		var action uint32
		code, _, _ := read.Call(0, scheme, uintptr(unsafe.Pointer(&group)), uintptr(unsafe.Pointer(&lid)), uintptr(unsafe.Pointer(&action)))
		if code != 0 {
			return 0, syscall.Errno(code)
		}
		return action, nil
	})
}

package main

import (
	"fmt"
	"path/filepath"
	"syscall"
	"unsafe"
)

// Load the system DLL by full path, independent of the MCP host's working directory.
func systemPlans() (windowsPlans, error) {
	var dir [syscall.MAX_PATH + 1]uint16
	n, _, err := syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW").Call(
		uintptr(unsafe.Pointer(&dir[0])), uintptr(len(dir)))
	if n == 0 || n >= uintptr(len(dir)) {
		return windowsPlans{}, fmt.Errorf("cannot locate system power APIs: %v", err)
	}
	dll := syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(dir[:]), "powrprof.dll"))
	for _, name := range []string{"PowerGetActiveScheme", "PowerDuplicateScheme", "PowerReadFriendlyName", "PowerWriteFriendlyName",
		"PowerReadACValueIndex", "PowerReadDCValueIndex", "PowerWriteACValueIndex", "PowerWriteDCValueIndex",
		"PowerSetActiveScheme", "PowerDeleteScheme", "PowerSettingAccessCheck"} {
		if err := dll.NewProc(name).Find(); err != nil {
			return windowsPlans{}, err
		}
	}
	return windowsPlans{dll}, nil
}

type windowsPlans struct{ *syscall.LazyDLL }

// GUID_SYSTEM_BUTTON_SUBGROUP and GUID_LIDCLOSE_ACTION.
var buttonGroup = syscall.GUID{Data1: 0x4f971e89, Data2: 0xeebd, Data3: 0x4455, Data4: [8]byte{0xa8, 0xde, 0x9e, 0x59, 0x04, 0x0e, 0x73, 0x47}}
var lidAction = syscall.GUID{Data1: 0x5ca83367, Data2: 0x6e45, Data3: 0x459f, Data4: [8]byte{0xa2, 0x7b, 0x47, 0x6b, 0x1d, 0x01, 0xc9, 0x36}}

func powerError(op string, code uintptr) error {
	if code == 0 {
		return nil
	}
	return fmt.Errorf("%s: %w", op, syscall.Errno(code))
}

func copySchemeID(id *schemeID, op string, code uintptr) (schemeID, error) {
	if err := powerError(op, code); err != nil {
		return schemeID{}, err
	}
	if id == nil {
		return schemeID{}, fmt.Errorf("%s returned no GUID", op)
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(id)))
	return *id, nil
}

func (p windowsPlans) active() (schemeID, error) {
	var id *schemeID
	code, _, _ := p.NewProc("PowerGetActiveScheme").Call(0, uintptr(unsafe.Pointer(&id)))
	return copySchemeID(id, "PowerGetActiveScheme", code)
}

func (p windowsPlans) duplicate(src schemeID) (schemeID, error) {
	var id *schemeID
	code, _, _ := p.NewProc("PowerDuplicateScheme").Call(0, uintptr(unsafe.Pointer(&src)), uintptr(unsafe.Pointer(&id)))
	return copySchemeID(id, "PowerDuplicateScheme", code)
}

func (p windowsPlans) actions(id schemeID) ([2]uint32, error) {
	var values [2]uint32
	for i, op := range []string{"PowerReadACValueIndex", "PowerReadDCValueIndex"} {
		// ACCESS_AC_POWER_SETTING_INDEX and ACCESS_DC_POWER_SETTING_INDEX.
		// A scheme value alone does not establish the effective group policy.
		code, _, _ := p.NewProc("PowerSettingAccessCheck").Call(uintptr(i), uintptr(unsafe.Pointer(&lidAction)))
		if err := powerError("PowerSettingAccessCheck", code); err != nil {
			return values, err
		}
		code, _, _ = p.NewProc(op).Call(0, uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&buttonGroup)), uintptr(unsafe.Pointer(&lidAction)), uintptr(unsafe.Pointer(&values[i])))
		if err := powerError(op, code); err != nil {
			return values, err
		}
	}
	return values, nil
}

func (p windowsPlans) disableLid(id schemeID) error {
	for _, op := range []string{"PowerWriteACValueIndex", "PowerWriteDCValueIndex"} {
		code, _, _ := p.NewProc(op).Call(0, uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&buttonGroup)), uintptr(unsafe.Pointer(&lidAction)), 0)
		if err := powerError(op, code); err != nil {
			return err
		}
	}
	return nil
}

func (p windowsPlans) name(id schemeID) (string, error) {
	var data [256]uint16
	size := uint32(unsafe.Sizeof(data))
	code, _, _ := p.NewProc("PowerReadFriendlyName").Call(0, uintptr(unsafe.Pointer(&id)), 0, 0, uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&size)))
	return syscall.UTF16ToString(data[:]), powerError("PowerReadFriendlyName", code)
}

func (p windowsPlans) rename(id schemeID, name string) error {
	data, err := syscall.UTF16FromString(name)
	if err != nil {
		return err
	}
	code, _, _ := p.NewProc("PowerWriteFriendlyName").Call(0, uintptr(unsafe.Pointer(&id)), 0, 0, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2))
	return powerError("PowerWriteFriendlyName", code)
}

func (p windowsPlans) activate(id schemeID) error {
	code, _, _ := p.NewProc("PowerSetActiveScheme").Call(0, uintptr(unsafe.Pointer(&id)))
	return powerError("PowerSetActiveScheme", code)
}

func (p windowsPlans) remove(id schemeID) error {
	code, _, _ := p.NewProc("PowerDeleteScheme").Call(0, uintptr(unsafe.Pointer(&id)))
	return powerError("PowerDeleteScheme", code)
}

//go:build windows

package autostart

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

const (
	runKey    = `Software\Microsoft\Windows\CurrentVersion\Run`
	valueName = "CouchMote"
)

var (
	advapi32            = syscall.NewLazyDLL("advapi32.dll")
	procRegCreateKeyExW = advapi32.NewProc("RegCreateKeyExW")
	procRegSetValueExW  = advapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW = advapi32.NewProc("RegDeleteValueW")
)

// PlanFor describes the entry Install would write.
func PlanFor(exe string) (Plan, error) {
	command, err := WindowsCommand(exe)
	if err != nil {
		return Plan{}, err
	}
	return Plan{
		Mechanism: "Per-user startup entry in the Windows registry",
		Location:  `HKEY_CURRENT_USER\` + runKey + ` (value "` + valueName + `")`,
		Command:   command,
	}, nil
}

func openRunKey(access uint32) (syscall.Handle, error) {
	var key syscall.Handle
	subkey, _ := syscall.UTF16PtrFromString(runKey)
	r, _, _ := procRegCreateKeyExW.Call(
		uintptr(syscall.HKEY_CURRENT_USER),
		uintptr(unsafe.Pointer(subkey)),
		0, 0, 0,
		uintptr(access),
		0,
		uintptr(unsafe.Pointer(&key)),
		0)
	if r != 0 {
		return 0, fmt.Errorf("open HKCU\\%s: %w", runKey, syscall.Errno(r))
	}
	return key, nil
}

// Install writes the startup entry.
func Install(exe string) error {
	command, err := WindowsCommand(exe)
	if err != nil {
		return err
	}
	key, err := openRunKey(syscall.KEY_SET_VALUE)
	if err != nil {
		return err
	}
	defer syscall.RegCloseKey(key)
	name, _ := syscall.UTF16PtrFromString(valueName)
	data, _ := syscall.UTF16FromString(command)
	r, _, _ := procRegSetValueExW.Call(
		uintptr(key),
		uintptr(unsafe.Pointer(name)),
		0,
		syscall.REG_SZ,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)*2))
	if r != 0 {
		return fmt.Errorf("write startup entry: %w", syscall.Errno(r))
	}
	return nil
}

// Uninstall removes the startup entry; a missing entry is fine.
func Uninstall() error {
	key, err := openRunKey(syscall.KEY_SET_VALUE)
	if err != nil {
		return err
	}
	defer syscall.RegCloseKey(key)
	name, _ := syscall.UTF16PtrFromString(valueName)
	r, _, _ := procRegDeleteValueW.Call(uintptr(key), uintptr(unsafe.Pointer(name)))
	if r != 0 && !errors.Is(syscall.Errno(r), syscall.ERROR_FILE_NOT_FOUND) {
		return fmt.Errorf("remove startup entry: %w", syscall.Errno(r))
	}
	return nil
}

// Installed returns the current startup command, if any.
func Installed() (string, bool) {
	key, err := openRunKey(syscall.KEY_QUERY_VALUE)
	if err != nil {
		return "", false
	}
	defer syscall.RegCloseKey(key)
	name, _ := syscall.UTF16PtrFromString(valueName)
	var kind, size uint32
	if syscall.RegQueryValueEx(key, name, nil, &kind, nil, &size) != nil || kind != syscall.REG_SZ || size < 2 {
		return "", false
	}
	buf := make([]uint16, size/2)
	if syscall.RegQueryValueEx(key, name, nil, &kind, (*byte)(unsafe.Pointer(&buf[0])), &size) != nil {
		return "", false
	}
	return syscall.UTF16ToString(buf), true
}

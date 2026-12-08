package main

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")
var moveFileEx = kernel.NewProc("MoveFileExW")
var shellExecute = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")
var messageBox = syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")

func replace(from, to string) error {
	a, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := syscall.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	r, _, e := moveFileEx.Call(uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(b)), 1|8)
	if r == 0 {
		return e
	}
	return nil
}

func takeLock(path string) (func(), error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, fmt.Errorf("Datenordner nicht exklusiv geöffnet (Bot läuft evtl. bereits): %w", err)
	}
	return func() { _ = syscall.CloseHandle(h) }, nil
}

// openDashboard opens a URL in the default browser or a folder in Explorer.
func openDashboard(path string) error {
	verb, _ := syscall.UTF16PtrFromString("open")
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	r, _, _ := shellExecute.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(p)), 0, 0, 1)
	if r <= 32 {
		return fmt.Errorf("Browser konnte nicht gestartet werden (Code %d)", r)
	}
	return nil
}

func defaultDir() (string, error) {
	d := os.Getenv("LOCALAPPDATA")
	if d == "" {
		return os.UserConfigDir()
	}
	return d, nil
}

// fatal shows the error in a Windows dialog: the GUI build has no console.
func fatal(err error) {
	title, _ := syscall.UTF16PtrFromString("Solana Paper Desk")
	text, _ := syscall.UTF16PtrFromString(err.Error())
	_, _, _ = messageBox.Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), 0x10) // MB_ICONERROR
	os.Exit(1)
}

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const runValue = "SolanaPaperDesk"

func autostartEnabled() (on, supported bool) {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false, true
	}
	defer k.Close()
	v, _, err := k.GetStringValue(runValue)
	exe, _ := os.Executable()
	return err == nil && strings.Contains(strings.ToLower(v), strings.ToLower(exe)), true
}

// setAutostart registers the EXE for the current user (no admin rights).
func setAutostart(on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		if err := k.DeleteValue(runValue); err != nil && err != registry.ErrNotExist {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue(runValue, `"`+exe+`" -no-browser`)
}

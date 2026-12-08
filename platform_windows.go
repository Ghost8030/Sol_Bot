package main

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")
var moveFileEx = kernel.NewProc("MoveFileExW")
var shellExecute = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")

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
func waitOnError() {
	fmt.Fprintln(os.Stderr, "Enter drücken zum Schliessen.")
	var x [1]byte
	_, _ = os.Stdin.Read(x[:])
}

func init() { _, _, _ = kernel.NewProc("SetConsoleOutputCP").Call(65001) }

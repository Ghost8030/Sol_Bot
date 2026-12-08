//go:build !windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

func defaultDir() (string, error) { return os.UserConfigDir() }
func replace(a, b string) error   { return os.Rename(a, b) }
func openDashboard(path string) error {
	cmd := "xdg-open"
	if runtime.GOOS == "darwin" {
		cmd = "open"
	}
	return exec.Command(cmd, path).Start()
}
func takeLock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}
func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}

// No tray outside Windows: run until Ctrl+C.
func withTray(ctx context.Context, cancel context.CancelFunc, dir string, done <-chan error) error {
	return <-done
}
func autostartEnabled() (on, supported bool) { return false, false }
func setAutostart(bool) error                { return errors.New("Autostart nur unter Windows") }

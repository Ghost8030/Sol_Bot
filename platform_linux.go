package main

import (
	"os"
	"os/exec"
	"syscall"
)

func defaultDir() (string, error)     { return os.UserConfigDir() }
func replace(a, b string) error       { return os.Rename(a, b) }
func openDashboard(path string) error { return exec.Command("xdg-open", path).Start() }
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
func waitOnError() {}

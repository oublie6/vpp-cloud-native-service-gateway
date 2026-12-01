package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// The lock coordinates only cooperating local operators. It is not a fence
// against the legacy agent or any other external writer.
func lockDeviceSocket(socket string) (string, func(), error) {
	path, err := filepath.Abs(socket)
	if err != nil {
		return "", nil, err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", nil, err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return "", nil, fmt.Errorf("device path is not a Unix socket")
	}
	f, err := os.OpenFile(path+".operator.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return "", nil, fmt.Errorf("device writer lock: %w", err)
	}
	return path, func() { _ = f.Close() }, nil
}

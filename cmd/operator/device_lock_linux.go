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
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", nil, err
	}
	path = filepath.Join(dir, filepath.Base(path))
	info, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return "", nil, err
	}
	if err == nil && info.Mode()&os.ModeSocket == 0 {
		return "", nil, fmt.Errorf("device path is not a Unix socket")
	}
	f, err := os.OpenFile(path+".operator.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return "", nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return "", nil, fmt.Errorf("device writer lock: %w", err)
	}
	return path, func() { _ = f.Close() }, nil
}

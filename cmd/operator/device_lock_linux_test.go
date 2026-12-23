//go:build linux

package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestWriterLockSurvivesSocketReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "api.sock")
	_, unlock, err := lockDeviceSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	for range 2 {
		listener, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, other, err := lockDeviceSocket(path); err == nil {
			other()
			t.Fatal("second writer")
		}
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
	}
	unlock()
	_, release, err := lockDeviceSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if err := os.Symlink("untrusted", path); err != nil {
		t.Fatal(err)
	}
	if _, release, err := lockDeviceSocket(path); err == nil {
		release()
		t.Fatal("socket symlink accepted")
	}
}

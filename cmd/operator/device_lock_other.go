//go:build !linux

package main

import "fmt"

func lockDeviceSocket(string) (string, func(), error) {
	return "", nil, fmt.Errorf("device mode requires Linux")
}

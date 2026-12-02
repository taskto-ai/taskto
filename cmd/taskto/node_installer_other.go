//go:build !linux

package main

import "errors"

func runNodeInstaller([]string) error {
	return errors.New("node installer needs Linux")
}

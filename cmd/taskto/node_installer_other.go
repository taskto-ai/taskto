//go:build !linux

package main

import "errors"

func runNodeInstaller([]string) error {
	return errors.New("node installer needs Linux")
}

func runNodeSetup([]string) error {
	return errors.New("node setup needs Linux")
}

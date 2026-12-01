//go:build !linux

package main

import "errors"

func runGateBootstrap([]string) error {
	return errors.New("gate bootstrap needs Linux")
}

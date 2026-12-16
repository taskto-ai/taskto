//go:build !linux

package main

func runGateBootstrap([]string) error {
	return errNodeUnsupported
}

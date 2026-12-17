//go:build !linux && !darwin

package main

func runGateBootstrap([]string) error {
	return errNodeHelperUnsupported
}

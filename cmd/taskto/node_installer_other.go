//go:build !linux && !darwin

package main

func runNodeInstaller([]string) error {
	return errNodeUnsupported
}

func runNodeSetup([]string) error {
	return errNodeUnsupported
}

//go:build !linux && !darwin

package main

func runNodeInstaller([]string) error {
	return errNodeHelperUnsupported
}

func runNodeSetup([]string) error {
	return errNodeHelperUnsupported
}

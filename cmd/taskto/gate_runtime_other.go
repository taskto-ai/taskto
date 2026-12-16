//go:build !linux && !darwin

package main

func runNodeGate([]string) error { return errNodeUnsupported }

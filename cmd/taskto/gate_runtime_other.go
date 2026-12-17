//go:build !linux && !darwin && !windows

package main

func runNodeGate([]string) error { return errNodeUnsupported }

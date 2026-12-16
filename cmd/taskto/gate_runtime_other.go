//go:build !linux

package main

import "errors"

var errNodeUnsupported = errors.New("paired computers are currently supported only on Linux")

func runNodeGate([]string) error { return errNodeUnsupported }

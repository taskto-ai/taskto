//go:build !linux && !darwin && !windows

package main

import "errors"

var errNodeUnsupported = errors.New("paired computers are supported only on Linux, macOS and Windows")

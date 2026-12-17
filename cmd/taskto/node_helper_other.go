//go:build !linux && !darwin

package main

import "errors"

var errNodeHelperUnsupported = errors.New("this command is not used on this operating system")

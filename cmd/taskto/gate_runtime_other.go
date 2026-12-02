//go:build !linux

package main

import "errors"

func runNodeGate([]string) error { return errors.New("node gate needs Linux") }

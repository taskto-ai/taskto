//go:build linux || darwin

package main

import (
	"errors"

	"taskto.ai/taskto/internal/nodes"
)

func runGateBootstrap(args []string) error {
	return dispatchGateBootstrap(args, nodes.GateBootstrapEntry)
}

func dispatchGateBootstrap(args []string, entry func() error) error {
	if len(args) != 0 {
		return errors.New("gate bootstrap takes no arguments")
	}
	return entry()
}

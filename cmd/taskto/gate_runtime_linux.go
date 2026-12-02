package main

import (
	"errors"

	"taskto.ai/taskto/internal/nodes"
)

func runNodeGate(args []string) error {
	if len(args) == 1 && args[0] == "run" {
		return nodes.NodeEntry()
	}
	if len(args) != 1 || args[0] != "gate" {
		return errors.New("node gate takes no arguments")
	}
	return nodes.GateEntry()
}

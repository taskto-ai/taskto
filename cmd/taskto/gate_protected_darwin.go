package main

import (
	"errors"

	"taskto.ai/taskto/internal/nodes"
)

const rootUpdatesTheProtectedNode = true

var (
	daemonInstall = nodes.Install
	daemonUpdate  = nodes.Update
)

func installProtected(login string) error { return daemonInstall(login, version) }

func updateProtected(args []string) (bool, error) {
	if len(args) == 0 || args[0] != "update" {
		return false, nil
	}
	return true, runProtectedUpdate(args[1:], func() error { return daemonUpdate(version) })
}

func runProtectedUpdate(args []string, update func() error) error {
	if len(args) != 0 {
		return errors.New("usage: sudo taskto node update")
	}
	return update()
}

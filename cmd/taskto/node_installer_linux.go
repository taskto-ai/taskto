//go:build linux

package main

import (
	"errors"
	"strings"

	"taskto.ai/taskto/internal/nodes"
)

func runNodeInstaller(args []string) error {
	return dispatchNodeInstaller(args, nodes.ProvisionInstallerAccounts)
}

func runNodeSetup(args []string) error {
	return dispatchNodeInstaller(args, nodes.SetupInstaller)
}

func dispatchNodeInstaller(args []string, provision func(string) error) error {
	if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return errors.New("node installer requires exactly one local login argument")
	}
	return provision(args[0])
}

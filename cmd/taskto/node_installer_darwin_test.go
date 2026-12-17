package main

import (
	"errors"
	"testing"
)

func TestTheLinuxInstallerCommandsSendAMacToTheDaemonInstall(t *testing.T) {
	for name, run := range map[string]func([]string) error{"internal-node-installer": runNodeInstaller, "internal-node-setup": runNodeSetup} {
		if err := run([]string{"person"}); !errors.Is(err, errInstallerLinuxOnly) {
			t.Errorf("%s: %v", name, err)
		}
		if got := subcommand(name, []string{"person"}); got != 1 {
			t.Errorf("%s: exit = %d, want 1", name, got)
		}
	}
}

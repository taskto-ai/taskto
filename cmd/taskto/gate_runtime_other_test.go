//go:build !linux && !darwin && !windows

package main

import (
	"os"
	"testing"
)

func TestNodeCommandsUnsupported(t *testing.T) {
	if os.Getenv("TASKTO_TEST_NODE_DISPATCH") == "1" {
		os.Args = append([]string{"taskto"}, os.Args[3:]...)
		main()
		return
	}
	for _, args := range [][]string{
		{"node"}, {"node", "install"}, {"node", "update"}, {"node", "uninstall"},
		{"node", "doctor"}, {"node", "settings"}, {"node", "pair"}, {"node", "run"},
		{"node", "supervise"}, {"node", "gate"}, {"node", "unknown", "private-input"},
	} {
		checkCommandRefusal(t, args, "taskto "+args[0]+": paired computers are supported only on Linux, macOS and Windows\n")
	}
	for _, args := range [][]string{{"internal-node-installer"}, {"internal-node-setup"}, {"internal-gate-bootstrap"}} {
		checkCommandRefusal(t, args, "taskto "+args[0]+": this command is not used on this operating system\n")
	}
}

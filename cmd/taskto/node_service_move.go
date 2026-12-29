//go:build linux || darwin || windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodereport"
	"taskto.ai/taskto/internal/nodes"
)

type nodeServiceCommands struct {
	status func() (nodes.ServiceStatus, error)
	remove func(out io.Writer) error
}

func runInstalledService(args []string) error {
	return nodeServiceCommands{status: nodes.UserServiceStatus, remove: nodes.RemoveUserService}.run(args, os.Stdout)
}

func runNodeRunning(args []string, out io.Writer, live func() ([]nodeactivity.Item, error)) error {
	if len(args) != 1 || args[0] != nodereport.Flag {
		return errors.New("usage: taskto node running --json")
	}
	running, err := live()
	if err != nil {
		return err
	}
	return nodereport.Write(out, nodereport.Work{Running: running})
}

var serviceStateTexts = map[nodes.ServiceState]string{
	nodes.ServiceNone:      "none: this account has no service of its own",
	nodes.ServiceUser:      "user: a service of this account runs the node",
	nodes.ServiceProtected: "protected: this computer has the protected install, which only an administrator changes",
}

const serviceIdleText = "user: a service of this account is installed, but it does not seem to run. taskto node install starts it again, and taskto node service remove removes it"

func serviceStateText(status nodes.ServiceStatus) string {
	if status.State == nodes.ServiceUser && !status.Active {
		return serviceIdleText
	}
	return serviceStateTexts[status.State]
}

func (c nodeServiceCommands) run(args []string, out io.Writer) error {
	switch {
	case len(args) == 1 && args[0] == "remove":
		return c.remove(out)
	case len(args) == 1 && args[0] == "status":
		status, err := c.status()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, serviceStateText(status))
		return err
	case len(args) == 2 && args[0] == "status" && args[1] == nodereport.Flag:
		status, err := c.status()
		if err != nil {
			return err
		}
		return nodereport.Write(out, nodereport.Service{State: string(status.State), Active: status.Active, Running: status.Running})
	}
	return errors.New("usage: taskto node service status [--json] | remove")
}

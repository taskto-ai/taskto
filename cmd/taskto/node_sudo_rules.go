//go:build linux || darwin

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"taskto.ai/taskto/internal/nodereport"
	"taskto.ai/taskto/internal/nodes"
)

const (
	nodeSudoRulesUsage = "usage: taskto node sudo-rules [status] [--json] | accept [--list <mark>]"

	sudoRulesIntro = `This account can run the commands below as root without a password.
An agent that works on this computer runs as this account, so it can run them too.
`
	sudoRulesChoice = `If you accept this, taskto works here in a restricted mode: agents ask you before they run a command
or change anything, except for reading files and simple read-only commands, and no conversation can allow everything. If the list changes in any way, work stops until you accept it again.
`
	sudoRulesDocker = `
This account is in the docker group. That is root in effect: whoever can use Docker can read and
change every file of this computer. An agent that works here can use Docker too.
`
	sudoRulesGone     = "This account no longer has a command it can run as root without a password, and isn't in the docker group.\nAccept that, and this computer leaves the restricted mode.\n"
	sudoRulesAccepted = "Accepted. Start the node again if you stopped it: taskto node serve, the taskto app or its service.\n"
	sudoRulesAsk      = "\nTo accept exactly this list, type accept: "
)

var errSudoRulesDeclined = errors.New("nothing was accepted")

type sudoRulesCommand struct {
	in       io.Reader
	out      io.Writer
	open     func() (*nodes.NodeState, error)
	report   func(*nodes.NodeState) (nodereport.SudoRules, error)
	accept   func(*nodes.NodeState, string) error
	terminal func() error
}

func runNodeSudoRules(args []string) error {
	return sudoRulesCommand{in: os.Stdin, out: os.Stdout, open: openNodeState, report: nodes.SudoRulesReport, accept: nodes.AcceptSudoRules, terminal: nodes.SudoRulesTerminal}.run(args)
}

func (c sudoRulesCommand) run(args []string) error {
	word, asJSON, list, known := parseSudoRules(args)
	if !known {
		return errors.New(nodeSudoRulesUsage)
	}
	if word == "accept" && list == "" {
		if err := c.terminal(); err != nil {
			return err
		}
	}
	state, err := c.open()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	if list != "" {
		return c.accept(state, list)
	}
	report, err := c.report(state)
	if err != nil {
		return err
	}
	if asJSON {
		return nodereport.Write(c.out, report)
	}
	if _, err := io.WriteString(c.out, describeSudoRules(report)); err != nil || word == "status" {
		return err
	}
	if report.List == "" || report.State == nodereport.SudoAccepted {
		return nil
	}
	return c.ask(state, report.List)
}

func (c sudoRulesCommand) ask(state *nodes.NodeState, list string) error {
	if _, err := io.WriteString(c.out, sudoRulesAsk); err != nil {
		return err
	}
	answer, err := bufio.NewReader(io.LimitReader(c.in, 64)).ReadString('\n')
	if err != nil || strings.TrimSpace(answer) != "accept" {
		return errSudoRulesDeclined
	}
	if err := c.accept(state, list); err != nil {
		return err
	}
	_, err = io.WriteString(c.out, sudoRulesAccepted)
	return err
}

func parseSudoRules(args []string) (word string, asJSON bool, list string, known bool) {
	switch {
	case len(args) == 0, len(args) == 1 && args[0] == "status":
		return "status", false, "", true
	case len(args) == 1 && args[0] == nodereport.Flag, len(args) == 2 && args[0] == "status" && args[1] == nodereport.Flag:
		return "status", true, "", true
	case len(args) == 1 && args[0] == "accept":
		return "accept", false, "", true
	case len(args) == 3 && args[0] == "accept" && args[1] == "--list" && args[2] != "":
		return "accept", false, args[2], true
	}
	return "", false, "", false
}

func describeSudoRules(report nodereport.SudoRules) string {
	var text strings.Builder
	switch report.State {
	case nodereport.SudoNone:
		return "This account has no command it can run as root without a password, and isn't in the docker group. Nothing to accept.\n"
	case nodereport.SudoRefused, nodereport.SudoUnchecked:
		text.WriteString("taskto does not run here, and this can't be accepted:\n")
		for _, reason := range report.Reasons {
			_, _ = fmt.Fprintf(&text, "  %s\n", reason)
		}
		return text.String()
	}
	if len(report.Rules) == 0 && !report.Docker {
		return sudoRulesGone
	}
	if len(report.Rules) > 0 {
		text.WriteString(sudoRulesIntro + "\n")
	}
	for _, rule := range report.Rules {
		_, _ = fmt.Fprintf(&text, "  %s\n", rule)
	}
	if len(report.Defaults) > 0 {
		text.WriteString("\nThe sudo defaults that apply to them:\n")
		for _, line := range report.Defaults {
			_, _ = fmt.Fprintf(&text, "  %s\n", line)
		}
	}
	if report.Docker {
		text.WriteString(sudoRulesDocker)
	}
	text.WriteString("\n" + sudoRulesChoice)
	switch report.State {
	case nodereport.SudoAccepted:
		text.WriteString("\nYou accepted this list on this computer.\n")
	case nodereport.SudoChanged:
		text.WriteString("\nThis is not the list you accepted before: read it again.\n")
	default:
		text.WriteString("\nNobody has accepted this list on this computer yet.\n")
	}
	return text.String()
}

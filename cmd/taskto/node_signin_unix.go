//go:build linux || darwin

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodes"
)

var errSignInUsage = errors.New("usage: taskto node login <claude|codex|grok> [--account <n>]")

var signInOnNode = nodes.SignInOnNode

func runNodeSignIn(args []string, stdout io.Writer, open func() (*nodes.NodeState, error)) error {
	cli, number, err := parseNodeSignIn(args)
	if err != nil {
		return err
	}
	if err := nodes.CheckSignIn(cli, number); err != nil {
		return err
	}
	state, err := open()
	if err != nil {
		return err
	}
	defer state.Close()
	terminal := nodes.SignInTerminal{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Term: os.Getenv("TERM")}
	if err := signInOnNode(nodes.NodeCLIConfig{State: state.Path}, cli, number, terminal); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s finished. Go back to taskto, Settings, Coding agents, and press Check again: the account is connected only when that check says so.\n", cli.Name())
	return err
}

func parseNodeSignIn(args []string) (cliworker.CLI, int, error) {
	if len(args) == 0 {
		return "", 0, errSignInUsage
	}
	flags := flag.NewFlagSet("node login", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	number := flags.Int("account", 1, "")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return "", 0, errSignInUsage
	}
	return cliworker.CLI(args[0]), *number, nil
}

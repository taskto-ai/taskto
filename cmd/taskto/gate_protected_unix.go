//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"

	"taskto.ai/taskto/internal/nodes"
)

var (
	gateEntry    = nodes.GateEntry
	nodeRunEntry = nodes.NodeEntryWith
)

func runProtectedNode(args []string) error {
	if len(args) > 0 && args[0] == "run" {
		opts, err := parseNodeRun(args[1:])
		if err != nil {
			return err
		}
		state, err := openNodeState()
		if err != nil {
			return err
		}
		defer state.Close()
		release, err := nodes.LockNodeState(state)
		if err != nil {
			return err
		}
		defer release()
		if opts, err = withNodeBrowser(opts, state); err != nil {
			return err
		}
		if opts, err = withNodeCLI(opts, state); err != nil {
			return err
		}
		opts = withNodeModels(withNodeTerminals(withNodeFolders(opts, state), state), state)
		nodes.NodeVersion = version
		return nodeRunEntry(opts)
	}
	if len(args) == 1 && args[0] == "supervise" {
		return runNodeSupervise(nodes.SupervisorEntry)
	}
	if len(args) > 0 && args[0] == "install" {
		return runNodeInstall(args[1:], installProtected)
	}
	if handled, err := updateProtected(args); handled {
		return err
	}
	if len(args) == 1 && args[0] == "uninstall" {
		return nodes.Uninstall()
	}
	if len(args) > 0 && args[0] == "doctor" {
		return runNodeDoctor(args[1:], os.Stdout, nodes.Doctor)
	}
	if len(args) > 0 && args[0] == "pair" {
		return runNodePair(args[1:], os.Stdin, os.Stdout, os.Hostname, nodes.Pair)
	}
	if len(args) != 1 || args[0] != "gate" {
		return errors.New("node gate takes no arguments")
	}
	nodes.GateVersion = version
	return gateEntry()
}

func runNodeSupervise(entry func(context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := entry(ctx); !errors.Is(err, context.Canceled) || ctx.Err() == nil {
		return err
	}
	return nil
}

func runNodeInstall(args []string, install func(login string) error) error {
	flags := flag.NewFlagSet("node install", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	user := flags.String("user", "", "the person's account")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: sudo taskto node install [--user <login>]")
	}
	return install(*user)
}

func runNodeDoctor(args []string, stdout io.Writer, doctor func(server string, asJSON bool, out io.Writer) error) error {
	flags := flag.NewFlagSet("node doctor", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	server := flags.String("server", "", "the server's address")
	asJSON := flags.Bool("json", false, "print the checks and the gate's status as JSON")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: taskto node doctor [--server <url>] [--json]")
	}
	return doctor(*server, *asJSON, stdout)
}

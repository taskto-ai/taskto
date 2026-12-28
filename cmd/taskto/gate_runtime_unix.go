//go:build linux || darwin

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"taskto.ai/taskto/internal/nodes"
)

func runNodeGate(args []string) error {
	nodes.NodeVersion = version
	if err := refuseRootUpdate(os.Geteuid(), args, rootUpdatesTheProtectedNode); err != nil {
		return err
	}
	if handled, err := runUserNodeService(args); handled {
		return err
	}
	if len(args) > 0 && args[0] == "serve" {
		return runNodeServe(args[1:])
	}
	if len(args) > 0 && args[0] == "unpair" {
		return runNodeUnpair(args[1:])
	}
	if len(args) > 0 && args[0] == "service" {
		return runInstalledService(args[1:])
	}
	if len(args) > 0 && args[0] == "running" {
		return runNodeRunning(args[1:], os.Stdout, nodes.LiveWork)
	}
	if len(args) > 0 && args[0] == "settings" {
		return runNodeSettings(args[1:], nodeSettingsOut, openNodeState)
	}
	if len(args) > 0 && args[0] == "folder" {
		return runNodeFolders(args[1:], nodeFoldersOut, openNodeState)
	}
	if len(args) > 0 && args[0] == "login" {
		return runNodeSignIn(args[1:], os.Stdout, openNodeState)
	}
	if len(args) > 0 && args[0] == "clis" {
		return runNodeCLIs(args[1:], os.Stdout, openNodeState, nodes.NodeSignIns)
	}
	if len(args) > 0 && args[0] == "terminal" {
		return runNodeTerminal(args[1:], nodeTerminalOut, openNodeState)
	}
	if len(args) > 0 && args[0] == "model" {
		return nodeModelCommand(openNodeState).run(args[1:])
	}
	if len(args) > 0 && args[0] == "sudo-rules" {
		return runNodeSudoRules(args[1:])
	}
	if len(args) > 0 && isNodePause(args[0]) {
		return runNodePause(args, nodePauseOut, openNodeState)
	}
	if len(args) > 0 && args[0] == "pair" && os.Geteuid() != 0 {
		return runNodePair(args[1:], os.Stdin, os.Stdout, os.Hostname, nodes.PairUser, nextAfterPairing)
	}
	if len(args) > 0 && args[0] == "pair-account" {
		return runNodePairAccount(args[1:], os.Stdin, os.Stdout, nodes.PairingCodeAccount)
	}
	return runProtectedNode(args)
}

var openNodeState = nodes.OpenNodeState

func runNodeServe(args []string) error {
	args, withApp := servesTheApp(args)
	opts, err := parseNodeFlags("serve", args)
	if err != nil {
		return err
	}
	state, err := openNodeState()
	if err != nil {
		return err
	}
	defer state.Close()
	if opts, err = withNodeBrowser(opts, state); err != nil {
		return err
	}
	if opts, err = withNodeCLI(opts, state); err != nil {
		return err
	}
	opts = withNodeModels(withNodeTerminals(withNodeFolders(opts, state), state), state)
	nodes.NodeVersion = version
	nodes.GateVersion = version
	if withApp {
		return nodes.ServeUserWithApp(opts, state, nodes.AppPipes{In: os.Stdin, Out: os.Stdout})
	}
	return nodes.ServeUser(opts, state)
}

func runNodeUnpair(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: taskto node unpair")
	}
	state, err := openNodeState()
	if err != nil {
		return err
	}
	defer state.Close()
	return nodes.UnpairUser(state, func(line string) { fmt.Fprintln(os.Stdout, line) })
}

func parseNodeRun(args []string) (nodes.NodeOptions, error) {
	return parseNodeFlags("run", args)
}

func parseNodeFlags(command string, args []string) (nodes.NodeOptions, error) {
	flags := flag.NewFlagSet("node "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var chromes chromePaths
	flags.Var(&chromes, "chrome", "the Chrome to drive")
	lan := flags.Bool("allow-lan", false, "let the browser reach private addresses")
	var workdirs chromePaths
	flags.Var(&workdirs, "workdir", "the folder the conversations' working folders are made in")
	unprompted := flags.Bool("allow-unprompted", false, "let a conversation's CLI run without asking")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return nodes.NodeOptions{}, errors.New("usage: taskto node " + command + " [--chrome <path>] [--allow-lan] [--workdir <path>] [--allow-unprompted]")
	}
	if len(chromes) > 1 {
		return nodes.NodeOptions{}, errors.New("--chrome is given once")
	}
	if len(workdirs) > 1 || (len(workdirs) == 1 && workdirs[0] == "") {
		return nodes.NodeOptions{}, errors.New("--workdir is given once, with a path")
	}
	workdir := ""
	for _, given := range workdirs {
		if err := nodes.ValidNodeWorkDir(given); err != nil {
			return nodes.NodeOptions{}, err
		}
		workdir = given
	}
	chrome := ""
	for _, given := range chromes {
		if given == "" {
			return nodes.NodeOptions{}, errors.New("--chrome takes an absolute, clean path")
		}
		if err := nodes.ValidNodeChrome(given); err != nil {
			return nodes.NodeOptions{}, err
		}
		chrome = given
	}
	given := false
	flags.Visit(func(f *flag.Flag) { given = given || f.Name == "allow-unprompted" })
	return nodes.NodeOptions{Chrome: chrome, AllowLAN: *lan, WorkDir: workdir, AllowUnprompted: *unprompted, UnpromptedGiven: given}, nil
}

type chromePaths []string

func (c *chromePaths) String() string { return strings.Join(*c, ",") }

func (c *chromePaths) Set(value string) error {
	*c = append(*c, value)
	return nil
}

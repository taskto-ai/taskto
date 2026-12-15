package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"taskto.ai/taskto/internal/nodes"
)

var (
	gateEntry     = nodes.GateEntry
	nodeRunEntry  = nodes.NodeEntryWith
	openNodeState = nodes.OpenNodeState
)

func runNodeGate(args []string) error {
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
		if opts, err = withNodeBrowser(opts, state); err != nil {
			return err
		}
		if opts, err = withNodeCLI(opts, state); err != nil {
			return err
		}
		nodes.NodeVersion = version
		return nodeRunEntry(opts)
	}
	if len(args) == 1 && args[0] == "supervise" {
		return runNodeSupervise(nodes.SupervisorEntry)
	}
	if len(args) > 0 && args[0] == "install" {
		return runNodeInstall(args[1:], nodes.Install)
	}
	if len(args) == 1 && args[0] == "uninstall" {
		return nodes.Uninstall()
	}
	if len(args) > 0 && args[0] == "doctor" {
		return runNodeDoctor(args[1:], os.Stdout, nodes.Doctor)
	}
	if len(args) > 0 && args[0] == "settings" {
		return runNodeSettings(args[1:], nodeSettingsOut, openNodeState)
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

func parseNodeRun(args []string) (nodes.NodeOptions, error) {
	flags := flag.NewFlagSet("node run", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var chromes chromePaths
	flags.Var(&chromes, "chrome", "the Chrome to drive")
	lan := flags.Bool("allow-lan", false, "let the browser reach private addresses")
	var workdirs chromePaths
	flags.Var(&workdirs, "workdir", "the folder the conversations' working folders are made in")
	unprompted := flags.Bool("allow-unprompted", false, "let a conversation's CLI run without asking")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return nodes.NodeOptions{}, errors.New("usage: taskto node run [--chrome <path>] [--allow-lan] [--workdir <path>] [--allow-unprompted]")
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

func runNodePair(args []string, stdin io.Reader, stdout io.Writer, hostname func() (string, error), pair func(server, code, name string, out func(string)) error) error {
	flags := flag.NewFlagSet("node pair", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	server := flags.String("server", "", "the server's address")
	code := flags.String("code", "", "the pairing code")
	name := flags.String("name", "", "the computer's name")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *server == "" {
		return errors.New("usage: sudo taskto node pair --server <url> [--code <code>] [--name <name>]; without --code the code is read from standard input")
	}
	if *code == "" {
		_, _ = fmt.Fprint(stdout, "Pairing code: ")
		line, err := bufio.NewReaderSize(io.LimitReader(stdin, 128), 128).ReadString('\n')
		if *code = strings.TrimSpace(line); *code == "" || (err != nil && !errors.Is(err, io.EOF)) {
			return errors.New("no pairing code was given")
		}
	}
	if *name == "" {
		host, err := hostname()
		if err != nil {
			return errors.New("the computer's name is unknown: pass --name")
		}
		*name = host
	}
	return pair(*server, *code, *name, func(line string) { _, _ = fmt.Fprintln(stdout, line) })
}

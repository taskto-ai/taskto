package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"taskto.ai/taskto/internal/nodes"
)

var errProtectedNode = errors.New("the protected install of a paired computer is not finished on Windows: run taskto node install, pair and serve as yourself")

func runNodeGate(args []string) error {
	nodes.NodeVersion = version
	nodes.GateVersion = version
	if len(args) == 0 {
		return errors.New("usage: taskto node install | pair | pair-account | serve | unpair | uninstall | service | running | doctor | update | settings | folder | clis | terminal | pause | resume")
	}
	if handled, err := protectedWindows().route(args); handled {
		return err
	}
	switch args[0] {
	case "gate":
		return runProtectedGate(args[1:])
	case "run":
		return runProtectedNode(args[1:])
	case "serve":
		return runNodeServe(args[1:])
	case "pair":
		return runNodePair(args[1:], os.Stdin, os.Stdout, os.Hostname, nodes.PairUser, nextAfterPairing)
	case "pair-account":
		return runNodePairAccount(args[1:], os.Stdin, os.Stdout, nodes.PairingCodeAccount)
	case "unpair":
		return runNodeUnpair(args[1:])
	case "install":
		if !choosesPerUser(args[1:]) {
			return errors.New("usage: taskto node install [--user | --protected]")
		}
		return nodes.InstallNode(printLine)
	case "uninstall":
		return runNodeUninstall(args[1:])
	case "service":
		return runInstalledService(args[1:])
	case "running":
		return runNodeRunning(args[1:], os.Stdout, nodes.LiveWork)
	case "doctor":
		if isJSONList(args) {
			return nodes.DoctorNodeJSON(os.Stdout)
		}
		if len(args) != 1 {
			return errors.New("usage: taskto node doctor [--json]")
		}
		return nodes.DoctorNode(os.Stdout)
	case "settings":
		return runNodeSettings(args[1:], nodeSettingsOut, admittedNodeState(nodes.AdmitUser, nodes.OpenNodeState))
	case "folder":
		return runNodeFolders(args[1:], nodeFoldersOut, admittedNodeState(nodes.AdmitUser, nodes.OpenNodeState))
	case "login":
		return errors.New("taskto node login does not run on Windows yet: sign in from taskto, Settings, Coding agents")
	case "clis":
		return runNodeCLIs(args[1:], os.Stdout, admittedNodeState(nodes.AdmitUser, nodes.OpenNodeState), nodes.NodeSignIns)
	case "terminal":
		return runNodeTerminal(args[1:], nodeTerminalOut, admittedNodeState(nodes.AdmitUser, nodes.OpenNodeState))
	case "model":
		return nodeModelCommand(admittedNodeState(nodes.AdmitUser, nodes.OpenNodeState)).run(args[1:])
	case "pause", "resume":
		return runNodePause(args, nodePauseOut, admittedNodeState(nodes.AdmitUser, nodes.OpenNodeState))
	case "update":
		return runUserNodeUpdate(args[1:], func(checkOnly bool) error { return nodes.UpdateUserNode(version, checkOnly, os.Stdin, os.Stdout) })
	}
	return errProtectedNode
}

func printLine(line string) { fmt.Fprintln(os.Stdout, line) }

func runNodeServe(args []string) error {
	args, withApp := servesTheApp(args)
	if len(args) != 0 {
		return errors.New("usage: taskto node serve [--with-app]")
	}
	state, err := nodes.OpenNodeState()
	if err != nil {
		return err
	}
	opts := nodes.NewNodeOptions(state)
	if withApp {
		err = nodes.ServeUserWithApp(opts, state, nodes.AppPipes{In: os.Stdin, Out: os.Stdout})
	} else {
		err = nodes.ServeUser(opts, state)
	}
	_ = state.Close()
	var permanent *nodes.PermanentError
	if errors.As(err, &permanent) {
		fmt.Fprintln(os.Stderr, "taskto node:", err)
		os.Exit(nodes.ExitPermanent)
	}
	return err
}

func runNodeUnpair(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: taskto node unpair")
	}
	state, err := nodes.OpenNodeState()
	if err != nil {
		return err
	}
	defer state.Close()
	return nodes.UnpairUser(state, printLine)
}

func runNodeUninstall(args []string) error {
	flags := flag.NewFlagSet("node uninstall", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	forget := flags.Bool("forget", false, "also remove the pairing")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: taskto node uninstall [--forget]")
	}
	return nodes.UninstallNode(*forget, printLine)
}

func runKeep(args []string) int {
	if len(args) != 0 {
		return 2
	}
	state, err := nodes.OpenNodeState()
	if err != nil {
		return 1
	}
	defer state.Close()
	if nodes.RunKeeper(state) != nil {
		return 1
	}
	return 0
}

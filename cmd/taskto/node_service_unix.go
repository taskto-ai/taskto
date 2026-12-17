//go:build linux || darwin

package main

import (
	"errors"
	"flag"
	"io"
	"os"

	"taskto.ai/taskto/internal/nodes"
)

func runUserNodeService(args []string) (bool, error) {
	if len(args) == 0 || os.Geteuid() == 0 {
		return false, nil
	}
	switch args[0] {
	case "install":
		return true, runUserNodeInstall(args[1:], func(noService bool) error { return nodes.InstallUserService(noService, os.Stdout) })
	case "uninstall":
		return true, runUserNodeUninstall(args[1:], func(forget bool) error { return nodes.UninstallUserService(forget, os.Stdout) })
	case "update":
		return true, runUserNodeUpdate(args[1:], func(checkOnly bool) error { return nodes.UpdateUserNode(version, checkOnly, os.Stdin, os.Stdout) })
	case "doctor":
		return true, runUserNodeDoctor(args[1:], func(server string, asJSON bool) error { return nodes.DoctorUserService(server, asJSON, os.Stdout) })
	}
	return false, nil
}

func runUserNodeInstall(args []string, install func(noService bool) error) error {
	flags := flag.NewFlagSet("node install", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	noService := flags.Bool("no-service", false, "copy the program and make the state, but write no service")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: taskto node install [--no-service]")
	}
	return install(*noService)
}

func runUserNodeUninstall(args []string, uninstall func(forget bool) error) error {
	flags := flag.NewFlagSet("node uninstall", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	forget := flags.Bool("forget", false, "also remove the node's files: the browser profile, the CLIs' sign-ins and the default working folder")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: taskto node uninstall [--forget]")
	}
	return uninstall(*forget)
}

func runUserNodeDoctor(args []string, doctor func(server string, asJSON bool) error) error {
	flags := flag.NewFlagSet("node doctor", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	server := flags.String("server", "", "the server's address")
	asJSON := flags.Bool("json", false, "print the checks and the node's status as JSON")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: taskto node doctor [--server <url>] [--json]")
	}
	return doctor(*server, *asJSON)
}

func refuseRootUpdate(euid int, args []string) error {
	if euid == 0 && len(args) > 0 && args[0] == "update" {
		return errNodeUpdateRoot
	}
	return nil
}

var errNodeUpdateRoot = errors.New("taskto node update runs as yourself, never as root or with sudo")

func runUserNodeUpdate(args []string, update func(checkOnly bool) error) error {
	flags := flag.NewFlagSet("node update", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	check := flags.Bool("check", false, "say whether a newer release exists and change nothing")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: taskto node update [--check]")
	}
	return update(*check)
}

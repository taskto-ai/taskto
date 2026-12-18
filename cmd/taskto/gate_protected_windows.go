package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/wininstall"
	"taskto.ai/taskto/internal/winpipe"
	"taskto.ai/taskto/internal/winsupervisor"
)

const (
	protectedInstallFlag = "--protected"
	userInstallFlag      = "--user"
)

var protectedConsent = []string{
	"taskto node: the protected install runs a service as the local system and a hidden account for the paired computer's credential.",
	"taskto node: the node runs only while you are signed in, as you, with no administrator rights.",
	"taskto node: on Windows a program running as an administrator's ordinary token can gain administrator rights without a prompt, so an injected command may do the same when your account is an administrator.",
	"taskto node: to run as yourself with no administrator rights instead, run taskto node install --user from a console that is not elevated.",
}

type protectedNode struct {
	present   func() (bool, error)
	install   func(context.Context) error
	uninstall func(context.Context) error
	update    func(context.Context, string) error
	doctor    func(io.Writer) error
	pair      func(server, code, name string, out func(string)) error
	elevated  func() bool
	supervise func() error
	out       io.Writer
	version   string
}

func protectedWindows() protectedNode {
	return protectedNode{
		present:   wininstall.Present,
		install:   wininstall.InstallLocal,
		uninstall: wininstall.UninstallLocal,
		update:    wininstall.UpdateLocal,
		doctor:    wininstall.Doctor,
		pair:      wininstall.Pair,
		elevated:  func() bool { return privcheck.Administrator(windows.GetCurrentProcessToken()) },
		supervise: superviseNode,
		out:       os.Stdout,
		version:   version,
	}
}

func (p protectedNode) route(args []string) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "supervise":
		if len(args) != 1 {
			return true, errors.New("usage: taskto node supervise")
		}
		return true, p.supervise()
	case "install":
		if !p.chooses(args[1:]) {
			return false, nil
		}
		for _, line := range protectedConsent {
			fmt.Fprintln(p.out, line)
		}
		return true, p.run(p.install)
	}
	present, err := p.present()
	if err != nil {
		return true, err
	}
	if !present {
		return false, nil
	}
	switch args[0] {
	case "uninstall":
		if len(args) != 1 {
			return true, errors.New("usage: taskto node uninstall (the protected install has no --forget)")
		}
		return true, p.run(p.uninstall)
	case "update":
		if len(args) != 1 {
			return true, errors.New("usage: taskto node update")
		}
		return true, p.run(func(ctx context.Context) error { return p.update(ctx, p.version) })
	case "doctor":
		if len(args) != 1 {
			return true, errors.New("usage: taskto node doctor")
		}
		return true, p.doctor(p.out)
	case "pair":
		return true, runNodePair(args[1:], os.Stdin, p.out, os.Hostname, p.pair)
	}
	return false, nil
}

func (p protectedNode) chooses(flags []string) bool {
	switch {
	case len(flags) == 1 && flags[0] == protectedInstallFlag:
		return true
	case len(flags) == 0:
		return p.elevated != nil && p.elevated()
	}
	return false
}

func (p protectedNode) run(step func(context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return step(ctx)
}

func superviseNode() error {
	person, gate, err := wininstall.InstalledAccounts()
	if err != nil {
		return err
	}
	control, err := winpipe.Control()
	if err != nil {
		return err
	}
	relay := &nodes.PairRelay{}
	ctx, stop := context.WithCancel(context.Background())
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = control.Serve(ctx, controlHandler(relay.Handle, winsupervisor.StatusReply))
	}()
	err = winsupervisor.Run(person, winsupervisor.Pair(person, gate, relay.Attach))
	stop()
	control.Close()
	<-served
	return err
}

func controlHandler(pair func(context.Context, []byte) []byte, status func() []byte) func(context.Context, []byte) []byte {
	return func(ctx context.Context, request []byte) []byte {
		if len(request) == 1 && request[0] == winsupervisor.StatusRequest {
			return status()
		}
		return pair(ctx, request)
	}
}

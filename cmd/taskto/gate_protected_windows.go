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

const protectedLimit = "taskto node: the protected install on Windows does not run Claude Code, Codex or Grok Build turns or the agent's browser yet; the user-mode install does."

func init() { nodes.WindowsProtectedDoctor = wininstall.Doctor }

var protectedConsent = []string{
	"taskto node: the protected install runs a service as the local system and a hidden account for the paired computer's credential.",
	"taskto node: the node runs only while you are signed in, as you, with no administrator rights.",
	"taskto node: on Windows a program running as an administrator's ordinary token can gain administrator rights without a prompt, so an injected command may do the same when your account is an administrator.",
	protectedLimit,
	"taskto node: to run as yourself with no administrator rights instead, run taskto node install from a console that is not elevated.",
}

type protectedNode struct {
	present   func() (bool, error)
	install   func(context.Context) error
	uninstall func(context.Context) error
	update    func(context.Context, string) error
	doctor    func(io.Writer) error
	pair      func(server, code, name string, out func(string)) error
	elevated  func() bool
	userMode  func() (bool, error)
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
		userMode:  nodes.UserModeInstalled,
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
		if !choosesProtected(args[1:]) {
			err := p.refusePerUserInstall(args[1:])
			return err != nil, err
		}
		if err := p.refuseUserMode(); err != nil {
			return true, err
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
		if isJSONList(args) {
			return true, nodes.WriteWindowsDoctorJSON(p.out, p.doctor, nodes.ProtectedDoctorStatus())
		}
		if len(args) != 1 {
			return true, errors.New("usage: taskto node doctor [--json]")
		}
		err := p.doctor(p.out)
		fmt.Fprintln(p.out, protectedLimit)
		return true, err
	case "pair":
		if p.elevated == nil || !p.elevated() {
			return true, wininstall.ErrPairNeedsAdmin
		}
		return true, withoutEcho(os.Stdin, consoleEcho, func(in io.Reader) error {
			return runNodePair(args[1:], in, p.out, os.Hostname, p.pair)
		})
	}
	return false, nil
}

var errUserModeExists = errors.New("a user-mode install exists for this account: run taskto node uninstall --forget from a console that is not elevated, then run taskto node install --protected again")

func (p protectedNode) refuseUserMode() error {
	if p.userMode == nil {
		return nil
	}
	found, err := p.userMode()
	if err != nil {
		return err
	}
	if found {
		return errUserModeExists
	}
	return nil
}

var (
	errProtectedExists = errors.New("this computer has a protected install of the node, and a second one is not made beside it: run taskto node update or taskto node uninstall from an elevated console, or taskto node install --protected to finish one that stopped half way")
	errElevatedInstall = errors.New("nothing was installed: taskto node install sets up the node for your own account, which an elevated console cannot do safely. Run it in a normal terminal, or add --protected for the protected install")
)

func choosesProtected(flags []string) bool {
	return len(flags) == 1 && flags[0] == protectedInstallFlag
}

func choosesPerUser(flags []string) bool {
	return len(flags) == 0 || (len(flags) == 1 && flags[0] == userInstallFlag)
}

func (p protectedNode) refusePerUserInstall(flags []string) error {
	if !choosesPerUser(flags) {
		return nil
	}
	present, err := p.present()
	if err != nil {
		return err
	}
	if present {
		return errProtectedExists
	}
	if p.elevated != nil && p.elevated() {
		return errElevatedInstall
	}
	return nil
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
		_ = control.Serve(ctx, controlHandler(relay.Handle, winsupervisor.Answer))
	}()
	err = winsupervisor.Run(person, winsupervisor.Pair(person, gate, relay.Attach))
	stop()
	control.Close()
	<-served
	return err
}

func controlHandler(pair func(context.Context, []byte) []byte, query func([]byte) ([]byte, bool)) func(context.Context, []byte) []byte {
	return func(ctx context.Context, request []byte) []byte {
		if reply, ok := query(request); ok {
			return reply
		}
		return pair(ctx, request)
	}
}

package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/winpipe"
	"taskto.ai/taskto/internal/winsec"
)

var (
	errGateUsage = errors.New("usage: taskto node gate (started by the protected install's service)")
	errRunUsage  = errors.New("usage: taskto node run (started by the protected install's service)")
)

type gateArguments struct {
	person                      string
	request, reply, ready, boot uint64
}

func parseGateArguments(args []string) (gateArguments, error) {
	var a gateArguments
	flags := flag.NewFlagSet("node gate", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&a.person, "person", "", "")
	flags.Uint64Var(&a.request, "request", 0, "")
	flags.Uint64Var(&a.reply, "reply", 0, "")
	flags.Uint64Var(&a.ready, "ready", 0, "")
	flags.Uint64Var(&a.boot, "boot", 0, "")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || a.person == "" {
		return gateArguments{}, errGateUsage
	}
	for _, h := range []uint64{a.request, a.reply, a.ready, a.boot} {
		if h == 0 || h > uint64(^uintptr(0)) {
			return gateArguments{}, errGateUsage
		}
	}
	return a, nil
}

func pipeFile(handle uint64, name string) (*os.File, error) {
	kind, err := windows.GetFileType(windows.Handle(handle))
	if err != nil || kind != windows.FILE_TYPE_PIPE {
		return nil, errGateUsage
	}
	return os.NewFile(uintptr(handle), name), nil
}

func gateBootstrap(ready, boot *os.File) func(context.Context) (winpipe.Identity, error) {
	return func(ctx context.Context) (winpipe.Identity, error) {
		if _, err := ready.Write([]byte{1}); err != nil {
			return winpipe.Identity{}, err
		}
		type result struct {
			id  winpipe.Identity
			err error
		}
		out := make(chan result, 1)
		go func() {
			id, err := winpipe.ReadBootstrap(boot)
			out <- result{id, err}
		}()
		select {
		case r := <-out:
			return r.id, r.err
		case <-ctx.Done():
			return winpipe.Identity{}, ctx.Err()
		}
	}
}

func readPipeName(ctx context.Context, boot *os.File) (string, error) {
	type result struct {
		name string
		err  error
	}
	out := make(chan result, 1)
	go func() {
		name, err := winpipe.ReadName(boot)
		out <- result{name, err}
	}()
	select {
	case r := <-out:
		return r.name, r.err
	case <-time.After(30 * time.Second):
		return "", errGateUsage
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func runProtectedGate(args []string) error {
	a, err := parseGateArguments(args)
	if err != nil {
		return err
	}
	person, err := windows.StringToSid(a.person)
	if err != nil {
		return errGateUsage
	}
	self, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		return err
	}
	var files [4]*os.File
	for i, h := range []uint64{a.request, a.reply, a.ready, a.boot} {
		if files[i], err = pipeFile(h, "gate"); err != nil {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	name, err := readPipeName(ctx, files[3])
	if err != nil {
		return err
	}
	return nodes.WindowsGate(ctx, self, person, name, gateBootstrap(files[2], files[3]), files[0], files[1])
}

func runProtectedNode(args []string) error {
	var pipe, previous string
	flags := flag.NewFlagSet("node run", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&pipe, "pipe", "", "")
	flags.StringVar(&previous, "previous", "", "")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || pipe == "" || (previous != "gone" && previous != "unknown") {
		return errRunUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return nodes.RunWindowsNode(ctx, pipe, previous)
}

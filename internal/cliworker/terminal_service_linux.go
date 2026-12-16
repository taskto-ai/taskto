package cliworker

import (
	"context"
	"errors"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/privcheck"
)

const terminalHomes = "/terminal-homes"
const terminalServerUID = 65532

func terminalContainer() error {
	init, err := os.ReadFile("/proc/1/comm")
	if err != nil || (strings.TrimSpace(string(init)) != "tini" && strings.TrimSpace(string(init)) != "docker-init") || os.Getppid() != 1 || os.Geteuid() != 0 {
		return ErrTerminalDisabled
	}
	var root, homes unix.Statfs_t
	if unix.Statfs("/", &root) != nil || root.Flags&unix.ST_RDONLY == 0 || unix.Statfs(terminalHomes, &homes) != nil || homes.Type != unix.TMPFS_MAGIC {
		return ErrTerminalDisabled
	}
	entries, err := os.ReadDir(terminalHomes)
	if err != nil || len(entries) != 0 {
		return ErrTerminalDisabled
	}
	interfaces, err := net.Interfaces()
	if err != nil || len(interfaces) != 1 || interfaces[0].Flags&net.FlagLoopback == 0 {
		return ErrTerminalDisabled
	}
	found, unreadable, _, err := privcheck.SetuidFiles("/", 1, "/proc", "/sys", "/dev")
	if err != nil || len(found) != 0 || len(unreadable) != 0 {
		return ErrTerminalDisabled
	}
	return nil
}

func RunTerminalWorker(ctx context.Context, args []string) error {
	if len(args) == 4 && args[0] == HelperArg && args[1] == "terminal" {
		runtime.LockOSThread()
		uid, err := strconv.Atoi(args[2])
		if err != nil || !strings.HasPrefix(args[3], terminalHomes+"/"+terminalPrefix) {
			return ErrTerminalDisabled
		}
		return runTerminal(uid, args[3], os.Stdin, os.Stdout)
	}
	if len(args) == 2 && args[0] == HelperArg && args[1] == KillAllArg {
		runtime.LockOSThread()
		return runKillAll()
	}
	if len(args) != 0 {
		return ErrTerminalDisabled
	}
	if err := terminalContainer(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w, err := New(Config{Layout: Layout{Root: terminalHomes}, Isolation: &Isolation{}, terminalIdle: 30 * time.Minute, terminalFailure: cancel})
	if err != nil {
		return err
	}
	defer w.Close()
	if err := os.Remove(TerminalSocket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	setUmask(0o077)
	ln, err := new(net.ListenConfig).Listen(ctx, "unix", TerminalSocket)
	if err != nil {
		return err
	}
	defer ln.Close()
	if err := os.Chmod(TerminalSocket, 0o600); err != nil {
		return err
	}
	if err := os.Chown(TerminalSocket, terminalServerUID, terminalServerUID); err != nil {
		return err
	}
	context.AfterFunc(ctx, func() { ln.Close() })
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go w.serveTerminal(ctx, c, terminalServerUID)
	}
}

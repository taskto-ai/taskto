package cliworker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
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

func (w *Worker) serveTerminal(ctx context.Context, c net.Conn, serverUID int) {
	defer c.Close()
	uid, err := peerUID(c)
	if err != nil || uid != serverUID {
		return
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	context.AfterFunc(ctx, func() { c.Close() })
	if c.SetDeadline(time.Now().Add(15*time.Second)) != nil {
		return
	}
	reader := bufio.NewScanner(c)
	var req terminalOpen
	if !reader.Scan() || json.Unmarshal(reader.Bytes(), &req) != nil {
		return
	}
	a := req.Owner.Account
	if !a.Valid() || !req.Size.Valid() {
		return
	}
	if err := w.terminalBoot(a.Boot, a.Installation); err != nil {
		return
	}
	term, err := w.OpenTerminal(ctx, req.Owner, req.Size)
	enc := json.NewEncoder(c)
	if err != nil {
		_ = enc.Encode(terminalEvent{Limit: errors.Is(err, ErrTerminalLimit)})
		return
	}
	defer term.Close()
	if enc.Encode(terminalEvent{ID: term.ID()}) != nil || c.SetDeadline(time.Time{}) != nil {
		return
	}
	go func() {
		defer stop()
		for reader.Scan() {
			var cmd terminalCommand
			if json.Unmarshal(reader.Bytes(), &cmd) != nil {
				return
			}
			if cmd.Size != (TerminalSize{}) {
				if len(cmd.Data) != 0 || term.Resize(cmd.Size) != nil {
					return
				}
			} else if term.Input(cmd.Data) != nil {
				return
			}
		}
	}()
	var pos int64
	for {
		start, data, err := term.Read(ctx, pos)
		if c.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil {
			return
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				_ = enc.Encode(terminalEvent{EOF: true})
			} else if errors.Is(err, ErrTerminalEnded) {
				_ = enc.Encode(terminalEvent{Ended: true})
			}
			return
		}
		if enc.Encode(terminalEvent{Start: start, Data: data}) != nil {
			return
		}
		pos = start + int64(len(data))
	}
}

func (w *Worker) terminalBoot(boot, installation string) error {
	w.censusMu.Lock()
	defer w.censusMu.Unlock()
	if boot == w.latestBoot() {
		return nil
	}
	census := Census{Boot: boot, Installation: installation, Before: time.Now()}
	if err := census.check(); err != nil {
		return err
	}
	seq := w.reserveBoot(boot)
	defer w.unreserveBoot(boot)
	if _, err := w.registerCensus(census, seq); err != nil {
		return err
	}
	w.endEarlierTerminals(boot)
	return nil
}

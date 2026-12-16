package cliworker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

const TerminalSocket = "/run/taskto-terminal/worker.sock"

type terminalOpen struct {
	Owner TerminalOwner
	Size  TerminalSize
}

type terminalCommand struct {
	Data []byte
	Size TerminalSize
}

type terminalEvent struct {
	ID    string
	Limit bool
	Start int64
	Data  []byte
	EOF   bool
	Ended bool
}

type RemoteTerminal struct {
	local   *Terminal
	conn    net.Conn
	writing sync.Mutex
}

func (r *RemoteTerminal) ID() string            { return r.local.ID() }
func (r *RemoteTerminal) Done() <-chan struct{} { return r.local.Done() }
func (r *RemoteTerminal) Close()                { r.local.Close() }
func (r *RemoteTerminal) Read(ctx context.Context, after int64) (int64, []byte, error) {
	return r.local.Read(ctx, after)
}
func (r *RemoteTerminal) Input(data []byte) error {
	if len(data) == 0 || len(data) > terminalChunk {
		return io.ErrShortBuffer
	}
	return r.send(terminalCommand{Data: data})
}
func (r *RemoteTerminal) Resize(size TerminalSize) error {
	if !size.valid() {
		return ErrTerminalSize
	}
	return r.send(terminalCommand{Size: size})
}
func (r *RemoteTerminal) send(cmd terminalCommand) error {
	r.writing.Lock()
	defer r.writing.Unlock()
	if r.local.ctx.Err() != nil {
		return io.ErrClosedPipe
	}
	if err := r.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if err := json.NewEncoder(r.conn).Encode(cmd); err != nil {
		r.local.cancel()
		return err
	}
	return nil
}

func DialTerminal(lifetime context.Context, owner TerminalOwner, size TerminalSize) (*RemoteTerminal, error) {
	return dialTerminal(lifetime, TerminalSocket, owner, size)
}

func dialTerminal(lifetime context.Context, path string, owner TerminalOwner, size TerminalSize) (*RemoteTerminal, error) {
	if !size.valid() {
		return nil, ErrTerminalSize
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(lifetime, "unix", path)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(lifetime)
	context.AfterFunc(ctx, func() { conn.Close() })
	uid, err := peerUID(conn)
	if err != nil || uid != 0 {
		cancel()
		return nil, ErrTerminalDisabled
	}
	if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		cancel()
		return nil, err
	}
	if err := json.NewEncoder(conn).Encode(terminalOpen{owner, size}); err != nil {
		cancel()
		return nil, err
	}
	reader := bufio.NewScanner(conn)
	var reply terminalEvent
	if !reader.Scan() || json.Unmarshal(reader.Bytes(), &reply) != nil || reply.ID == "" {
		cancel()
		if reply.Limit {
			return nil, ErrTerminalLimit
		}
		return nil, ErrTerminalDisabled
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		cancel()
		return nil, err
	}
	t := &Terminal{ctx: ctx, cancel: cancel, done: make(chan struct{}), id: reply.ID, owner: owner, history: make([]byte, terminalHistory)}
	go func() {
		defer close(t.done)
		defer cancel()
		for reader.Scan() {
			var e terminalEvent
			if json.Unmarshal(reader.Bytes(), &e) != nil {
				return
			}
			if e.Ended {
				return
			}
			if e.EOF {
				t.mu.Lock()
				t.finished = ctx.Err() == nil
				t.mu.Unlock()
				return
			}
			if len(e.Data) == 0 || len(e.Data) > terminalChunk {
				return
			}
			t.mu.Lock()
			if e.Start < t.end {
				t.mu.Unlock()
				return
			}
			if e.Start > t.end {
				t.floor = e.Start
				t.end = e.Start
			}
			t.mu.Unlock()
			t.appendOutput(e.Data)
		}
	}()
	return &RemoteTerminal{local: t, conn: conn}, nil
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
	if !a.Valid() || !req.Size.valid() {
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

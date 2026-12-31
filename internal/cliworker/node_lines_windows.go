package cliworker

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winproc"
)

const maxApprovalSocket = 100

var hookSafe = regexp.MustCompile(`^[A-Za-z0-9_.:~\\-]+$`)

var errLoginRequired = errors.New("the CLI needs a sign-in")

func shortHookPath(path string) (string, bool) {
	in, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", false
	}
	n, err := windows.GetShortPathName(in, nil, 0)
	if err != nil || n == 0 {
		return "", false
	}
	buf := make([]uint16, n)
	n, err = windows.GetShortPathName(in, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) >= len(buf) {
		return "", false
	}
	short := windows.UTF16ToString(buf[:n])
	return short, hookSafe.MatchString(short)
}

func windowsHookLine(args []string) string { return strings.Join(args, " ") }

func (d *windowsWork) offerLineCLIs(w *Worker) {
	if d.Codex == "" && d.Grok == "" {
		return
	}
	exe := d.Helper
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return
		}
	}
	shortExe, ok := shortHookPath(exe)
	if !ok {
		return
	}
	dir := filepath.Join(d.root, "approve")
	if d.policy.EnsureDir(dir) != nil {
		return
	}
	shortDir, ok := shortHookPath(dir)
	if !ok {
		return
	}
	socket := filepath.Join(shortDir, "s"+rand.Text()[:8]+".sock")
	if len(socket) > maxApprovalSocket || w.serveApprovalsAt(socket, "") != nil {
		return
	}
	d.approve = []string{shortExe, ApproveArg, socket}
	if d.Codex != "" {
		w.cfg.Bins[Codex] = d.Codex
	}
	if d.Grok != "" {
		w.cfg.Bins[Grok] = d.Grok
	}
}

func (d *windowsWork) runLines(ctx context.Context, w *Worker, t *Turn, bin string) Event {
	spec := t.spec
	done, missing := d.lineTurn(ctx, w, t, spec, bin)
	if missing && ctx.Err() == nil && t.mayRetry(spec.CLI) {
		t.emit(Event{Type: EventNotice, Text: "the CLI's session for this conversation was gone: starting a new one"})
		spec.Resume, spec.Session = false, ""
		if spec.CLI != Codex {
			spec.Session = t.freshSession()
		}
		if spec.FreshPrompt != "" {
			spec.Prompt = spec.FreshPrompt
		}
		done, _ = d.lineTurn(ctx, w, t, spec, bin)
	}
	done.Text = cut(done.Text, maxEventText)
	return done
}

func (d *windowsWork) removeTemp(temp string) error {
	root, err := os.OpenRoot(temp)
	if err != nil {
		return err
	}
	failed := emptyRoot(root, promptFileName)
	_ = root.Close()
	if failed != nil {
		return failed
	}
	return d.policy.RemoveWork(temp, true)
}

func endLineTurn(record func(string) error, end string, cleaned bool, done Event, missing bool) (Event, bool) {
	if !cleaned {
		done, missing = Event{Status: StatusFailed, Text: "the turn's private files could not be removed"}, false
		if end != "" {
			end = "turn-failed"
		}
	}
	if end == "" {
		return done, missing
	}
	if record(end) != nil && done.Status == StatusOK {
		_ = record("turn-failed")
		return Event{Status: StatusFailed, Text: "the CLI exchange failed"}, false
	}
	return done, missing
}

func (d *windowsWork) lineTurn(ctx context.Context, w *Worker, t *Turn, spec TurnSpec, bin string) (done Event, missing bool) {
	failed := Event{Status: StatusFailed, Text: "the CLI exchange failed"}
	if spec.AwaitsStart {
		return failed, false
	}
	c, err := d.command(t, spec, bin)
	if err != nil {
		return failed, false
	}
	end := ""
	defer func() { done, missing = endLineTurn(d.Record, end, d.removeTemp(c.Temp) == nil, done, missing) }()
	if ctx.Err() != nil || t.isStopping() || d.Record("turn-start") != nil {
		return failed, false
	}
	t.mu.Lock()
	t.startSessionLocked(spec.Session)
	t.mu.Unlock()
	var session string
	p := newParser(spec.CLI, func(e Event) {
		if e.Type == EventSession {
			if session == "" {
				session = e.Session
			}
			t.addSession(e.Session)
			t.markReported()
			w.sessionNamed()
		}
		t.emit(e)
	})
	err = c.Exchange(ctx, func(live context.Context, send io.Writer, receive io.Reader) error {
		if spec.CLI == Codex {
			if _, err := io.WriteString(send, spec.Prompt); err != nil {
				return errStream
			}
		}
		if closer, ok := send.(io.Closer); ok {
			_ = closer.Close()
		}
		scan := bufio.NewScanner(io.LimitReader(receive, NodeMaxTurnText*2))
		scan.Buffer(nil, NodeMaxEventsReply)
		for scan.Scan() {
			p.line(scan.Bytes())
			if p.login {
				return errLoginRequired
			}
		}
		return scan.Err()
	})
	if errors.Is(err, winproc.ErrCleanup) {
		d.Abort()
		w.Revoke()
		return failed, false
	}
	end = "turn-failed"
	code, exited := exitCodeOf(err)
	stopping := t.isStopping()
	switch {
	case ctx.Err() != nil:
		end = "turn-stopped"
		if errors.Is(ctx.Err(), context.Canceled) {
			return Event{Status: StatusStopped, Text: "stopped"}, false
		}
		return failed, false
	case p.login || errors.Is(err, errLoginRequired) || (p.failed != "" && authFailure.MatchString(p.failed)):
		return Event{Status: StatusLoginRequired, Text: spec.CLI.Name() + " needs you to sign in again"}, false
	case err == nil || (exited && code == 0):
		completed := p.failed == "" && (p.result || (spec.CLI == Codex && p.answer != "")) && !stopping
		if completed {
			end = "turn-finished"
			return Event{Status: StatusOK, Text: p.answer}, false
		}
	}
	if p.failed != "" {
		missing := spec.Resume && !p.activity && sessionMissing[spec.CLI].MatchString(p.failed)
		return Event{Status: StatusFailed, Text: cut(p.failed, maxEventText)}, missing
	}
	if exited {
		return Event{Status: StatusFailed, Text: fmt.Sprintf("%s exited with code %d", spec.CLI.Name(), code)}, false
	}
	return failed, false
}

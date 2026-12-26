//go:build linux || darwin || windows

package nodes

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/nodeactivity"
)

func nextReport(t *testing.T, lines <-chan nodeactivity.Report) nodeactivity.Report {
	t.Helper()
	select {
	case report := <-lines:
		return report
	case <-time.After(5 * time.Second):
		t.Fatal("the node told its app nothing")
		return nodeactivity.Report{}
	}
}

func heard(t *testing.T, out io.Reader) <-chan nodeactivity.Report {
	t.Helper()
	lines := make(chan nodeactivity.Report, 100)
	go func() {
		data := make([]byte, 8192)
		for {
			n, err := out.Read(data)
			if err != nil {
				return
			}
			report, found := nodeactivity.Parse(string(bytes.TrimSuffix(data[:n], []byte("\n"))))
			if !found {
				t.Errorf("not a report: %q", data[:n])
			}
			lines <- report
		}
	}()
	return lines
}

func TestTheAppIsToldOnlyWhatChanged(t *testing.T) {
	out, in := io.Pipe()
	defer out.Close()
	lines := heard(t, out)
	board := &activityBoard{}
	var paused atomic.Bool
	var looked atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tellActivity(ctx, time.Millisecond, func() nodeactivity.Report {
		looked.Add(1)
		return nodeactivity.New(paused.Load(), board.running())
	}, nodeactivity.Holding{}.Refusal, in)
	if first := nextReport(t, lines); first.Paused || len(first.Running) != 0 {
		t.Fatalf("%+v", first)
	}
	for start := looked.Load(); looked.Load() < start+5; time.Sleep(time.Millisecond) {
	}
	if len(lines) != 0 {
		t.Fatal("the app was told the same thing twice")
	}
	board.watchBrowser(func() []browser.Kind { return []browser.Kind{browser.Testing} })
	if next := nextReport(t, lines); len(next.Running) != 1 || next.Running[0].Kind != nodeactivity.Browser || next.Running[0].Name != "testing" {
		t.Fatalf("%+v", next)
	}
	paused.Store(true)
	if next := nextReport(t, lines); !next.Paused || len(next.Running) != 1 {
		t.Fatalf("%+v", next)
	}
}

func TestANewSessionReplacesWhatTheOneBeforeItReported(t *testing.T) {
	board := &activityBoard{}
	for range 3 {
		board.set("turns", func() []nodeactivity.Item { return []nodeactivity.Item{{Kind: nodeactivity.Turn, Name: "claude"}} })
	}
	if running := board.running(); len(running) != 1 {
		t.Fatalf("%+v", running)
	}
	var none *activityBoard
	none.set("turns", func() []nodeactivity.Item { return nil })
}

func TestAFailedAccountCheckIsNotReportedAsAPause(t *testing.T) {
	unsafe := nodeactivity.UnsafeAccount.While(func() bool { return true })
	if (&activityBoard{}).report(unsafe).Paused {
		t.Fatal("a failed account check was reported as a pause")
	}
}

func TestTheAppIsToldWhyNewWorkIsRefusedOnALineOfItsOwn(t *testing.T) {
	out, in := io.Pipe()
	defer out.Close()
	var guard workGuard
	var failed atomic.Pointer[error]
	guard.use(func() error {
		if err := failed.Load(); err != nil {
			return *err
		}
		return nil
	}, func(string) {})
	hold := nodeactivity.NewHolding(func() bool { return false }, guard.refuses).Because(guard.why)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go tellActivity(ctx, time.Millisecond, func() nodeactivity.Report { return (&activityBoard{}).report(hold) }, hold.Refusal, in)
	lines := bufio.NewScanner(out)
	for i, want := range []string{`taskto-activity {"paused":false,"running":[]}`, "taskto-refuses-work passwordless", "taskto-refuses-work nothing"} {
		if !lines.Scan() || lines.Text() != want {
			t.Fatalf("line %d is %q, want %q", i, lines.Text(), want)
		}
		if i == 0 {
			err := privilegesRefusal([]string{"sudo needs no password"}, nil)
			failed.Store(&err)
		} else {
			failed.Store(nil)
		}
	}
}

func TestTheAppsNodeReportsItsPause(t *testing.T) {
	reader, writer := io.Pipe()
	out, in := io.Pipe()
	defer out.Close()
	lines := heard(t, out)
	err := serveForApp(userHost{}, NodeOptions{Hold: nodeactivity.Paused.While(func() bool { return true })}, AppPipes{In: reader, Out: in}, func() {}, func(ctx context.Context, opts NodeOptions, _ userHost) error {
		if opts.activity == nil {
			t.Error("the node has nowhere to say what it runs")
		}
		if !nextReport(t, lines).Paused {
			t.Error("the pause was not told")
		}
		_ = writer.Close()
		<-ctx.Done()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

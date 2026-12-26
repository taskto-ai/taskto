//go:build linux || darwin || windows

package nodes

import (
	"bufio"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
)

func holdOver(t *testing.T, hold *appHold) (ask func(line string), answer func() string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	reader, writer := io.Pipe()
	orders, ended := make(chan string, 1), make(chan struct{})
	go func() {
		defer close(ended)
		hold.follow(ctx, orders, writer)
	}()
	t.Cleanup(func() {
		cancel()
		<-ended
	})
	lines := bufio.NewReader(reader)
	return func(line string) { orders <- line }, func() string {
		line, err := lines.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(line)
	}
}

func TestTheAppsHoldIsRefusedWhileAnythingRuns(t *testing.T) {
	for _, kind := range []nodeactivity.Kind{nodeactivity.Turn, nodeactivity.Job, nodeactivity.SignIn, nodeactivity.Terminal, nodeactivity.Browser} {
		for _, late := range []bool{false, true} {
			held := false
			ask, answer := holdOver(t, &appHold{probe: &IdleProbe{}, held: func(on bool) { held = on }, busy: func() bool {
				board := &activityBoard{}
				board.set("one", func() []nodeactivity.Item { return []nodeactivity.Item{{Kind: kind}} })
				return (held || !late) && board.busy()
			}})
			ask("hold 1")
			if got := answer(); got != "taskto-held 1 no" || held {
				t.Errorf("%s, started late %v: %q, held %v", kind, late, got, held)
			}
		}
	}
}

func TestTheAppsHoldIsRefusedWhileTheWorkerIsBusy(t *testing.T) {
	probe, held := &IdleProbe{}, false
	probe.Set(func() (func(), bool) { return nil, false })
	ask, answer := holdOver(t, &appHold{probe: probe, held: func(on bool) { held = on }, busy: func() bool { return false }})
	ask("hold 1")
	if got := answer(); got != "taskto-held 1 no" || held {
		t.Errorf("%q, held %v", got, held)
	}
}

func TestAHeldNodeRefusesNewWorkUntilTheAppResumesIt(t *testing.T) {
	state := scratchNodeState(t)
	probe, quiesced := &IdleProbe{}, 0
	probe.Set(func() (func(), bool) { quiesced++; return func() { quiesced-- }, true })
	hold := WorkSwitch(state)
	ask, answer := holdOver(t, &appHold{probe: probe, held: state.work.held.Store, busy: func() bool { return false }})
	if hold.Now() != nodeactivity.Free {
		t.Fatalf("held before it was asked: %q", hold.Now())
	}
	for _, order := range []string{"hold 1", "hold 2"} {
		ask(order)
		if got := answer(); got != "taskto-held "+strings.TrimPrefix(order, "hold ")+" yes" {
			t.Fatal(got)
		}
	}
	if hold.Now() != nodeactivity.Paused || quiesced != 1 {
		t.Fatalf("new work is %q, quiesced %d times", hold.Now(), quiesced)
	}
	if hold.Paused() || hold.Refusal() != nodeactivity.RefusesNothing {
		t.Fatalf("the hold is told as the person's pause (%v) or as a refusal (%q)", hold.Paused(), hold.Refusal())
	}
	if paused, err := NodePaused(state); paused || err != nil {
		t.Fatalf("the hold was saved as the person's pause: %v, %v", paused, err)
	}
	ask(nodeactivity.ResumeOrder)
	ask("nothing the node knows")
	ask("hold 3")
	if got := answer(); got != "taskto-held 3 yes" {
		t.Fatal(got)
	}
	ask(nodeactivity.ResumeOrder)
	for range 100 {
		if hold.Now() == nodeactivity.Free {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the node stayed held")
}

func TestTheAppsOrdersAreShortLines(t *testing.T) {
	orders := make(chan string, 8)
	lines := &orderLines{orders: orders}
	for _, part := range []string{"ho", "ld 1\r\nres", "ume\n", strings.Repeat("x", 4096), "\nhold 2\n"} {
		if n, err := lines.Write([]byte(part)); n != len(part) || err != nil {
			t.Fatal(n, err)
		}
	}
	close(orders)
	var got []string
	for order := range orders {
		got = append(got, order)
	}
	if want := []string{"hold 1", "resume", "hold 2"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestTheServedNodeAnswersTheAppsHold(t *testing.T) {
	reader, writer := io.Pipe()
	out, in := io.Pipe()
	defer out.Close()
	err := serveForApp(userHost{}, NodeOptions{}, AppPipes{In: reader, Out: in}, func() {}, func(ctx context.Context, opts NodeOptions, _ userHost) error {
		if opts.Idle == nil {
			return errors.New("the node can't be asked whether it is idle")
		}
		opts.activity.set("turns", func() []nodeactivity.Item { return []nodeactivity.Item{{Kind: nodeactivity.Turn}} })
		go func() { _, _ = io.WriteString(writer, "hold 7\n") }()
		lines := bufio.NewScanner(out)
		for lines.Scan() {
			if reply, found := nodeactivity.ParseHoldReply(lines.Text()); found {
				if reply.Number != 7 || reply.Quiet {
					t.Errorf("%+v", reply)
				}
				break
			}
		}
		_ = writer.Close()
		<-ctx.Done()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestANodeThatRefusesWorkForItsAccountIsStillHeldAndSaysBothApart(t *testing.T) {
	state := scratchNodeState(t)
	state.work.use(func() error { return errNodeActsAsRoot }, func(string) {})
	reader, writer := io.Pipe()
	out, in := io.Pipe()
	defer out.Close()
	hold := WorkSwitch(state)
	err := serveForApp(userHost{state: state}, NodeOptions{Hold: hold}, AppPipes{In: reader, Out: in}, func() {}, func(ctx context.Context, opts NodeOptions, _ userHost) error {
		opts.Idle.Set(func() (func(), bool) { return func() {}, true })
		lines := bufio.NewScanner(out)
		for _, want := range []string{"taskto-refuses-work passwordless", `taskto-activity {"paused":false,"running":[]}`} {
			if !lines.Scan() || lines.Text() != want {
				t.Fatalf("the node said %q, want %q", lines.Text(), want)
			}
		}
		go func() { _, _ = io.WriteString(writer, "hold 1\n") }()
		if !lines.Scan() || lines.Text() != "taskto-held 1 yes" {
			t.Fatalf("the hold is answered with %q", lines.Text())
		}
		if !state.work.held.Load() || hold.Now() != nodeactivity.UnsafeAccount || hold.Paused() {
			t.Errorf("held %v, new work is %q, paused %v", state.work.held.Load(), hold.Now(), hold.Paused())
		}
		state.work.use(func() error { return nil }, func(string) {})
		if !lines.Scan() || lines.Text() != "taskto-refuses-work nothing" {
			t.Fatalf("an ordinary account while held is told as %q", lines.Text())
		}
		if hold.Now() != nodeactivity.Paused {
			t.Errorf("the held node takes new work: %q", hold.Now())
		}
		_ = writer.Close()
		<-ctx.Done()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

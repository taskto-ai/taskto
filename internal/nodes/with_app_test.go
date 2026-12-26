//go:build linux || darwin || windows

package nodes

import (
	"context"
	"io"
	"testing"
	"time"
)

func TestTheNodeEndsWithTheAppThatStartedIt(t *testing.T) {
	reader, writer := io.Pipe()
	late := make(chan struct{})
	ctx := UntilAppEnds(context.Background(), reader, time.Millisecond, func() { close(late) })
	if _, err := writer.Write([]byte("anything the app writes\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
		t.Fatal("the node ended while the app held its pipe")
	case <-late:
		t.Fatal("the limit ran while the app held its pipe")
	case <-time.After(30 * time.Millisecond):
	}
	_ = writer.Close()
	for _, ended := range []<-chan struct{}{ctx.Done(), late} {
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatal("the node outlived its app")
		}
	}
}

func TestTheLimitRunsEvenWhenTheTurnsNeverEnd(t *testing.T) {
	reader, writer := io.Pipe()
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	late := make(chan struct{})
	untilAppEnds(t.Context(), reader, time.Millisecond, func() { <-stuck }, func() { close(late) })
	_ = writer.Close()
	select {
	case <-late:
	case <-time.After(5 * time.Second):
		t.Fatal("ending the turns kept the node past its limit")
	}
}

func TestAnAppThatIsAlreadyGoneEndsTheNodeAtOnce(t *testing.T) {
	reader, writer := io.Pipe()
	_ = writer.Close()
	select {
	case <-UntilAppEnds(context.Background(), reader, time.Hour, func() {}).Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the node started without its app")
	}
}

func TestANodeTheAppStartedNeverUpdatesItself(t *testing.T) {
	host := userHost{updater: func(func() (func(), bool)) *nodeUpdater { return nil }}
	reader, writer := io.Pipe()
	served := false
	err := serveForApp(host, NodeOptions{}, AppPipes{In: reader, Out: io.Discard}, func() {}, func(ctx context.Context, opts NodeOptions, host userHost) error {
		served = true
		if opts.activity == nil || !opts.activity.app {
			t.Error("the node does not report that the app runs it")
		}
		if host.updater != nil {
			t.Error("the node has an updater of its own beside the app's")
		}
		_ = writer.Close()
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			t.Error("the node outlived its app")
		}
		return nil
	})
	if err != nil || !served {
		t.Fatalf("served %v: %v", served, err)
	}
}

func TestOnlyAnAppThatSaysSoEndsTheTurnsForGood(t *testing.T) {
	for said, want := range map[string]bool{
		"end\n": true, "hold 1\nresume\nend\r\n": true,
		"": false, "resume\n": false, "end": false, "ending\n": false, " end\n": false,
	} {
		reader, writer := io.Pipe()
		ended := false
		err := serveForApp(userHost{}, NodeOptions{}, AppPipes{In: reader, Out: io.Discard}, func() {}, func(ctx context.Context, opts NodeOptions, _ userHost) error {
			opts.activity.endWith(func() {
				ended = true
				if ctx.Err() != nil {
					t.Errorf("%q: the node was closed before its turns were ended", said)
				}
			})
			if _, err := io.WriteString(writer, said); err != nil {
				t.Error(err)
			}
			_ = writer.Close()
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
				t.Errorf("%q: the node outlived its app", said)
			}
			return nil
		})
		if err != nil || ended != want {
			t.Errorf("%q: ended for good %v, want %v: %v", said, ended, want, err)
		}
	}
}

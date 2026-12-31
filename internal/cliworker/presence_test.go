//go:build unix

package cliworker_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "presence")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func listenAt(t *testing.T, socket string) *net.UnixListener {
	t.Helper()
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func TestAWorkerIsAwayOnlyWhenNothingListensAtItsSocket(t *testing.T) {
	ctx := context.Background()
	want := func(t *testing.T, socket string, p cliworker.Presence) {
		t.Helper()
		if got := cliworker.PresenceAt(ctx, socket); got != p {
			t.Fatalf("presence = %s, want %s", got, p)
		}
	}
	t.Run("no socket", func(t *testing.T) {
		want(t, filepath.Join(socketDir(t), "worker.sock"), cliworker.PresenceAway)
	})
	t.Run("a socket nobody listens at", func(t *testing.T) {
		socket := filepath.Join(socketDir(t), "worker.sock")
		l := listenAt(t, socket)
		l.SetUnlinkOnClose(false)
		_ = l.Close()
		want(t, socket, cliworker.PresenceAway)
	})
	t.Run("no socket is configured", func(t *testing.T) { want(t, "", cliworker.PresenceUnknown) })
	t.Run("the socket's folder isn't there", func(t *testing.T) {
		want(t, filepath.Join(socketDir(t), "missing", "worker.sock"), cliworker.PresenceUnknown)
	})
	t.Run("a link is left at the socket", func(t *testing.T) {
		dir := socketDir(t)
		for name, to := range map[string]string{"a missing folder": filepath.Join(dir, "missing", "worker.sock"), "a missing socket": filepath.Join(dir, "other.sock")} {
			link := filepath.Join(socketDir(t), "worker.sock")
			if err := os.Symlink(to, link); err != nil {
				t.Fatal(err)
			}
			if got := cliworker.PresenceAt(ctx, link); got != cliworker.PresenceUnknown {
				t.Errorf("a link to %s: presence = %s", name, got)
			}
		}
	})
	t.Run("the socket's folder can't be opened", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root opens every folder")
		}
		dir := filepath.Join(socketDir(t), "closed")
		if err := os.Mkdir(dir, 0o000); err != nil {
			t.Fatal(err)
		}
		want(t, filepath.Join(dir, "worker.sock"), cliworker.PresenceUnknown)
	})
	t.Run("it takes the connection and says nothing sensible", func(t *testing.T) {
		socket := filepath.Join(socketDir(t), "worker.sock")
		l := listenAt(t, socket)
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				_ = c.Close()
			}
		}()
		want(t, socket, cliworker.PresenceUnknown)
	})
	t.Run("any reply counts", func(t *testing.T) {
		socket := filepath.Join(socketDir(t), "worker.sock")
		srv := &http.Server{Handler: http.NotFoundHandler(), ReadHeaderTimeout: time.Second}
		l := listenAt(t, socket)
		go func() { _ = srv.Serve(l) }()
		t.Cleanup(func() { _ = srv.Close() })
		want(t, socket, cliworker.PresenceAnswers)
	})
}

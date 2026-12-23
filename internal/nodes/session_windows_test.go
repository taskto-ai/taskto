package nodes

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsec"
)

func testWindowsSession(t *testing.T) *windowsSession {
	t.Helper()
	root := windowsState(t)
	s, err := nodeSession(root.dir, root.policy.Owner)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.lock.Close() })
	return s
}

func windowsLog(t *testing.T, s *windowsSession, name string) string {
	t.Helper()
	f, err := s.policy.Open(s.dir, name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestWindowsGateSessionState(t *testing.T) {
	s := testWindowsSession(t)
	root := filepath.Dir(filepath.Dir(filepath.Dir(s.dir)))
	if second, err := nodeSession(root, s.policy.Owner); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		if second != nil {
			_ = second.lock.Close()
		}
		t.Fatal("second session", err)
	}
	if s.record("untrusted\ntext") == nil {
		t.Fatal("logged arbitrary event")
	}
	if err := s.policy.WriteNew(s.dir, "session.log", []byte(strings.Repeat("x", sessionLogLimit))); err != nil {
		t.Fatal(err)
	}
	if err := s.record("online"); err != nil {
		t.Fatal(err)
	}
	if len(windowsLog(t, s, "session.old")) != sessionLogLimit || !strings.HasSuffix(windowsLog(t, s, "session.log"), " online\n") {
		t.Fatal("rotation")
	}
	if err := s.policy.Replace(s.dir, "session.log", []byte(strings.Repeat("y", sessionLogLimit+1))); err != nil {
		t.Fatal(err)
	}
	if err := s.record("started"); err != nil {
		t.Fatal(err)
	}
	if windowsLog(t, s, "session.old") != strings.Repeat("y", sessionLogLimit) || !strings.HasSuffix(windowsLog(t, s, "session.log"), " started\n") {
		t.Fatal("oversized log prevented bounded rotation")
	}
	if err := os.Link(filepath.Join(s.dir, "session.log"), filepath.Join(s.dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := s.record("offline"); !errors.Is(err, winsec.ErrObject) {
		t.Fatal("linked log", err)
	}
}

func TestWindowsGateSessionRequiresPin(t *testing.T) {
	for _, previous := range []string{"unknown", "gone", "invalid"} {
		t.Run(previous, func(t *testing.T) {
			s := testWindowsSession(t)
			peer, node := net.Pipe()
			defer peer.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- s.serve(ctx, node, previous) }()
			switch previous {
			case "unknown":
				cancel()
			case "gone":
				if err := peer.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
				if _, err := peer.Write(make([]byte, pinFrameLen)); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				if err == nil || previous == "gone" && !errors.Is(err, errPinFrame) || previous == "invalid" && !errors.Is(err, errTunnelProtocol) {
					t.Fatal("unexpected result before pin", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("hung before pin")
			}
			if _, err := os.Stat(filepath.Join(s.dir, "session.log")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("session started before pin", err)
			}
		})
	}
}

func TestWindowsGateSessionStopsOnRevocation(t *testing.T) {
	s := testWindowsSession(t)
	peer, node := net.Pipe()
	defer peer.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.serve(ctx, node, "gone") }()
	if _, err := peer.Write(encodePinFrame(testAccount, testMark)); err != nil {
		t.Fatal(err)
	}
	w := linkWriter{conn: peer, limit: 5 * time.Second}
	if err := w.write(frameStop, stopRevoked, nil); err != nil {
		t.Fatal(err)
	}
	awaitGate(t, "node revocation", func() bool {
		data, err := os.ReadFile(filepath.Join(s.dir, "session.log"))
		return err == nil && strings.Contains(string(data), " revoked\n")
	})
	select {
	case err := <-done:
		t.Fatal("restarted revoked gate", err)
	default:
	}
	if _, err := peer.Write([]byte{frameOpen, 0, 0, 0, 1, 0, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, errLinkFrame) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("opened another tunnel after revocation")
	}
}

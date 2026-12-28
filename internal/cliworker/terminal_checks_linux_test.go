package cliworker

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/privcheck"
)

func goodTerminalHost() terminalHost {
	return terminalHost{
		initName: func() ([]byte, error) { return []byte("docker-init\n"), nil },
		parent:   1,
		uid:      0,
		statfs: func(path string, st *unix.Statfs_t) error {
			if path == "/" {
				st.Flags = unix.ST_RDONLY
			} else {
				st.Type = unix.TMPFS_MAGIC
			}
			return nil
		},
		readDir:    func(string) ([]os.DirEntry, error) { return nil, nil },
		interfaces: func() ([]net.Interface, error) { return []net.Interface{{Name: "lo", Flags: net.FlagLoopback}}, nil },
		setuid:     func() ([]string, []string, error) { return nil, nil, nil },
	}
}

func TestTerminalHostAcceptsTheIsolatedContainer(t *testing.T) {
	if err := goodTerminalHost().check(); err != nil {
		t.Fatal(err)
	}
	tini := goodTerminalHost()
	tini.initName = func() ([]byte, error) { return []byte("tini\n"), nil }
	if err := tini.check(); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalRefusalNamesTheFailedCheck(t *testing.T) {
	secret := errors.New("private detail")
	statfs := func(at string, change func(*unix.Statfs_t) error) func(string, *unix.Statfs_t) error {
		good := goodTerminalHost().statfs
		return func(path string, st *unix.Statfs_t) error {
			if err := good(path, st); err != nil || path != at {
				return err
			}
			return change(st)
		}
	}
	unreadable := func(*unix.Statfs_t) error { return secret }
	for _, c := range []struct {
		name  string
		spoil func(*terminalHost)
		want  string
	}{
		{"init unreadable", func(h *terminalHost) { h.initName = func() ([]byte, error) { return nil, secret } },
			"init check failed: the name of process 1 can't be read"},
		{"another init", func(h *terminalHost) { h.initName = func() ([]byte, error) { return []byte("private detail\n"), nil } },
			"init check failed: process 1 is not tini or docker-init"},
		{"another parent", func(h *terminalHost) { h.parent = 7 },
			"init check failed: the worker's parent is not process 1"},
		{"not root", func(h *terminalHost) { h.uid = 1000 },
			"user check failed: the worker is not the container's root"},
		{"root unreadable", func(h *terminalHost) { h.statfs = statfs("/", unreadable) },
			"root filesystem check failed: its mount can't be read"},
		{"root writable", func(h *terminalHost) {
			h.statfs = statfs("/", func(st *unix.Statfs_t) error { st.Flags = 0; return nil })
		}, "root filesystem check failed: it is not read-only"},
		{"homes missing", func(h *terminalHost) { h.statfs = statfs(terminalHomes, unreadable) },
			"homes check failed: /terminal-homes is missing or its mount can't be read"},
		{"homes on disk", func(h *terminalHost) {
			h.statfs = statfs(terminalHomes, func(st *unix.Statfs_t) error { st.Type = unix.EXT4_SUPER_MAGIC; return nil })
		}, "homes check failed: /terminal-homes is not a tmpfs"},
		{"homes unlistable", func(h *terminalHost) { h.readDir = func(string) ([]os.DirEntry, error) { return nil, secret } },
			"homes check failed: /terminal-homes can't be listed"},
		{"homes used", func(h *terminalHost) {
			h.readDir = func(string) ([]os.DirEntry, error) { return make([]os.DirEntry, 1), nil }
		},
			"homes check failed: /terminal-homes is not empty"},
		{"interfaces unlistable", func(h *terminalHost) { h.interfaces = func() ([]net.Interface, error) { return nil, secret } },
			"network check failed: the interfaces can't be listed"},
		{"no interface", func(h *terminalHost) { h.interfaces = func() ([]net.Interface, error) { return nil, nil } },
			"network check failed: found 0 interfaces, want only loopback"},
		{"tunnel interfaces that are down", func(h *terminalHost) {
			h.interfaces = func() ([]net.Interface, error) {
				return []net.Interface{{Name: "lo", Flags: net.FlagLoopback}, {Name: "tunl0"}, {Name: "sit0"}}, nil
			}
		}, "network check failed: found 3 interfaces, want only loopback"},
		{"a network", func(h *terminalHost) {
			h.interfaces = func() ([]net.Interface, error) { return []net.Interface{{Name: "eth0", Flags: net.FlagUp}}, nil }
		}, "network check failed: the only interface is not loopback"},
		{"image unscannable", func(h *terminalHost) { h.setuid = func() ([]string, []string, error) { return nil, nil, secret } },
			"image check failed: its files can't be scanned"},
		{"setuid program", func(h *terminalHost) {
			h.setuid = func() ([]string, []string, error) { return []string{"/private detail"}, nil, nil }
		}, "image check failed: it has a setuid or setgid program"},
		{"unreadable file", func(h *terminalHost) {
			h.setuid = func() ([]string, []string, error) { return nil, []string{"/private detail"}, nil }
		}, "image check failed: some of its files can't be read"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := goodTerminalHost()
			c.spoil(&h)
			err := h.check()
			if !errors.Is(err, ErrTerminalDisabled) {
				t.Fatalf("check() = %v, want a refusal", err)
			}
			var log bytes.Buffer
			slog.New(slog.NewTextHandler(&log, nil)).Error("terminal worker stopped", "err", err)
			if !strings.Contains(log.String(), ErrTerminalDisabled.Error()+": "+c.want) {
				t.Errorf("the log %q does not say %q", log.String(), c.want)
			}
			if strings.Contains(log.String(), "private detail") {
				t.Errorf("the log %q holds what was read from the system", log.String())
			}
		})
	}
}

func TestTerminalHostRefusesAnImageWithAFileItCannotStat(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("needs a directory that can be listed and not searched")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "listed")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := goodTerminalHost()
	h.setuid = func() ([]string, []string, error) {
		found, unreadable, _, err := privcheck.SetuidFiles(root, 1)
		return found, unreadable, err
	}
	if err := h.check(); err != nil {
		t.Fatalf("an image whose files can all be checked: %v", err)
	}
	if err := os.Chmod(dir, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := h.check(); !errors.Is(err, ErrTerminalDisabled) || !strings.Contains(err.Error(), "some of its files can't be read") {
		t.Fatalf("check() = %v, want a refusal", err)
	}
}

func TestTerminalWorkerSaysWhyItRefusesOutsideItsContainer(t *testing.T) {
	err := RunTerminalWorker(t.Context(), nil)
	if !errors.Is(err, ErrTerminalDisabled) || !strings.Contains(err.Error(), " check failed: ") {
		t.Fatalf("RunTerminalWorker() = %v, want a refusal that names a check", err)
	}
}

func TestATerminalContainerThatCannotIsolateStaysUpUntilItIsStopped(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- RunTerminalContainer(ctx, nil) }()
	select {
	case err := <-done:
		t.Fatalf("it exited, so Docker would restart it for ever: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	stop()
	if err := <-done; err != nil {
		t.Fatalf("a stop is not a failure: %v", err)
	}
	if err := RunTerminalContainer(t.Context(), []string{"another"}); !errors.Is(err, ErrTerminalDisabled) {
		t.Fatalf("a wrong command = %v, want a refusal at once", err)
	}
}

func TestATerminalWorkerIsKnownByItsRefusalOfAnEmptyOpen(t *testing.T) {
	path := filepath.Join(shortDir(t), "t.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dial := func() net.Conn {
		t.Helper()
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	if refusesAnEmptyOpen(dial()) {
		t.Fatal("a listener that never answers passed for a worker")
	}
	if c, err := ln.Accept(); err != nil {
		t.Fatal(err)
	} else {
		c.Close()
	}
	go func() {
		if c, err := ln.Accept(); err == nil {
			(&Worker{}).serveTerminal(t.Context(), c, os.Getuid())
		}
	}()
	if !refusesAnEmptyOpen(dial()) {
		t.Fatal("a worker that answers wasn't found")
	}
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "tt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

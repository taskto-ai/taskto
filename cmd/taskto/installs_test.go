//go:build unix

package main

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/serversettings"
)

func TestAWorkerIsReadyOnlyWhileItAnswersOnItsSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "tt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "w.sock")
	state := func(socket string) serversettings.Install {
		return workerInstall(t.Context(), socket, filepath.Join(dir, "t.sock"), "cli_workers")
	}
	if got := state(""); got != serversettings.InstallUnsupported {
		t.Fatalf("no socket named: %s", got)
	}
	if got := state(socket); got != serversettings.InstallMissing {
		t.Fatalf("no worker: %s", got)
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{}, 1)
	srv := &http.Server{ReadHeaderTimeout: time.Second, ConnState: func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			closed <- struct{}{}
		}
	}, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/occupancy" {
			_, _ = w.Write([]byte(`{"running":0,"waiting":0,"max_turns":8,"max_per_user":3,"busiest_person":0}`))
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	if got := state(socket); got != serversettings.InstallReady {
		t.Fatalf("a worker that answers: %s", got)
	}
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the check left its connection open")
	}
	_ = srv.Close()
	if got := state(socket); got != serversettings.InstallMissing {
		t.Fatalf("a worker that stopped: %s", got)
	}
}

func TestTheWorkersAreNotOfferedWhileTheirProxyCannotListen(t *testing.T) {
	dir, err := os.MkdirTemp("", "tt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "w.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"running":0,"waiting":0,"max_turns":8,"max_per_user":3,"busiest_person":0}`))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = taken.Close() })
	_, port, _ := net.SplitHostPort(taken.Addr().String())
	for _, tc := range []struct {
		listen string
		on     bool
		want   serversettings.Install
	}{
		{taken.Addr().String(), false, serversettings.InstallProxyBlocked},
		{"localhost.:" + port, false, serversettings.InstallProxyBlocked},
		{"127.0.0.1:65536", false, serversettings.InstallProxyBlocked},
		{taken.Addr().String(), true, serversettings.InstallReady},
		{"127.0.0.1:0", false, serversettings.InstallReady},
		{"unix:/run/taskto-cli/proxy/proxy.sock", false, serversettings.InstallReady},
		{"", false, serversettings.InstallReady},
	} {
		installs := installsOf(t.Context(), config.Config{CLIWorkerSocket: socket, CLIProxyListen: tc.listen}, "", func() bool { return tc.on })
		if got := installs.Worker(t.Context(), "cli_workers"); got != tc.want {
			t.Errorf("%+v: %s", tc, got)
		}
	}
}

func TestTheTerminalWorkerNeedsItsVolumeAndARootPeer(t *testing.T) {
	dir, err := os.MkdirTemp("", "tt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	state := func(socket string) serversettings.Install {
		return workerInstall(t.Context(), "/run/worker.sock", socket, "terminals")
	}
	if got := state(filepath.Join(dir, "absent", "t.sock")); got != serversettings.InstallUnsupported {
		t.Fatalf("no volume: %s", got)
	}
	socket := filepath.Join(dir, "t.sock")
	if got := state(socket); got != serversettings.InstallMissing {
		t.Fatalf("no worker: %s", got)
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if got := state(socket); got != serversettings.InstallMissing {
		t.Fatalf("a listener that never answers: %s", got)
	}
}

func TestTheAgentIsNotOfferedWhereItsProgramOrSocketCannotBeUsed(t *testing.T) {
	entry := filepath.Join(t.TempDir(), "index.js")
	if err := os.WriteFile(entry, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	good := config.Config{Agent: true, AgentNode: "sh", AgentEntry: entry, DataDir: "/srv/taskto"}
	if !agentUsable(t.Context(), good) {
		t.Fatal("a complete install isn't offered")
	}
	for name, change := range map[string]func(*config.Config){
		"no Node.js":           func(c *config.Config) { c.AgentNode = "no-such-node" },
		"no program":           func(c *config.Config) { c.AgentEntry = entry + ".gone" },
		"a data path too long": func(c *config.Config) { c.DataDir = "/" + strings.Repeat("d", 100) },
	} {
		cfg := good
		change(&cfg)
		if agentUsable(t.Context(), cfg) {
			t.Errorf("%s: offered", name)
		}
	}
}

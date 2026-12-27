//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/serversettings"
)

type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(loadWait); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

type settingsReply struct {
	Settings []struct {
		Name    string `json:"name"`
		Value   string `json:"value"`
		Pending bool   `json:"pending_restart"`
	} `json:"settings"`
	Restart struct {
		Instance string   `json:"instance"`
		Pending  []string `json:"pending"`
	} `json:"restart"`
}

func TestARestartAskedOnTheScreenStartsTheSameProcessAgainWithTheSavedSettings(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()
	dir := t.TempDir()
	file := filepath.Join(dir, "taskto.toml")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	good := fmt.Sprintf("addr = %q\ndata_dir = %q\ninsecure_cookies = true\ncli_workers = \"off\"\n", addr, filepath.Join(dir, "data"))
	write(good)
	logs := &lockedLog{}
	cmd := exec.Command(taskToBinary(t), "-config", file)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TASKTO_PUSH_CONTACT=mailto:kept@example.org"}
	cmd.Stderr = logs
	mirrored := &lockedLog{}
	cmd.Stdout = mirrored
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	token := regexp.MustCompile(`setup_token=([A-Za-z0-9_-]{43})`)
	waitUntil(t, "the first start", func() bool {
		return token.MatchString(logs.String()) && strings.Contains(logs.String(), "taskto listening")
	})
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	call := func(method, path string, body, into any) (int, error) {
		raw, _ := json.Marshal(body)
		req, err := http.NewRequest(method, "http://"+addr+path, bytes.NewReader(raw))
		if err != nil {
			return 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://"+addr)
		res, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		defer func() { _ = res.Body.Close() }()
		data, err := io.ReadAll(res.Body)
		if err == nil && into != nil {
			err = json.Unmarshal(data, into)
		}
		return res.StatusCode, err
	}
	must := func(want int, method, path string, body, into any) {
		t.Helper()
		if code, err := call(method, path, body, into); err != nil || code != want {
			t.Fatalf("%s %s: %d %v, want %d", method, path, code, err, want)
		}
	}
	must(http.StatusCreated, http.MethodPost, "/api/setup", map[string]any{"setup_token": token.FindStringSubmatch(logs.String())[1],
		"name": "Owner", "email": "owner@example.com", "password": "correct horse battery staple", "workspace_name": "Home"}, nil)
	const settings = "/api/workspaces/1/server-settings"
	var before settingsReply
	must(http.StatusOK, http.MethodPatch, settings, map[string]any{"changes": []any{map[string]any{"name": "record_page_size", "value": "50"}, map[string]any{"name": "audit_log_stdout", "value": "true"}}, "password": "correct horse battery staple"}, &before)
	if fmt.Sprint(before.Restart.Pending) != "[audit_log_stdout record_page_size]" {
		t.Fatalf("waiting for the restart: %v", before.Restart.Pending)
	}
	ask := map[string]any{"instance": before.Restart.Instance}

	for what, text := range map[string]struct{ file, reason string }{
		"a config file with a mistake": {good + "no_such_setting = 1\n", "host_config"},
		"another address":              {strings.Replace(good, addr, "127.0.0.1:1", 1), "address"},
	} {
		write(text.file)
		var refused struct {
			Params struct {
				Reason string `json:"reason"`
			} `json:"params"`
		}
		must(http.StatusConflict, http.MethodPost, settings+"/restart", ask, &refused)
		if refused.Params.Reason != text.reason {
			t.Errorf("%s: refused with %q, want %q", what, refused.Params.Reason, text.reason)
		}
		var still settingsReply
		must(http.StatusOK, http.MethodGet, settings, nil, &still)
		if still.Restart.Instance != before.Restart.Instance {
			t.Fatalf("%s: a refused restart stopped the server", what)
		}
	}
	write(good)

	must(http.StatusAccepted, http.MethodPost, settings+"/restart", ask, nil)
	var after settingsReply
	waitUntil(t, "the server to come back", func() bool {
		after = settingsReply{}
		code, err := call(http.MethodGet, settings, nil, &after)
		return err == nil && code == http.StatusOK && after.Restart.Instance != before.Restart.Instance
	})
	select {
	case err := <-exited:
		t.Fatalf("the process ended instead of starting again: %v\n%s", err, logs)
	default:
	}
	if len(after.Restart.Pending) != 0 {
		t.Errorf("still waiting after the restart: %v", after.Restart.Pending)
	}
	for _, s := range after.Settings {
		if (s.Name == "record_page_size" && s.Value != "50") || (s.Name == "push_contact" && s.Value != "mailto:kept@example.org") {
			t.Errorf("%s is %q after the restart", s.Name, s.Value)
		}
	}
	if mirrored.String() != "" {
		t.Errorf("events were written before the switch was on: %q", mirrored)
	}
	must(http.StatusOK, http.MethodPatch, settings, map[string]any{"changes": []any{map[string]any{"name": "record_page_size", "value": "60"}}}, nil)
	waitUntil(t, "the audit event on standard output", func() bool { return strings.Contains(mirrored.String(), `"msg":"audit"`) })
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("stopping the restarted server: %v\n%s", err, logs)
		}
	case <-time.After(loadWait):
		t.Fatal("the restarted server doesn't stop on SIGTERM")
	}
}

func TestAStopAskedDuringTheRestartIsKept(t *testing.T) {
	_, release := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	asked := make(chan os.Signal, 1)
	signal.Notify(asked, syscall.SIGTERM)
	spare := make(chan os.Signal, 1)
	signal.Notify(spare, syscall.SIGTERM)
	defer signal.Stop(spare)
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	<-spare
	if !askedToStop(release, asked) {
		t.Fatal("the stop was forgotten")
	}
	if askedToStop(func() {}, make(chan os.Signal, 1)) {
		t.Fatal("a stop nobody asked for")
	}
}

func TestARestartChecksTheProvidersFileAsAStartDoes(t *testing.T) {
	dir := t.TempDir()
	entry, file := filepath.Join(dir, "index.js"), filepath.Join(dir, "providers.json")
	if err := os.WriteFile(entry, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{AgentNode: os.Args[0], AgentEntry: entry, AgentProviders: file}
	for text, ok := range map[string]bool{
		`{}`:                               false,
		`{"providers": [1]}`:               false,
		`{"providers": [{"id": "cli-x"}]}`: false,
		`{"providers": [{"id": "house", "kind": "script"}]}`: true,
	} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := agentFiles(cfg); (err == nil) != ok {
			t.Errorf("%s: %v", text, err)
		}
	}
}

func TestARestartIsRefusedWhenTheWorkersProxyLostItsAddressSinceTheSave(t *testing.T) {
	dir := t.TempDir()
	sqlDB, err := db.Open(t.Context(), filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('cli_workers', 'container', '2026-12-05T10:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Close() })
	environ := []string{"TASKTO_ADDR=127.0.0.1:1", "TASKTO_DATA_DIR=" + dir, "TASKTO_CLI_WORKER_SOCKET=" + filepath.Join(dir, "w.sock"),
		"TASKTO_CLI_PROXY_LISTEN=" + proxy.Addr().String(), "TASKTO_CLI_PROXY_URL=http://taskto:8081"}
	r := newRestarter([]string{"taskto"}, environ, func() {})
	host, err := config.Load(nil, r.getenv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	on := false
	r.bind(host, sqlDB, key, func() bool { return on })
	var refused *serversettings.RestartRefusal
	if err := r.Check(t.Context()); !errors.As(err, &refused) || refused.Reason != serversettings.RestartHostConfig || !strings.Contains(err.Error(), "-cli-proxy-listen") {
		t.Fatalf("another program has the proxy's address: %v", err)
	}
	on = true
	if err := r.Check(t.Context()); err != nil {
		t.Fatalf("the running server's own proxy has it: %v", err)
	}
	on = false
	_ = proxy.Close()
	if err := r.Check(t.Context()); err != nil {
		t.Fatalf("the address is free again: %v", err)
	}
}

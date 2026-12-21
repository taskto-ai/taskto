//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/lockfile"
)

func buildTaskto(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "taskto")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func isolatedEnv(t *testing.T) []string {
	t.Helper()
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
}

func startTaskto(t *testing.T, bin, dataDir string) (*serverProcess, string) {
	t.Helper()
	s := &serverProcess{cmd: exec.Command(bin, "-addr", "127.0.0.1:0", "-data-dir", dataDir, "-insecure-cookies"), output: &lockedBuffer{}}
	s.cmd.Env = isolatedEnv(t)
	s.cmd.Stdout = s.output
	s.cmd.Stderr = s.output
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s.cmd.ProcessState == nil {
			_ = s.cmd.Process.Kill()
			_ = s.cmd.Wait()
		}
		if t.Failed() {
			t.Logf("server %d output:\n%s", s.cmd.Process.Pid, s.output.String())
		}
	})
	var addr string
	waitFor(t, "the server to listen", func() bool {
		m := listeningAddr.FindStringSubmatch(s.output.String())
		if m != nil {
			addr = m[1]
		}
		return m != nil
	})
	return s, addr
}

func runTaskto(t *testing.T, bin string, stdin io.Reader, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = isolatedEnv(t)
	cmd.Stdin = stdin
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func stopTaskto(t *testing.T, s *serverProcess) {
	t.Helper()
	if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := s.cmd.Wait(); err != nil {
		t.Fatalf("server after SIGTERM: %v\n%s", err, s.output.String())
	}
}

func entryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names
}

type cardWriters struct {
	client *mountedClient
	path   string
	target int64
	acked  atomic.Int64
	enough chan struct{}
	once   sync.Once
	mu     sync.Mutex
	titles []string
}

func (w *cardWriters) post(title string) error {
	raw, err := json.Marshal(map[string]string{"title": title, "column": "todo"})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, w.client.base+w.path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := w.client.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode != http.StatusCreated {
		return fmt.Errorf("status %d", res.StatusCode)
	}
	return nil
}

func (w *cardWriters) run(writers int) (wait func()) {
	var done sync.WaitGroup
	for id := range writers {
		done.Add(1)
		go func() {
			defer done.Done()
			for n := 0; ; n++ {
				title := fmt.Sprintf("card-%d-%d", id, n)
				if w.post(title) != nil {
					return
				}
				w.mu.Lock()
				w.titles = append(w.titles, title)
				w.mu.Unlock()
				if w.acked.Add(1) >= w.target {
					w.once.Do(func() { close(w.enough) })
				}
			}
		}()
	}
	return done.Wait
}

func personalBoardPath(t *testing.T, c *mountedClient, workspace int64) string {
	t.Helper()
	var spaces struct {
		Spaces []struct {
			ID   int64  `json:"id"`
			Kind string `json:"kind"`
		} `json:"spaces"`
	}
	if err := json.Unmarshal(c.expect(http.StatusOK, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces", workspace), nil), &spaces); err != nil || len(spaces.Spaces) == 0 {
		t.Fatalf("spaces: %v", err)
	}
	space := fmt.Sprintf("/api/workspaces/%d/spaces/%d", workspace, spaces.Spaces[0].ID)
	var boards struct {
		Boards []struct {
			ID int64 `json:"id"`
		} `json:"boards"`
	}
	if err := json.Unmarshal(c.expect(http.StatusOK, http.MethodGet, space+"/boards", nil), &boards); err != nil || len(boards.Boards) == 0 {
		t.Fatalf("boards: %v", err)
	}
	return fmt.Sprintf("%s/boards/%d/cards", space, boards.Boards[0].ID)
}

func TestAServerKilledMidWriteLeavesAnIntactDatabaseAndStartsAgain(t *testing.T) {
	dir := shortDataDir(t)
	bin := buildTaskto(t, dir)
	dataDir := filepath.Join(dir, "data")

	first, addr := startTaskto(t, bin, dataDir)
	c := newMountedClient(t, addr)
	token := setupTokenLine.FindStringSubmatch(first.output.String())
	if token == nil {
		t.Fatalf("no setup token in:\n%s", first.output.String())
	}
	me := signUp(t, c, token[1])
	writers := &cardWriters{client: c, path: personalBoardPath(t, c, me.workspace), target: 60, enough: make(chan struct{})}
	wait := writers.run(4)

	select {
	case <-writers.enough:
	case <-time.After(time.Minute):
		t.Fatalf("only %d writes were acknowledged", writers.acked.Load())
	}
	if err := first.cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = first.cmd.Wait()
	wait()
	acked := slices.Clone(writers.titles)
	if len(acked) < int(writers.target) {
		t.Fatalf("%d acknowledged writes, want at least %d", len(acked), writers.target)
	}

	database, err := db.Open(context.Background(), filepath.Join(dataDir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	var integrity string
	if err := database.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity_check = %q, %v", integrity, err)
	}
	rows, err := database.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Fatal("foreign_key_check found a row that points at nothing")
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	stored := map[string]bool{}
	titles, err := database.Query(`SELECT title FROM cards`)
	if err != nil {
		t.Fatal(err)
	}
	for titles.Next() {
		var title string
		if err := titles.Scan(&title); err != nil {
			t.Fatal(err)
		}
		stored[title] = true
	}
	if err := titles.Close(); err != nil {
		t.Fatal(err)
	}
	for _, title := range acked {
		if !stored[title] {
			t.Fatalf("%s was acknowledged and is gone after the kill", title)
		}
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	second, addr := startTaskto(t, bin, dataDir)
	out := second.output.String()
	if strings.Contains(out, "applied migration") || strings.Contains(out, " ERROR ") {
		t.Fatalf("the restart migrated again or logged an error:\n%s", out)
	}
	if getHealthz(t, addr)["database"] != "ok" {
		t.Fatal("the restarted server is not healthy")
	}
	again := newMountedClient(t, addr)
	again.expect(http.StatusOK, http.MethodPost, "/api/login", map[string]string{"email": "owner@example.com", "password": mountedPassword})
	again.expect(http.StatusOK, http.MethodGet, writers.path, nil)
	stopTaskto(t, second)
}

func TestACommandOnALiveDataDirectoryIsRefusedNamingTheServerAndTheServerKeepsServing(t *testing.T) {
	dir := shortDataDir(t)
	bin := buildTaskto(t, dir)
	dataDir := filepath.Join(dir, "data")
	server, addr := startTaskto(t, bin, dataDir)
	holder := fmt.Sprintf("in use by another taskto process (pid %d)", server.cmd.Process.Pid)
	before := entryNames(t, dataDir)

	for _, args := range [][]string{
		{"-addr", "127.0.0.1:0", "-data-dir", dataDir},
		{"agent-compact", "-data-dir", dataDir},
	} {
		out, err := runTaskto(t, bin, nil, args...)
		if err == nil || !strings.Contains(out, holder) {
			t.Fatalf("taskto %v = %v\n%s\nwant a refusal containing %q", args, err, out, holder)
		}
	}
	out, err := runTaskto(t, bin, bytes.NewReader(nil), "restore", "-data-dir", dataDir, "-")
	if err == nil || !strings.Contains(out, "isn't empty") {
		t.Fatalf("restore into a live data directory = %v\n%s", err, out)
	}

	if getHealthz(t, addr)["database"] != "ok" {
		t.Fatal("the first server stopped serving")
	}
	if after := entryNames(t, dataDir); !slices.Equal(before, after) {
		t.Fatalf("refused commands changed the data directory: %v, then %v", before, after)
	}
	stopTaskto(t, server)
}

func TestACommandThatHoldsTheLockRefusesAServerAndWritesNothingAndTheLockEndsWithIt(t *testing.T) {
	dir := shortDataDir(t)
	bin := buildTaskto(t, dir)
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}

	restore := exec.Command(bin, "restore", "-data-dir", dataDir, "-")
	restore.Env = isolatedEnv(t)
	hold, err := restore.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var restoreOut lockedBuffer
	restore.Stdout, restore.Stderr = &restoreOut, &restoreOut
	if err := restore.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if restore.ProcessState == nil {
			_ = restore.Process.Kill()
			_ = restore.Wait()
		}
	})
	lockPath := filepath.Join(dataDir, lockfile.DataDirName)
	waitFor(t, "the restore to hold the data directory", func() bool {
		held, err := os.ReadFile(lockPath)
		return err == nil && strings.TrimSpace(string(held)) == strconv.Itoa(restore.Process.Pid)
	})
	holder := fmt.Sprintf("in use by another taskto process (pid %d)", restore.Process.Pid)

	for _, args := range [][]string{
		{"-addr", "127.0.0.1:0", "-data-dir", dataDir},
		{"agent-compact", "-data-dir", dataDir},
	} {
		out, err := runTaskto(t, bin, nil, args...)
		if err == nil || !strings.Contains(out, holder) {
			t.Fatalf("taskto %v while a restore runs = %v\n%s\nwant a refusal containing %q", args, err, out, holder)
		}
	}
	if names := entryNames(t, dataDir); !slices.Equal(names, []string{lockfile.DataDirName}) {
		t.Fatalf("refused processes wrote into the data directory: %v", names)
	}

	if err := hold.Close(); err != nil {
		t.Fatal(err)
	}
	if err := restore.Wait(); err == nil {
		t.Fatalf("a restore of an empty archive succeeded:\n%s", restoreOut.String())
	}
	server, addr := startTaskto(t, bin, dataDir)
	if getHealthz(t, addr)["database"] != "ok" {
		t.Fatal("the server is not healthy after the restore released the directory")
	}
	stopTaskto(t, server)
}

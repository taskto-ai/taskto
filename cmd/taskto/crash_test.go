//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/lockfile"
)

func isolatedEnv(t *testing.T) []string {
	t.Helper()
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
}

func startTaskto(t *testing.T, bin, dataDir string) (*serverProcess, string) {
	t.Helper()
	s := &serverProcess{cmd: exec.Command(bin, "-addr", "127.0.0.1:0", "-data-dir", dataDir, "-insecure-cookies"), output: &lockedBuffer{}}
	s.cmd.Env = isolatedEnv(t)
	s.cmd.WaitDelay = pipeDelay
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
	cmd.WaitDelay = pipeDelay
	cmd.Stdin = stdin
	out, err := cmd.CombinedOutput()
	return string(out), err
}

const (
	pipeDelay   = 10 * time.Second
	exitTimeout = 30 * time.Second
)

func waitProcess(t *testing.T, cmd *exec.Cmd) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(exitTimeout):
		_ = cmd.Process.Kill()
		err := <-done
		t.Fatalf("process %d did not exit within %s and was killed (%v)", cmd.Process.Pid, exitTimeout, err)
		return nil
	}
}

func stopTaskto(t *testing.T, s *serverProcess) {
	t.Helper()
	if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := waitProcess(t, s.cmd); err != nil {
		t.Fatalf("server after SIGTERM: %v\n%s", err, s.output.String())
	}
}

var errorLine = regexp.MustCompile(`(?m)^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}(\.\d+)? ERROR `)

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	root, err := os.OpenRoot(from)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := root.FS()
	err = fs.WalkDir(files, ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(to, filepath.FromSlash(rel))
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o700)
		case info.Mode().IsRegular():
			raw, err := fs.ReadFile(files, rel)
			if err != nil {
				return err
			}
			return os.WriteFile(target, raw, info.Mode().Perm())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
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
	bin := taskToBinary(t)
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
	_ = waitProcess(t, first.cmd)
	wait()
	if !strings.Contains(first.output.String(), "applied migration") {
		t.Fatalf("the first start did not log a migration, so the restart check below proves nothing:\n%s", first.output.String())
	}
	acked := slices.Clone(writers.titles)
	if len(acked) < int(writers.target) {
		t.Fatalf("%d acknowledged writes, want at least %d", len(acked), writers.target)
	}

	crashed := filepath.Join(dir, "crashed")
	copyTree(t, dataDir, crashed)
	database, err := db.Open(context.Background(), filepath.Join(crashed, db.FileName))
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
	if strings.Contains(out, "applied migration") || errorLine.MatchString(out) {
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

func TestASecondServerAndAgentCompactOnALiveDataDirectoryAreRefusedNamingTheServerAndTheServerKeepsServing(t *testing.T) {
	dir := shortDataDir(t)
	bin := taskToBinary(t)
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
	out, err := runTaskto(t, bin, bytes.NewReader(nil), "restore", "-without-removals-log", "-data-dir", dataDir, "-")
	if err == nil || !strings.Contains(out, "isn't empty") {
		t.Fatalf("restore into a data directory that has a server's files = %v\n%s, want the refusal of a directory that isn't empty", err, out)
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
	bin := taskToBinary(t)
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}

	restore := exec.Command(bin, "restore", "-without-removals-log", "-data-dir", dataDir, "-")
	restore.Env = isolatedEnv(t)
	restore.WaitDelay = pipeDelay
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
		{"restore", "-without-removals-log", "-data-dir", dataDir, "-"},
	} {
		out, err := runTaskto(t, bin, bytes.NewReader(nil), args...)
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
	if err := waitProcess(t, restore); err == nil {
		t.Fatalf("a restore of an empty archive succeeded:\n%s", restoreOut.String())
	}
	server, addr := startTaskto(t, bin, dataDir)
	if getHealthz(t, addr)["database"] != "ok" {
		t.Fatal("the server is not healthy after the restore released the directory")
	}
	stopTaskto(t, server)
}

const fakeResticScript = `#!/bin/sh
case "$1" in
cat) exit 0 ;;
backup) echo '{"message_type":"summary","snapshot_id":"abc12345","total_duration":0.1,"total_bytes_processed":10,"data_added":10}'; exit 0 ;;
esac
exit 1
`

func TestBackupScheduleRunsBesideALiveServerAndTakesNoDataDirectoryLock(t *testing.T) {
	dir := shortDataDir(t)
	bin := taskToBinary(t)
	dataDir := filepath.Join(dir, "data")
	server, addr := startTaskto(t, bin, dataDir)
	lockPath := filepath.Join(dataDir, lockfile.DataDirName)
	held, err := os.ReadFile(lockPath)
	if err != nil || strings.TrimSpace(string(held)) != strconv.Itoa(server.cmd.Process.Pid) {
		t.Fatalf("lock file = %q, %v; want the server's pid %d", held, err, server.cmd.Process.Pid)
	}
	restic := filepath.Join(dir, "restic")
	if err := os.WriteFile(restic, []byte(fakeResticScript), 0o700); err != nil {
		t.Fatal(err)
	}
	before := entryNames(t, dataDir)

	out, err := runTaskto(t, bin, nil, "backup-schedule", "-now", "-data-dir", dataDir, "-restic", restic)
	if err != nil || !strings.Contains(out, "saved snapshot abc12345") || strings.Contains(out, "in use by another taskto process") {
		t.Fatalf("backup-schedule beside a live server = %v\n%s", err, out)
	}
	if after, _ := os.ReadFile(lockPath); strings.TrimSpace(string(after)) != strconv.Itoa(server.cmd.Process.Pid) {
		t.Fatalf("the data directory's lock is %q after backup-schedule, want the server's pid", after)
	}
	want := slices.Sorted(slices.Values(append(slices.Clone(before), backup.StatusDir)))
	if after := entryNames(t, dataDir); !slices.Equal(after, want) {
		t.Fatalf("backup-schedule changed the data directory beyond its status: %v, then %v", before, after)
	}
	if getHealthz(t, addr)["database"] != "ok" {
		t.Fatal("the server stopped serving while backup-schedule ran")
	}
	stopTaskto(t, server)
}

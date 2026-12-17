package nodejobs

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var code uint32
	return windows.GetExitCodeProcess(h, &code) == nil && code == 259
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	var pid int
	eventually(t, "a pid file", func() bool {
		raw, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(raw)))
		return err == nil
	})
	return pid
}

func sleeper(path string) string {
	exe, _ := os.Executable()
	return `"` + exe + `" sleeper "` + path + `"`
}

func TestAJobRunsToTheEndWithItsExitCodeAndTail(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	req := request(t, "echo building& echo finished& exit 3", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the end", func() bool { return statusOf(t, e, req.ID) == Exited })
	info, err := e.Get(req.ID, TailMax)
	if err != nil || info.Exit == nil || *info.Exit != 3 || !strings.Contains(info.Tail, "building") || !strings.Contains(info.Tail, "finished") || info.Check() != nil {
		t.Fatalf("info %+v, err %v", info, err)
	}
}

func TestAJobOutlivesTheEngineThatStartedIt(t *testing.T) {
	root := t.TempDir()
	first := newEngine(t, root, nil)
	marker := filepath.Join(t.TempDir(), "pid")
	req := request(t, sleeper(marker), time.Hour)
	if _, err := first.Start(req); err != nil {
		t.Fatal(err)
	}
	pid := readPID(t, marker)
	first.Close()
	second := newEngine(t, root, nil)
	if got := statusOf(t, second, req.ID); got != Running || !alive(pid) {
		t.Fatalf("after the first engine ended the job is %q and its process alive is %v", got, alive(pid))
	}
	if info, err := second.Stop(req.ID); err != nil || info.Status != Stopped {
		t.Fatalf("stop: %+v, %v", info, err)
	}
	eventually(t, "the process to be gone", func() bool { return !alive(pid) })
}

func TestStoppingAJobEndsItsWholeProcessTree(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	dir := t.TempDir()
	child, grandchild := filepath.Join(dir, "child"), filepath.Join(dir, "grandchild")
	req := request(t, `start /b "" `+sleeper(child)+" & "+sleeper(grandchild), time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	childPID, grandPID := readPID(t, child), readPID(t, grandchild)
	if info, err := e.Stop(req.ID); err != nil || info.Status != Stopped {
		t.Fatalf("stop: %+v, %v", info, err)
	}
	eventually(t, "the tree to be gone", func() bool { return !alive(childPID) && !alive(grandPID) })
}

func TestAJobEndsAtItsOwnDeadline(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	marker := filepath.Join(t.TempDir(), "pid")
	req := request(t, sleeper(marker), 1500*time.Millisecond)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	pid := readPID(t, marker)
	eventually(t, "the deadline", func() bool { return statusOf(t, e, req.ID) == TimedOut })
	eventually(t, "the process to be gone", func() bool { return !alive(pid) })
}

func TestOnlyAFewJobsRunAtOnce(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	var started []string
	for range MaxRunning {
		req := request(t, sleeper(filepath.Join(t.TempDir(), "pid")), time.Hour)
		if _, err := e.Start(req); err != nil {
			t.Fatal(err)
		}
		started = append(started, req.ID)
	}
	if _, err := e.Start(request(t, "echo late", time.Hour)); !errors.Is(err, ErrLimit) {
		t.Fatalf("a fifth job: %v", err)
	}
	for _, id := range started {
		_, _ = e.Stop(id)
	}
}

func TestInvalidRequestsStartNothing(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	for name, mutate := range map[string]func(*Request){
		"no command":      func(r *Request) { r.Command = "" },
		"a bad id":        func(r *Request) { r.ID = `..\escape` },
		"a relative dir":  func(r *Request) { r.Dir = "work" },
		"a past deadline": func(r *Request) { r.Deadline = time.Now().Add(-time.Minute).UnixMilli() },
		"over 72 hours":   func(r *Request) { r.Deadline = time.Now().Add((MaxHours + 2) * time.Hour).UnixMilli() },
	} {
		req := request(t, "echo ok", time.Hour)
		mutate(&req)
		if _, err := e.Start(req); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

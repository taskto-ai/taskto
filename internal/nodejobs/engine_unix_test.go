//go:build unix

package nodejobs

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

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

func TestAJobRunsToTheEndWithItsExitCodeAndTail(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	req := request(t, "echo building; echo done >&2; exit 3", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the end", func() bool { return statusOf(t, e, req.ID) == Exited })
	info, err := e.Get(req.ID, TailMax)
	if err != nil || info.Exit == nil || *info.Exit != 3 || info.Tail != "building\ndone\n" || info.Conversation != 11 {
		t.Fatalf("info %+v, err %v", info, err)
	}
	if info.Check() != nil {
		t.Fatalf("the info is not valid: %v", info.Check())
	}
}

func TestAJobOutlivesTheEngineThatStartedIt(t *testing.T) {
	root := t.TempDir()
	first := newEngine(t, root, nil)
	marker := filepath.Join(t.TempDir(), "pid")
	req := request(t, "echo $$ > "+marker+"; sleep 60", time.Hour)
	if _, err := first.Start(req); err != nil {
		t.Fatal(err)
	}
	pid := readPID(t, marker)
	first.Close()
	second := newEngine(t, root, nil)
	if got := statusOf(t, second, req.ID); got != Running || !alive(pid) {
		t.Fatalf("after the first engine ended the job is %q and its process alive is %v", got, alive(pid))
	}
	if _, err := second.Stop(req.ID); err != nil {
		t.Fatal(err)
	}
}

func TestStoppingAJobEndsItsWholeProcessTree(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	dir := t.TempDir()
	child, grandchild := filepath.Join(dir, "child"), filepath.Join(dir, "grandchild")
	script := "sh -c 'sleep 60 & echo $! > " + grandchild + "; wait' & echo $! > " + child + "; wait"
	req := request(t, script, time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	childPID, grandPID := readPID(t, child), readPID(t, grandchild)
	info, err := e.Stop(req.ID)
	if err != nil || info.Status != Stopped {
		t.Fatalf("stop: %+v, %v", info, err)
	}
	eventually(t, "the tree to be gone", func() bool { return !alive(childPID) && !alive(grandPID) })
}

func TestAJobEndsAtItsOwnDeadline(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	marker := filepath.Join(t.TempDir(), "pid")
	req := request(t, "echo $$ > "+marker+"; sleep 60", 1500*time.Millisecond)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	pid := readPID(t, marker)
	eventually(t, "the deadline", func() bool { return statusOf(t, e, req.ID) == TimedOut })
	eventually(t, "the process to be gone", func() bool { return !alive(pid) })
}

func TestOutputStaysBoundedAndKeepsTheEnd(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	req := request(t, "i=0; while [ $i -lt 40000 ]; do echo line-$i-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx; i=$((i+1)); done", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the end", func() bool { return statusOf(t, e, req.ID) == Exited })
	info, err := e.Get(req.ID, TailMax)
	if err != nil || !info.Truncated || info.Size > OutputCap || !strings.HasSuffix(info.Tail, "line-39999-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n") {
		t.Fatalf("size %d truncated %v, err %v, tail ends %q", info.Size, info.Truncated, err, info.Tail[max(len(info.Tail)-60, 0):])
	}
	if fi, err := os.Stat(filepath.Join(e.cfg.Root, req.ID, outName)); err != nil || fi.Size() > OutputCap {
		t.Fatalf("the file is %v bytes, err %v", fi, err)
	}
}

func TestOnlyAFewJobsRunAtOnce(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	var started []string
	for range MaxRunning {
		req := request(t, "sleep 60", time.Hour)
		if _, err := e.Start(req); err != nil {
			t.Fatal(err)
		}
		started = append(started, req.ID)
	}
	if _, err := e.Start(request(t, "sleep 60", time.Hour)); !errors.Is(err, ErrLimit) {
		t.Fatalf("a fifth job: %v", err)
	}
	if _, err := e.Stop(started[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Start(request(t, "sleep 60", time.Hour)); err != nil {
		t.Fatalf("a job after one stopped: %v", err)
	}
	for _, id := range started[1:] {
		_, _ = e.Stop(id)
	}
}

func TestAKilledSupervisorLeavesALostJob(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	req := request(t, "sleep 60", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(e.cfg.Root, req.ID, stateName))
	if err != nil {
		t.Fatal(err)
	}
	state, err := readState(filepath.Join(e.cfg.Root, req.ID))
	if err != nil || len(raw) == 0 {
		t.Fatal(err)
	}
	if err := syscall.Kill(state.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a lost job", func() bool { return statusOf(t, e, req.ID) == Lost })
}

func TestTheComputerIsKeptAwakeOnlyWhileAJobRuns(t *testing.T) {
	var holds, releases atomic.Int32
	e := newEngine(t, t.TempDir(), func() func() {
		holds.Add(1)
		return func() { releases.Add(1) }
	})
	req := request(t, "sleep 60", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	if holds.Load() != 1 || releases.Load() != 0 {
		t.Fatalf("holds %d releases %d while running", holds.Load(), releases.Load())
	}
	if _, err := e.Stop(req.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the hold to be released", func() bool { return releases.Load() == 1 })
	if holds.Load() != 1 {
		t.Fatalf("holds %d", holds.Load())
	}
}

func TestTheHoldIsTakenAgainForAJobAFreshEngineFinds(t *testing.T) {
	root := t.TempDir()
	first := newEngine(t, root, nil)
	req := request(t, "sleep 60", time.Hour)
	if _, err := first.Start(req); err != nil {
		t.Fatal(err)
	}
	first.Close()
	var holds atomic.Int32
	second := newEngine(t, root, func() func() {
		holds.Add(1)
		return func() {}
	})
	if holds.Load() != 1 {
		t.Fatalf("the restarted engine holds %d times", holds.Load())
	}
	_, _ = second.Stop(req.ID)
}

func TestARepeatedStartIsTheSameJobAndAnotherCommandIsRefused(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	req := request(t, "sleep 60", time.Hour)
	first, err := e.Start(req)
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.Start(req)
	if err != nil || again.Started != first.Started {
		t.Fatalf("a repeated start: %+v, %v", again, err)
	}
	other := req
	other.Command = "echo another"
	if _, err := e.Start(other); !errors.Is(err, ErrExists) {
		t.Fatalf("another command under the same id: %v", err)
	}
	other = req
	other.User = 8
	if _, err := e.Start(other); !errors.Is(err, ErrExists) {
		t.Fatalf("another user under the same id: %v", err)
	}
	_, _ = e.Stop(req.ID)
}

func TestJobsAreListedForTheirOwnerOnly(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	req := request(t, "sleep 60", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	if mine, _ := e.List(7); len(mine) != 1 || mine[0].ID != req.ID {
		t.Fatalf("the owner's jobs: %+v", mine)
	}
	if theirs, _ := e.List(8); len(theirs) != 0 {
		t.Fatalf("another user's jobs: %+v", theirs)
	}
	if owner, err := e.Owner(req.ID); err != nil || owner != 7 {
		t.Fatalf("owner %d, %v", owner, err)
	}
	_, _ = e.Stop(req.ID)
}

func TestInvalidRequestsStartNothing(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	for name, mutate := range map[string]func(*Request){
		"no command":       func(r *Request) { r.Command = "" },
		"a long command":   func(r *Request) { r.Command = strings.Repeat("x", MaxCommand+1) },
		"a bad id":         func(r *Request) { r.ID = "../escape" },
		"a relative dir":   func(r *Request) { r.Dir = "work" },
		"a past deadline":  func(r *Request) { r.Deadline = time.Now().Add(-time.Minute).UnixMilli() },
		"over 72 hours":    func(r *Request) { r.Deadline = time.Now().Add((MaxHours + 2) * time.Hour).UnixMilli() },
		"no user":          func(r *Request) { r.User = 0 },
		"no conversation":  func(r *Request) { r.Conversation = 0 },
		"a NUL in command": func(r *Request) { r.Command = "echo \x00" },
	} {
		req := request(t, "echo ok", time.Hour)
		mutate(&req)
		if _, err := e.Start(req); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if entries, _ := os.ReadDir(e.cfg.Root); len(entries) != 0 {
		t.Fatalf("a refused request left %d entries", len(entries))
	}
}

func TestAnUnknownOrMalformedIDIsNotFound(t *testing.T) {
	e := newEngine(t, t.TempDir(), nil)
	for _, id := range []string{newID(), "../../etc", "", "j" + strings.Repeat("g", 32)} {
		if _, err := e.Get(id, 0); !errors.Is(err, ErrNotFound) {
			t.Errorf("get %q: %v", id, err)
		}
		if _, err := e.Stop(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("stop %q: %v", id, err)
		}
	}
}

func TestTheCommandRunsInItsDirectoryWithACleanEnvironment(t *testing.T) {
	t.Setenv("TASKTO_TEST_SECRET", "hunter2")
	e := newEngine(t, t.TempDir(), nil)
	req := request(t, "pwd; echo secret=${TASKTO_TEST_SECRET:-none}; echo job=$TASKTO_JOB", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the end", func() bool { return statusOf(t, e, req.ID) == Exited })
	info, _ := e.Get(req.ID, TailMax)
	want, _ := filepath.EvalSymlinks(req.Dir)
	got := strings.Split(info.Tail, "\n")
	if len(got) < 3 {
		t.Fatalf("tail %q", info.Tail)
	}
	if real, _ := filepath.EvalSymlinks(got[0]); real != want || got[1] != "secret=none" || got[2] != "job="+req.ID {
		t.Fatalf("tail %q", info.Tail)
	}
}

func TestOldEndedJobsArePruned(t *testing.T) {
	root := t.TempDir()
	e := newEngine(t, root, nil)
	req := request(t, "true", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the end", func() bool { return statusOf(t, e, req.ID) == Exited })
	e.Close()
	exe, _ := os.Executable()
	later, err := New(Config{Root: root, Exe: exe, Env: DefaultEnv(), Now: func() time.Time { return time.Now().Add(keepEnded + time.Hour) }})
	if err != nil {
		t.Fatal(err)
	}
	defer later.Close()
	if _, err := later.Get(req.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an old job: %v", err)
	}
}

func TestTheScopedLaunchIsUsedWhenItWorksAndSkippedWhenItDoesNot(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "scope.log")
	good := filepath.Join(dir, "good")
	bad := filepath.Join(dir, "bad")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(good, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable()
	for name, scope := range map[string]string{"good": good, "bad": bad} {
		e, err := New(Config{Root: t.TempDir(), Exe: exe, Env: DefaultEnv(), Scope: scope, Poll: 40 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		req := request(t, "echo via-"+name, time.Hour)
		if _, err := e.Start(req); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		eventually(t, "the end", func() bool { return statusOf(t, e, req.ID) == Exited })
		if info, _ := e.Get(req.ID, TailMax); info.Tail != "via-"+name+"\n" {
			t.Fatalf("%s: tail %q", name, info.Tail)
		}
		e.Close()
	}
	raw, _ := os.ReadFile(log)
	if !strings.Contains(string(raw), "--user --scope --quiet --collect --unit=taskto-job-j") || strings.Count(string(raw), "\n") != 1 {
		t.Fatalf("the scope's arguments: %q", raw)
	}
}

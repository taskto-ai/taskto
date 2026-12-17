//go:build unix

package nodejobs

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestAJobWhoseLeaderDiedButWhoseGroupSurvivesIsEndedWhenTheEngineLooksAgain(t *testing.T) {
	root := t.TempDir()
	e := newEngine(t, root)
	marker := filepath.Join(t.TempDir(), "pid")
	req := request(t, program(t, "sleeper", marker)+" & wait", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	pid := readPID(t, marker)
	state, err := readState(filepath.Join(root, req.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(state.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the supervisor to be gone", func() bool { return !lockHeld(filepath.Join(root, req.ID, lockName)) })
	if err := syscall.Kill(state.Group, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the leader to be gone", func() bool { return processStart(state.Group) == "" })
	if !alive(pid) {
		t.Fatal("the member of the group did not survive its leader")
	}
	eventually(t, "a lost job", func() bool { return statusOf(t, e, req.ID) == Lost })
	eventually(t, "the member to be gone", func() bool { return !alive(pid) })
}

func TestAGroupIsTheJobsOnlyWhileItsLeaderIsTheOneRecordedOrItHasMembersAndNoLeader(t *testing.T) {
	state := State{Group: 500, GroupStart: "started"}
	cases := map[string]struct {
		now  []entry
		want bool
	}{
		"the recorded leader":                     {[]entry{{pid: 500, pgid: 500, start: "started"}}, true},
		"a leader that is another process":        {[]entry{{pid: 500, pgid: 500, start: "later"}, {pid: 600, pgid: 500, start: "x"}}, false},
		"no leader and members of the group":      {[]entry{{pid: 600, pgid: 500, start: "x"}}, true},
		"no leader and only a zombie member":      {[]entry{{pid: 600, pgid: 500, zombie: true, start: "x"}}, false},
		"no leader and nobody in the group":       {[]entry{{pid: 600, pgid: 600, start: "x"}}, false},
		"a zombie leader with the recorded start": {[]entry{{pid: 500, pgid: 500, zombie: true, start: "started"}}, true},
	}
	for name, c := range cases {
		if got := ownsGroup(c.now, state); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestAJobThatNeedsAScopeIsRefusedWhenNoneCanBeMade(t *testing.T) {
	work := t.TempDir()
	proof := filepath.Join(work, "ran")
	exe, _ := os.Executable()
	for name, scope := range map[string]string{"no program": "", "a program that fails": "/usr/bin/false"} {
		e, err := New(Config{Root: t.TempDir(), Exe: exe, Env: DefaultEnv(), Scope: scope, NeedScope: true})
		if err != nil {
			t.Fatal(err)
		}
		req := request(t, "echo ran >> '"+proof+"'", time.Hour)
		if _, err := e.Start(req); !errors.Is(err, ErrNoScope) {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := e.Get(req.ID, 0); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: the refused job is %v", name, err)
		}
	}
	time.Sleep(300 * time.Millisecond)
	if lines(proof) != 0 {
		t.Fatal("the command ran without a scope")
	}
}

func TestASupervisorThatCannotTakeTheLockClaimsNothing(t *testing.T) {
	dir, _ := prepare(t, "true")
	release, err := holdLock(filepath.Join(dir, lockName))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if code := Supervise(dir, nil); code != exitNoLock {
		t.Fatalf("a supervisor without the lock exited with %d", code)
	}
	if claimed(dir) {
		t.Fatal("a supervisor that never held the lock claimed the job")
	}
}

func TestAnUnstartedJobWhoseLockIsHeldIsNeitherClaimedNorLost(t *testing.T) {
	root := t.TempDir()
	e := lateEngine(t, root)
	dir, spec := prepare(t, "true")
	moved := filepath.Join(root, spec.ID)
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	release, err := holdLock(filepath.Join(moved, lockName))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if got := statusOf(t, e, spec.ID); got != Running {
		t.Fatalf("a job whose supervisor is about to claim it is %q", got)
	}
	if claimed(moved) {
		t.Fatal("the engine claimed a job whose supervisor holds the lock")
	}
	if _, err := readState(moved); err == nil {
		t.Fatal("the engine wrote a state for it")
	}
}

func TestAJobThatEndedWhileTheEngineWasLookingIsNotMarkedLost(t *testing.T) {
	root := t.TempDir()
	e := newEngine(t, root)
	dir, spec := prepare(t, "true")
	moved := filepath.Join(root, spec.ID)
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := writeState(moved, State{Status: Running, PID: 1, Started: 1}); err != nil {
		t.Fatal(err)
	}
	zero := 0
	e.pause = func(name string) {
		if name == "settle" {
			if err := writeState(moved, State{Status: Exited, PID: 1, Started: 1, Ended: 2, Exit: &zero}); err != nil {
				t.Error(err)
			}
		}
	}
	if got := statusOf(t, e, spec.ID); got != Exited {
		t.Fatalf("a job that ended meanwhile is %q", got)
	}
}

func TestAnEndAnotherWroteFirstIsNeverOverwrittenByTheSupervisor(t *testing.T) {
	root := t.TempDir()
	e := newEngine(t, root)
	req := request(t, "sleep 30", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, req.ID)
	var state State
	eventually(t, "the command to be running", func() bool {
		var err error
		state, err = readState(dir)
		return err == nil && state.Group > 1
	})
	state.Status, state.Ended = Lost, 5
	if err := writeState(dir, state); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, stopName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the supervisor to be gone", func() bool { return !lockHeld(filepath.Join(dir, lockName)) })
	after, err := readState(dir)
	if err != nil || after.Status != Lost || after.Ended != 5 {
		t.Fatalf("the supervisor changed an end it did not write: %+v, %v", after, err)
	}
}

func TestWhatAMemberOfTheGroupStartedIsAlsoFound(t *testing.T) {
	now := []entry{
		{pid: 600, ppid: 1, pgid: 500, start: "a"},
		{pid: 700, ppid: 600, pgid: 700, start: "b"},
		{pid: 800, ppid: 1, pgid: 800, start: "c"},
	}
	got := collectTree(500, now, map[int]string{})
	found := map[int]bool{}
	for _, pid := range got {
		found[pid] = true
	}
	if !found[600] || !found[700] || found[800] {
		t.Fatalf("found %v", got)
	}
}

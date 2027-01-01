package nodejobs

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type limitedStart struct {
	engine *Engine
	req    Request
	proof  string
	goOn   string
	cmd    *exec.Cmd
	exited <-chan struct{}
}

func (s *limitedStart) release(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(s.goOn, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (s *limitedStart) ran() int {
	raw, err := os.ReadFile(s.proof)
	if err != nil {
		return 0
	}
	return strings.Count(string(raw), "ran")
}

func (s *limitedStart) over() bool {
	select {
	case <-s.exited:
		return true
	default:
		return false
	}
}

func (s *limitedStart) endsOnce(t *testing.T) {
	t.Helper()
	eventually(t, "the supervisor to end", s.over)
	info, err := s.engine.Get(s.req.ID, 0)
	if err != nil || info.Status != Exited || info.Exit == nil || *info.Exit != 0 || s.ran() != 1 {
		t.Fatalf("the job ended as %+v, %v, and the command ran %d times", info, err, s.ran())
	}
}

func newLimitedStart(t *testing.T) *limitedStart {
	t.Helper()
	work := t.TempDir()
	s := &limitedStart{proof: filepath.Join(work, "ran"), goOn: filepath.Join(work, "go")}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.req = request(t, `echo ran>>"`+s.proof+`"`, time.Hour)
	env := append(DefaultEnv(), "TASKTO_TEST_HOLD="+filepath.Join(work, "hold"), "TASKTO_TEST_HOLD_UNTIL="+s.goOn)
	s.engine, err = New(Config{Root: t.TempDir(), Exe: exe, Env: env, KeepAwake: true, StartWait: 50 * time.Millisecond, Launch: func(exe string, args, env []string) (*exec.Cmd, <-chan struct{}, error) {
		cmd, exited, err := launch(exe, args, env)
		if err != nil {
			return nil, nil, err
		}
		s.cmd, s.exited = cmd, exited
		t.Cleanup(func() { _ = cmd.Process.Kill(); <-exited })
		eventually(t, "the supervisor's claim", func() bool { return claimed(s.engine.dir(s.req.ID)) })
		return cmd, exited, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestASupervisorWhoseStateAppearsAtTheLimitIsLeftRunning(t *testing.T) {
	s := newLimitedStart(t)
	s.engine.pause = func(name string) {
		if name == "limit" {
			s.release(t)
			eventually(t, "the state", func() bool { _, err := readState(s.engine.dir(s.req.ID)); return err == nil })
		}
	}
	info, err := s.engine.Start(s.req)
	if err != nil || info.Status == Lost {
		t.Fatalf("the start answered %+v, %v", info, err)
	}
	s.endsOnce(t)
}

func TestASupervisorThatClaimedTheJobIsNeverKilledForBeingSlow(t *testing.T) {
	s := newLimitedStart(t)
	info, err := s.engine.Start(s.req)
	if err != nil || info.Status != Running {
		t.Fatalf("the start answered %+v, %v", info, err)
	}
	if _, err := readState(s.engine.dir(s.req.ID)); err == nil {
		t.Fatal("the supervisor was not held before its state")
	}
	s.release(t)
	s.endsOnce(t)
}

func TestASupervisorThatDiesAfterTheLimitWithoutAStateDidNotStart(t *testing.T) {
	s := newLimitedStart(t)
	s.engine.pause = func(name string) {
		if name == "limit" {
			s.engine.cfg.StartWait = time.Minute
			_ = s.cmd.Process.Kill()
		}
	}
	if _, err := s.engine.Start(s.req); !errors.Is(err, ErrStart) {
		t.Fatalf("the start answered %v", err)
	}
	if !s.over() || s.ran() != 0 {
		t.Fatalf("the supervisor is over: %v, and the command ran %d times", s.over(), s.ran())
	}
}

func TestALaunchGivenUpAtTheLimitRunsNothingAndCanBeStartedAgain(t *testing.T) {
	s := newLimitedStart(t)
	s.release(t)
	work := t.TempDir()
	started := s.engine.cfg.Launch
	s.engine.cfg.Launch = func(exe string, _, env []string) (*exec.Cmd, <-chan struct{}, error) {
		cmd, exited, err := launch(exe, []string{"sleeper", filepath.Join(work, "pid")}, env)
		if err != nil {
			return nil, nil, err
		}
		s.cmd, s.exited = cmd, exited
		t.Cleanup(func() { _ = cmd.Process.Kill(); <-exited })
		return cmd, exited, nil
	}
	late := -1
	s.engine.pause = func(name string) {
		if name == "giveup" {
			s.engine.cfg.StartWait = time.Minute
			late = Supervise(s.engine.dir(s.req.ID), nil)
		}
	}
	if _, err := s.engine.Start(s.req); !errors.Is(err, ErrStart) {
		t.Fatalf("the start answered %v", err)
	}
	if late != exitClaimed || !s.over() || s.ran() != 0 {
		t.Fatalf("a supervisor between the limit and the kill exited with %d, the launch is over: %v, the command ran %d times", late, s.over(), s.ran())
	}
	if s.cmd.ProcessState.Success() {
		t.Fatal("the launch was left to end by itself")
	}
	if _, err := s.engine.Get(s.req.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the job that did not start is %v", err)
	}
	s.engine.cfg.Launch = started
	if _, err := s.engine.Start(s.req); err != nil {
		t.Fatalf("the same job started again: %v", err)
	}
	s.endsOnce(t)
}

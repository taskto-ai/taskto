package wininstall

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"taskto.ai/taskto/internal/winsec"
)

func TestVersionsNeverDowngrade(t *testing.T) {
	for _, v := range []string{"v2.9.99", "v2.10.1", "v1.40.5", "unknown", "devel", "v2.10.2-beta", "v03.0.0", "3.0.0", "v2.10", "v2.10.2.1", "v20000000000000000000000.0.0"} {
		if checkVersion("v2.10.2", v) == nil {
			t.Fatal(v)
		}
	}
	for _, v := range []string{"v2.10.2", "v2.10.3", "v2.11.0", "v3.0.0"} {
		must(t, checkVersion("v2.10.2", v))
	}
	if checkVersion("unknown", "v3.0.0") == nil {
		t.Fatal("accepted unknown installed version")
	}
}

func programs(t *testing.T) (*winsec.Programs, string) {
	t.Helper()
	r, _ := fixture(t)
	must(t, r.policy.EnsureDir(r.dir))
	p, err := winsec.OpenPrograms(r.dir, r.policy.Owner)
	must(t, err)
	t.Cleanup(p.Close)
	must(t, p.Stage(live, strings.NewReader("before")))
	return p, r.dir
}

func contents(t *testing.T, p *winsec.Programs, name string) string {
	t.Helper()
	f, err := p.Open(name)
	must(t, err)
	defer f.Close()
	data, err := io.ReadAll(f)
	must(t, err)
	return string(data)
}

type serviceProbe struct {
	t     *testing.T
	p     *winsec.Programs
	calls []string
	fail  map[int]bool
}

func (s *serviceProbe) running(ctx context.Context, want bool) error {
	if _, ok := ctx.Deadline(); !ok {
		s.t.Fatal("unbounded service operation")
	}
	call := "stop"
	if want {
		call = "start"
	}
	s.calls = append(s.calls, call+" "+contents(s.t, s.p, live))
	if s.fail[len(s.calls)] {
		return ErrUpdate
	}
	return nil
}

func TestUpdateRollback(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fail  map[int]bool
		calls []string
		want  string
		err   error
	}{
		{"success", nil, []string{"stop before", "start after"}, "after", nil},
		{"stop failed", map[int]bool{1: true}, []string{"stop before", "start before"}, "before", ErrUpdate},
		{"start failed", map[int]bool{2: true}, []string{"stop before", "start after", "stop after", "start before"}, "before", ErrUpdate},
		{"restore failed", map[int]bool{2: true, 4: true}, []string{"stop before", "start after", "stop after", "start before"}, "before", ErrRestore},
		{"failed replacement still running", map[int]bool{2: true, 3: true}, []string{"stop before", "start after", "stop after"}, "after", ErrRestore},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := programs(t)
			srv := &serviceProbe{t: t, p: p, fail: tc.fail}
			err := promote(t.Context(), p, srv, "v1.0.0", "v1.1.0", strings.NewReader("after"))
			if !errors.Is(err, tc.err) || !slices.Equal(srv.calls, tc.calls) || contents(t, p, live) != tc.want {
				t.Fatal(err, srv.calls)
			}
			if tc.fail[3] && contents(t, p, backup) != "before" {
				t.Fatal("lost backup")
			}
			if f, err := p.Open(next); err == nil {
				_ = f.Close()
				t.Fatal("kept staging file")
			}
		})
	}
}

func TestBadStageNeverStopsService(t *testing.T) {
	p, dir := programs(t)
	probe := &serviceProbe{p: p, t: t}
	if err := promote(t.Context(), p, probe, "v3.0.0", "v1.0.0", strings.NewReader("after")); !errors.Is(err, ErrVersion) {
		t.Fatal(err)
	}
	if err := promote(t.Context(), p, probe, "v1.0.0", "v2.0.0", strings.NewReader("")); err == nil {
		t.Fatal("empty executable")
	}
	must(t, p.Stage(backup, strings.NewReader("older backup")))
	if err := promote(t.Context(), p, probe, "v1.0.0", "v2.0.0", strings.NewReader("after")); err == nil {
		t.Fatal("ignored previous backup")
	}
	if len(probe.calls) != 0 || contents(t, p, backup) != "older backup" || contents(t, p, live) != "before" {
		t.Fatal("modified service or previous files")
	}
	if err := p.Stage(`..\other.exe`, strings.NewReader("outside")); err == nil {
		t.Fatal("accepted foreign filename")
	}
	if err := os.Rename(dir, dir+".old"); err == nil {
		t.Fatal("unlocked parent")
	}
}

func TestHeldProgramRestartsOldCopy(t *testing.T) {
	p, _ := programs(t)
	f, err := p.Open(live)
	must(t, err)
	defer f.Close()
	probe := &serviceProbe{p: p, t: t}
	err = promote(t.Context(), p, probe, "v1.0.0", "v2.0.0", strings.NewReader("after"))
	if !errors.Is(err, ErrUpdate) || contents(t, p, live) != "before" || !slices.Equal(probe.calls, []string{"stop before", "start before"}) {
		t.Fatal(err, probe.calls)
	}
}

type serviceSequence struct {
	status        []svc.Status
	stops, starts int
}

func (s *serviceSequence) Query() (svc.Status, error) {
	v := s.status[0]
	if len(s.status) > 1 {
		s.status = s.status[1:]
	}
	return v, nil
}

func (s *serviceSequence) Start(...string) error {
	s.starts++
	return nil
}

func (s *serviceSequence) Control(cmd svc.Cmd) (svc.Status, error) {
	if cmd != svc.Stop {
		return svc.Status{}, ErrUpdate
	}
	s.stops++
	return svc.Status{State: svc.StopPending}, nil
}

func TestServiceTransitionRequiresProcessEvidence(t *testing.T) {
	running := svc.Status{State: svc.Running, ProcessId: windows.GetCurrentProcessId()}
	stopped := svc.Status{State: svc.Stopped}
	t.Run("stopped but still alive", func(t *testing.T) {
		h := &serviceSequence{status: []svc.Status{running, stopped}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := (service{h}).running(ctx, false); !errors.Is(err, context.DeadlineExceeded) || h.stops != 1 {
			t.Fatal(err, h.stops)
		}
	})
	t.Run("early crash", func(t *testing.T) {
		h := &serviceSequence{status: []svc.Status{stopped, running, stopped}}
		if err := switchService(t.Context(), service{h}, true); !errors.Is(err, ErrUpdate) || h.starts != 1 {
			t.Fatal(err, h.starts)
		}
	})
	t.Run("stable process", func(t *testing.T) {
		h := &serviceSequence{status: []svc.Status{stopped, running}}
		if err := switchService(t.Context(), service{h}, true); err != nil || h.starts != 1 {
			t.Fatal(err, h.starts)
		}
	})
}

func pidOf(t *testing.T, p *os.Process) uint32 {
	t.Helper()
	pid, err := strconv.ParseUint(strconv.Itoa(p.Pid), 10, 32)
	must(t, err)
	return uint32(pid)
}

func TestStopPendingProcessIsWaitedFor(t *testing.T) {
	pending := func(pid uint32) svc.Status { return svc.Status{State: svc.StopPending, ProcessId: pid} }
	stopped := svc.Status{State: svc.Stopped}
	t.Run("still alive", func(t *testing.T) {
		h := &serviceSequence{status: []svc.Status{pending(windows.GetCurrentProcessId()), stopped}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := (service{h}).running(ctx, false); !errors.Is(err, context.DeadlineExceeded) || h.stops != 0 {
			t.Fatal(err, h.stops)
		}
	})
	t.Run("exits later", func(t *testing.T) {
		child := exec.Command("cmd", "/c", "ping -n 3 127.0.0.1 >nul")
		must(t, child.Start())
		t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
		h := &serviceSequence{status: []svc.Status{pending(pidOf(t, child.Process)), stopped}}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		start := time.Now()
		must(t, (service{h}).running(ctx, false))
		if time.Since(start) < 500*time.Millisecond {
			t.Fatal("returned before the process exited")
		}
	})
	t.Run("already gone", func(t *testing.T) {
		child := exec.Command("cmd", "/c", "exit 0")
		must(t, child.Run())
		h := &serviceSequence{status: []svc.Status{pending(pidOf(t, child.Process)), stopped}}
		must(t, (service{h}).running(t.Context(), false))
	})
}

func TestUpdateRefusesAnUntrustedAncestorBeforeAnyChange(t *testing.T) {
	p, _ := programs(t)
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	must(t, err)
	var asked []string
	before := ownedAncestors
	ownedAncestors = func(start string, _ *windows.SID) error {
		asked = append(asked, start)
		return ErrConflict
	}
	t.Cleanup(func() { ownedAncestors = before })
	probe := &serviceProbe{p: p, t: t}
	err = updateSelf(t.Context(), p, probe, "v1.0.0", "v2.0.0", admin)
	exe, _ := os.Executable()
	if !errors.Is(err, ErrConflict) || !slices.Equal(asked, []string{filepath.Dir(exe)}) || len(probe.calls) != 0 || contents(t, p, live) != "before" {
		t.Fatal(err, asked, probe.calls)
	}
}

func TestAncestorWalkChecksEveryDirectoryUpToTheRoot(t *testing.T) {
	var seen []string
	must(t, walkAncestors(`C:\a\b\c`, func(dir string) error {
		seen = append(seen, dir)
		return nil
	}))
	if !slices.Equal(seen, []string{`C:\a\b\c`, `C:\a\b`, `C:\a`}) {
		t.Fatal(seen)
	}
	seen = nil
	err := walkAncestors(`C:\a\b\c`, func(dir string) error {
		seen = append(seen, dir)
		if dir == `C:\a\b` {
			return ErrConflict
		}
		return nil
	})
	if !errors.Is(err, ErrConflict) || !slices.Equal(seen, []string{`C:\a\b\c`, `C:\a\b`}) {
		t.Fatal(err, seen)
	}
}

func present(p *winsec.Programs, name string) bool {
	f, err := p.Open(name)
	if err == nil {
		_ = f.Close()
	}
	return err == nil
}

func TestInterruptedUpdateIsRecoveredAtEveryStep(t *testing.T) {
	for _, tc := range []struct {
		name             string
		live             string
		stagedNew, older string
		fail             map[int]bool
		calls            []string
		want             string
		err              error
		kept             []string
		retry            []string
		retried          string
	}{
		{name: "killed after staging the new copy", live: "before", stagedNew: "after", calls: []string{"start before"}, want: "before"},
		{name: "killed after staging both copies", live: "before", stagedNew: "after", older: "before", calls: []string{"start before"}, want: "before"},
		{name: "killed after the swap", live: "after", older: "before", calls: []string{"start after"}, want: "after"},
		{name: "killed after discarding the new copy", live: "before", older: "before", calls: []string{"start before"}, want: "before"},
		{name: "killed after the old copy went", live: "before", stagedNew: "after", calls: []string{"start before"}, want: "before"},
		{name: "the program does not start and nothing can be rolled back", live: "before", stagedNew: "after", fail: map[int]bool{1: true}, calls: []string{"start before"}, want: "before", err: ErrUpdate, kept: []string{next}, retry: []string{"start before"}, retried: "before"},
		{name: "the swapped program does not start", live: "after", older: "before", fail: map[int]bool{1: true}, calls: []string{"start after", "stop after", "start before"}, want: "before"},
		{name: "the restored program does not start", live: "after", older: "before", fail: map[int]bool{1: true, 3: true}, calls: []string{"start after", "stop after", "start before"}, want: "before", err: ErrRestore, kept: []string{backup}, retry: []string{"start before"}, retried: "before"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := programs(t)
			if tc.live != "before" {
				must(t, p.Stage(next, strings.NewReader(tc.live)))
				must(t, p.Activate(next))
			}
			if tc.stagedNew != "" {
				must(t, p.Stage(next, strings.NewReader(tc.stagedNew)))
			}
			if tc.older != "" {
				must(t, p.Stage(backup, strings.NewReader(tc.older)))
			}
			probe := &serviceProbe{t: t, p: p, fail: tc.fail}
			if err := recoverStaged(t.Context(), p, probe); !errors.Is(err, tc.err) || !slices.Equal(probe.calls, tc.calls) || contents(t, p, live) != tc.want {
				t.Fatal(err, probe.calls, contents(t, p, live))
			}
			for _, name := range tc.kept {
				if !present(p, name) {
					t.Fatal("lost the marker", name)
				}
			}
			if tc.err != nil {
				probe.calls = nil
				probe.fail = nil
				if tc.retried == "" {
					t.Fatal("no retry expected")
				}
				must(t, recoverStaged(t.Context(), p, probe))
				if !slices.Equal(probe.calls, tc.retry) {
					t.Fatal("retry", probe.calls)
				}
				if contents(t, p, live) != tc.retried {
					t.Fatal("converged on", contents(t, p, live))
				}
			}
			for _, name := range []string{next, backup} {
				if present(p, name) {
					t.Fatal("kept", name)
				}
			}
			probe.calls, probe.fail = nil, nil
			must(t, recoverStaged(t.Context(), p, probe))
			if len(probe.calls) != 0 {
				t.Fatal("recovery is not idempotent", probe.calls)
			}
			must(t, promote(t.Context(), p, probe, "v1.0.0", "v1.1.0", strings.NewReader("newer")))
			if contents(t, p, live) != "newer" {
				t.Fatal("an update after recovery did not install")
			}
		})
	}
}

func TestAnUpdateRecoversBeforeItRunsTheInstalledProgram(t *testing.T) {
	p, _ := programs(t)
	must(t, p.Stage(next, strings.NewReader("broken")))
	must(t, p.Activate(next))
	must(t, p.Stage(backup, strings.NewReader("before")))
	probe := &serviceProbe{t: t, p: p, fail: map[int]bool{1: true}}
	ran := false
	verify := func() (string, error) {
		if contents(t, p, live) == "broken" {
			ran = true
			return "", nil
		}
		return "v1.0.0", nil
	}
	installed, err := prepareUpdate(t.Context(), p, probe, verify, "v1.1.0")
	if err != nil || ran || installed != "v1.0.0" || contents(t, p, live) != "before" {
		t.Fatal(err, ran, installed, contents(t, p, live))
	}
}

func TestAnInstalledProgramThatCannotAnswerDoesNotBlockTheUpdate(t *testing.T) {
	p, _ := programs(t)
	probe := &serviceProbe{t: t, p: p}
	installed, err := prepareUpdate(t.Context(), p, probe, func() (string, error) { return "", nil }, "v1.1.0")
	if err != nil || installed != "v1.1.0" {
		t.Fatal(err, installed)
	}
	if _, err := prepareUpdate(t.Context(), p, probe, func() (string, error) { return "", nil }, "unknown"); !errors.Is(err, ErrVersion) {
		t.Fatal("accepted an unreadable replacement", err)
	}
	if _, err := prepareUpdate(t.Context(), p, probe, func() (string, error) { return "", ErrConflict }, "v1.1.0"); !errors.Is(err, ErrState) {
		t.Fatal("ignored a failed check", err)
	}
	if len(probe.calls) != 0 {
		t.Fatal("started or stopped a service with nothing to recover", probe.calls)
	}
}

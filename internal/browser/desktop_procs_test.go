//go:build unix

package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/cliowner"
)

type signalLog struct {
	mu        sync.Mutex
	sent      []string
	firstKill time.Time
}

func (l *signalLog) add(pgid int, sig signal) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sent = append(l.sent, fmt.Sprintf("%d:%d", pgid, sig))
	if sig == sigKill && l.firstKill.IsZero() {
		l.firstKill = time.Now()
	}
}

func (l *signalLog) terms() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, s := range l.sent {
		if strings.HasSuffix(s, fmt.Sprintf(":%d", sigTerm)) {
			n++
		}
	}
	return n
}

func (l *signalLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.sent)
}

func (l *signalLog) kills() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, s := range l.sent {
		if strings.HasSuffix(s, ":9") {
			n++
		}
	}
	return n
}

func recordSignals(t *testing.T) *signalLog {
	t.Helper()
	log := &signalLog{}
	old := sendSignal
	sendSignal = func(pgid int, sig signal) error {
		if sig != 0 {
			log.add(pgid, sig)
		}
		return old(pgid, sig)
	}
	t.Cleanup(func() { sendSignal = old })
	return log
}

func setSeam[T any](t *testing.T, target *T, value T) {
	t.Helper()
	old := *target
	*target = value
	t.Cleanup(func() { *target = old })
}

func procHost(t *testing.T) (*DesktopHost, *Manager) {
	t.Helper()
	h, m := desktopFixture(t)
	h.Grace = 300 * time.Millisecond
	return h, m
}

func pidAlive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func waitDead(t *testing.T, pid int) bool {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for pidAlive(pid) {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
	return true
}

type earlierRun struct {
	leader int
	helper int
}

func spawnEarlierRun(t *testing.T, resistant bool) earlierRun {
	t.Helper()
	script := "sleep 300 & echo $!; wait"
	if resistant {
		script = `trap "" TERM; sleep 300 & echo $!; wait`
	}
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	helper, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	run := earlierRun{leader: cmd.Process.Pid, helper: helper}
	t.Cleanup(func() { _ = syscall.Kill(-run.leader, syscall.SIGKILL) })
	return run
}

func putRecord(t *testing.T, h *DesktopHost, kind Kind, rec procRecord) {
	t.Helper()
	root, err := h.openBase()
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := atomicWrite(root, recordName(kind), b); err != nil {
		t.Fatal(err)
	}
}

func putRaw(t *testing.T, h *DesktopHost, kind Kind, raw []byte) {
	t.Helper()
	root, err := h.openBase()
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile(recordName(kind), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func recordOf(t *testing.T, h *DesktopHost, kind Kind, pgid int) procRecord {
	t.Helper()
	start, err := processStart(pgid)
	if err != nil {
		t.Fatal(err)
	}
	boot, err := bootID()
	if err != nil {
		t.Fatal(err)
	}
	return procRecord{PGID: pgid, Start: start, Boot: boot, Profile: h.profileOf(kind), Lock: lockIDOf(t, h, kind)}
}

func lockIDOf(t *testing.T, h *DesktopHost, kind Kind) string {
	t.Helper()
	root, err := h.openBase()
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, err := root.OpenFile(string(kind)+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	return fileID(fi)
}

func recordPath(h *DesktopHost, kind Kind) string {
	return filepath.Join(DesktopPaths(h.State).Root, recordName(kind))
}

func hasRecord(h *DesktopHost, kind Kind) bool {
	_, err := os.Lstat(recordPath(h, kind))
	return err == nil
}

func readStoredRecord(t *testing.T, h *DesktopHost, kind Kind) procRecord {
	t.Helper()
	b, err := os.ReadFile(recordPath(h, kind))
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := decodeRecord(b)
	if !ok {
		t.Fatalf("record %s", b)
	}
	return rec
}

func TestStartWritesTheProcessRecord(t *testing.T) {
	h, m := procHost(t)
	for _, kind := range []Kind{Personal, Testing} {
		if err := m.Start(context.Background(), acct(1), kind); err != nil {
			t.Fatal(err)
		}
		pid := readLaunch(t, h, kind).Pid
		rec := readStoredRecord(t, h, kind)
		want := recordOf(t, h, kind, pid)
		if rec != want {
			t.Errorf("%s record %+v, want %+v", kind, rec, want)
		}
	}
}

func TestChromeRunsInItsOwnSession(t *testing.T) {
	h, m := procHost(t)
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	pid := readLaunch(t, h, Personal).Pid
	sid, err := unix.Getsid(pid)
	if err != nil || sid != pid {
		t.Fatalf("session %d, %v: want its own (%d)", sid, err, pid)
	}
	if pg, err := unix.Getpgid(pid); err != nil || pg != pid {
		t.Fatalf("group %d, %v", pg, err)
	}
}

func TestChromeDoesNotRunBeforeTheRecordIsDurable(t *testing.T) {
	h, m := procHost(t)
	checked := false
	setSeam(t, &beforeRelease, func() {
		time.Sleep(300 * time.Millisecond)
		if _, err := os.Stat(filepath.Join(DesktopPaths(h.State).Root, "launch-profile.json")); err == nil {
			t.Error("Chrome ran before it was released")
		}
		if !hasRecord(h, Personal) {
			t.Error("Chrome is released before its record is on disk")
		}
		checked = true
	})
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	if !checked {
		t.Fatal("the release was never reached")
	}
	readLaunch(t, h, Personal)
}

func TestAFailedRecordWriteMeansChromeNeverRan(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func(name string) bool
	}{
		{"the temporary file", func(n string) bool { return strings.HasSuffix(n, ".pid.tmp") }},
		{"the folder after the rename", func(n string) bool { return strings.HasSuffix(n, "/browser/.") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, m := procHost(t)
			setSeam(t, &syncFile, func(f *os.File) error {
				if tc.fail(f.Name()) {
					return errors.New("disk failure")
				}
				return f.Sync()
			})
			if err := m.Start(context.Background(), acct(1), Personal); err == nil {
				t.Fatal("a start whose record could not be written succeeded")
			}
			time.Sleep(300 * time.Millisecond)
			if _, err := os.Stat(filepath.Join(DesktopPaths(h.State).Root, "launch-profile.json")); err == nil {
				t.Fatal("Chrome ran without a record")
			}
			if rec, found, err := readRecord(mustBase(t, h), Personal); found && err == nil && groupStateOf(rec.PGID) != groupGone {
				t.Fatalf("the launch %d was left running", rec.PGID)
			}
		})
	}
}

func mustBase(t *testing.T, h *DesktopHost) *os.Root {
	t.Helper()
	root, err := h.openBase()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func TestAStoppedBrowserLeavesNoRecordAndFreesTheLock(t *testing.T) {
	h, m := procHost(t)
	for _, kind := range []Kind{Personal, Testing} {
		if err := m.Start(context.Background(), acct(1), kind); err != nil {
			t.Fatal(err)
		}
		if !hasRecord(h, kind) {
			t.Fatalf("%s: no record while it runs", kind)
		}
		if err := m.Stop(context.Background(), acct(1), kind); err != nil {
			t.Fatal(err)
		}
		if hasRecord(h, kind) {
			t.Errorf("%s: the record outlived the browser", kind)
		}
		other := &DesktopHost{State: h.State, Chrome: h.Chrome, Display: fakeDisplay}
		if _, err := other.acquire(kind); err != nil {
			t.Fatalf("%s: the lock was not released: %v", kind, err)
		}
		other.release(kind)
	}
	if _, err := os.Stat(DesktopPaths(h.State).Testing()); err == nil {
		t.Error("the testing profile outlived its browser")
	}
}

func TestASecondHostNeverSweepsALiveBrowser(t *testing.T) {
	h, m := procHost(t)
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	pid := readLaunch(t, h, Personal).Pid
	signals := recordSignals(t)
	other := &DesktopHost{State: h.State, Chrome: h.Chrome, Display: fakeDisplay, Grace: 300 * time.Millisecond}
	if err := other.StopLeftovers(); !errors.Is(err, ErrBrowserInUse) {
		t.Fatalf("a second host: %v", err)
	}
	m2 := NewManager(Config{Host: other, Tick: time.Hour})
	if err := m2.Start(context.Background(), acct(1), Personal); !errors.Is(err, ErrBrowserInUse) {
		t.Fatalf("a second manager: %v", err)
	}
	m2.Close()
	if err := h.StopLeftovers(); !errors.Is(err, ErrBrowserInUse) {
		t.Fatalf("the same host while it runs: %v", err)
	}
	if signals.count() != 0 || !pidAlive(pid) || !hasRecord(h, Personal) {
		t.Fatalf("a live browser was touched: %d signals, alive %v, record %v", signals.count(), pidAlive(pid), hasRecord(h, Personal))
	}
}

func TestALosingHostLeavesTheTestingProfileAlone(t *testing.T) {
	h, m := procHost(t)
	if err := m.Start(context.Background(), acct(1), Testing); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(DesktopPaths(h.State).Testing(), "marker")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	other := &DesktopHost{State: h.State, Chrome: h.Chrome, Display: fakeDisplay}
	m2 := NewManager(Config{Host: other, Tick: time.Hour})
	if err := m2.Start(context.Background(), acct(1), Testing); err == nil {
		t.Fatal("a second start succeeded")
	}
	m2.Close()
	if err := other.Clean(acct(1)); !errors.Is(err, ErrBrowserInUse) {
		t.Fatalf("Clean while another host runs: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the running host's profile was removed: %v", err)
	}
}

func TestTheLockIsFreeWhenItsOwnerDies(t *testing.T) {
	h, _ := procHost(t)
	root, err := h.openBase()
	if err != nil {
		t.Fatal(err)
	}
	root.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Env = []string{"TASKTO_FAKE_HOLD=" + filepath.Join(DesktopPaths(h.State).Root, "personal.lock")}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	descendant, _ := strconv.Atoi(strings.TrimSpace(line))
	t.Cleanup(func() { _ = syscall.Kill(descendant, syscall.SIGKILL) })
	if _, err := h.acquire(Personal); !errors.Is(err, ErrBrowserInUse) {
		t.Fatalf("a held lock: %v", err)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if !pidAlive(descendant) {
		t.Fatal("the owner's descendant is gone: the test proves nothing")
	}
	if _, err := h.acquire(Personal); err != nil {
		t.Fatalf("a dead owner's lock (a descendant lives on): %v", err)
	}
	h.release(Personal)
}

func TestAReplacedLockFileRefusesTheStart(t *testing.T) {
	h, _ := procHost(t)
	setSeam(t, &afterLock, func(root *os.Root, name string) {
		if err := root.Remove(name); err != nil {
			t.Error(err)
		}
		f, err := root.Create(name)
		if err != nil {
			t.Error(err)
			return
		}
		f.Close()
	})
	if _, err := h.acquire(Personal); err == nil {
		h.release(Personal)
		t.Fatal("a lock on a replaced file was accepted")
	}
}

func TestSweepStopsTheRecordedGroupAndItsHelpers(t *testing.T) {
	h, m := procHost(t)
	bystander := spawnEarlierRun(t, false)
	runs := map[Kind]earlierRun{}
	for _, kind := range []Kind{Personal, Testing} {
		runs[kind] = spawnEarlierRun(t, kind == Testing)
		putRecord(t, h, kind, recordOf(t, h, kind, runs[kind].leader))
	}
	if err := h.StopLeftovers(); err != nil {
		t.Fatal(err)
	}
	for kind, run := range runs {
		if !waitDead(t, run.leader) || !waitDead(t, run.helper) {
			t.Errorf("%s: the earlier run's leader or helper still runs", kind)
		}
		if hasRecord(h, kind) {
			t.Errorf("%s: record kept", kind)
		}
	}
	if !pidAlive(bystander.leader) || !pidAlive(bystander.helper) {
		t.Fatal("a process outside the records was stopped")
	}
	again := spawnEarlierRun(t, false)
	putRecord(t, h, Personal, recordOf(t, h, Personal, again.leader))
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	if !waitDead(t, again.leader) || !waitDead(t, again.helper) {
		t.Fatal("a start left the earlier run alive")
	}
}

func TestAGroupThatSurvivesKillKeepsItsRecordAndRefusesTheStart(t *testing.T) {
	h, m := procHost(t)
	run := spawnEarlierRun(t, true)
	putRecord(t, h, Personal, recordOf(t, h, Personal, run.leader))
	old := sendSignal
	setSeam(t, &sendSignal, func(pgid int, sig signal) error {
		if sig == syscall.SIGKILL {
			return nil
		}
		return old(pgid, sig)
	})
	if err := m.Start(context.Background(), acct(1), Personal); !errors.Is(err, ErrLeftoverUnverified) {
		t.Fatalf("a survivor: %v", err)
	}
	if !hasRecord(h, Personal) {
		t.Fatal("the record of a surviving group was removed")
	}
	if !pidAlive(run.leader) {
		t.Fatal("the test's survivor died")
	}
}

func TestTermComesBeforeKillAndTheProfileIsUntouchedBetween(t *testing.T) {
	h, m := procHost(t)
	signals := recordSignals(t)
	run := spawnEarlierRun(t, true)
	putRecord(t, h, Personal, recordOf(t, h, Personal, run.leader))
	profile := DesktopPaths(h.State).Profile()
	if err := os.MkdirAll(filepath.Join(profile, "Default"), 0o700); err != nil {
		t.Fatal(err)
	}
	host, _ := os.Hostname()
	lock := filepath.Join(profile, "SingletonLock")
	if err := os.Symlink(fmt.Sprintf("%s-%d", host, run.leader), lock); err != nil {
		t.Fatal(err)
	}
	var termAt time.Time
	setSeam(t, &afterTerm, func() {
		termAt = time.Now()
		if signals.terms() != 1 {
			t.Errorf("TERM was not the first signal: %d sent", signals.terms())
		}
		if signals.kills() != 0 {
			t.Error("KILL came before the grace")
		}
	})
	old := sendSignal
	setSeam(t, &sendSignal, func(pgid int, sig signal) error {
		if sig == sigKill {
			if _, err := os.Lstat(lock); err != nil {
				t.Errorf("the profile's lock was removed before KILL: %v", err)
			}
		}
		return old(pgid, sig)
	})
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	if signals.kills() == 0 {
		t.Fatal("a process that ignores TERM was never killed")
	}
	if waited := signals.firstKill.Sub(termAt); waited < h.Grace*9/10 {
		t.Fatalf("KILL came %v after TERM, inside the %v grace", waited, h.Grace)
	}
	if _, err := os.Lstat(lock); err == nil {
		t.Fatal("the lock of the swept browser was not removed")
	}
}

func TestSweepSkipsAProcessWithAnotherStartTime(t *testing.T) {
	h, _ := procHost(t)
	signals := recordSignals(t)
	run := spawnEarlierRun(t, false)
	rec := recordOf(t, h, Personal, run.leader)
	rec.Start += "x"
	putRecord(t, h, Personal, rec)
	if err := h.StopLeftovers(); err != nil {
		t.Fatal(err)
	}
	if signals.count() != 0 || !pidAlive(run.leader) || !pidAlive(run.helper) {
		t.Fatalf("a process with another start time was signalled: %d", signals.count())
	}
	if hasRecord(h, Personal) {
		t.Fatal("the stale record was kept")
	}
}

func TestSweepDropsARecordFromAnotherBoot(t *testing.T) {
	h, _ := procHost(t)
	signals := recordSignals(t)
	run := spawnEarlierRun(t, false)
	rec := recordOf(t, h, Personal, run.leader)
	rec.Boot = "another-boot"
	putRecord(t, h, Personal, rec)
	if err := h.StopLeftovers(); err != nil {
		t.Fatal(err)
	}
	if signals.count() != 0 || !pidAlive(run.leader) || hasRecord(h, Personal) {
		t.Fatalf("a record of another boot: %d signals, record %v", signals.count(), hasRecord(h, Personal))
	}
}

func TestSweepDropsARecordOfAGoneGroup(t *testing.T) {
	h, _ := procHost(t)
	signals := recordSignals(t)
	run := spawnEarlierRun(t, false)
	rec := recordOf(t, h, Personal, run.leader)
	_ = syscall.Kill(-run.leader, syscall.SIGKILL)
	if !waitDead(t, run.leader) || !waitDead(t, run.helper) {
		t.Fatal("the group did not die")
	}
	signals.mu.Lock()
	signals.sent = nil
	signals.mu.Unlock()
	putRecord(t, h, Personal, rec)
	if err := h.StopLeftovers(); err != nil {
		t.Fatalf("a record of a gone group: %v", err)
	}
	if signals.count() != 0 || hasRecord(h, Personal) {
		t.Fatalf("a gone group: %d signals, record %v", signals.count(), hasRecord(h, Personal))
	}
}

func TestSweepNeverSignalsALeaderlessGroup(t *testing.T) {
	h, m := procHost(t)
	signals := recordSignals(t)
	run := spawnEarlierRun(t, false)
	putRecord(t, h, Personal, recordOf(t, h, Personal, run.leader))
	_ = syscall.Kill(run.leader, syscall.SIGKILL)
	if !waitDead(t, run.leader) {
		t.Fatal("the leader did not die")
	}
	if err := h.StopLeftovers(); !errors.Is(err, ErrLeftoverUnverified) {
		t.Fatalf("a leaderless group: %v", err)
	}
	if err := m.Start(context.Background(), acct(1), Personal); !errors.Is(err, ErrLeftoverUnverified) {
		t.Fatalf("a start over a leaderless group: %v", err)
	}
	if signals.count() != 0 || !pidAlive(run.helper) || !hasRecord(h, Personal) {
		t.Fatalf("a leaderless group: %d signals, helper alive %v, record %v", signals.count(), pidAlive(run.helper), hasRecord(h, Personal))
	}
}

func TestSweepWaitsForAGroupThatLostItsLeaderAndIsEnding(t *testing.T) {
	h, m := procHost(t)
	signals := recordSignals(t)
	run := spawnEarlierRun(t, false)
	putRecord(t, h, Personal, recordOf(t, h, Personal, run.leader))
	_ = syscall.Kill(run.leader, syscall.SIGKILL)
	if !waitDead(t, run.leader) {
		t.Fatal("the leader did not die")
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = syscall.Kill(run.helper, syscall.SIGKILL)
	}()
	if err := h.StopLeftovers(); err != nil {
		t.Fatalf("a group whose last member was ending: %v", err)
	}
	if signals.count() != 0 || hasRecord(h, Personal) {
		t.Fatalf("a leaderless group that ended: %d signals, record %v", signals.count(), hasRecord(h, Personal))
	}
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatalf("a start after the group ended: %v", err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background(), acct(1), Personal) })
}

func TestAnUnknownGroupStateKeepsTheRecord(t *testing.T) {
	h, _ := procHost(t)
	run := spawnEarlierRun(t, false)
	putRecord(t, h, Personal, recordOf(t, h, Personal, run.leader))
	signals := &signalLog{}
	setSeam(t, &sendSignal, func(pgid int, sig signal) error {
		if sig != 0 {
			signals.add(pgid, sig)
		}
		return syscall.EPERM
	})
	if err := h.StopLeftovers(); !errors.Is(err, ErrLeftoverUnverified) {
		t.Fatalf("an unreadable group: %v", err)
	}
	if signals.count() != 0 {
		t.Fatalf("a group in an unknown state was signalled: %d", signals.count())
	}
	if !hasRecord(h, Personal) {
		t.Fatal("the record of an unknown group was removed")
	}
}

func TestARecordOfAnotherProfileIsRefused(t *testing.T) {
	h, _ := procHost(t)
	signals := recordSignals(t)
	run := spawnEarlierRun(t, false)
	rec := recordOf(t, h, Personal, run.leader)
	rec.Profile = filepath.Join(filepath.Dir(rec.Profile), "someone-elses", "profile")
	putRecord(t, h, Personal, rec)
	if err := h.StopLeftovers(); !errors.Is(err, ErrRecordDamaged) {
		t.Fatalf("a copied record: %v", err)
	}
	if signals.count() != 0 || !pidAlive(run.leader) || !hasRecord(h, Personal) {
		t.Fatal("a copied record stopped a process")
	}
}

func TestDamagedRecordRefusesTheStart(t *testing.T) {
	h, m := procHost(t)
	signals := recordSignals(t)
	run := spawnEarlierRun(t, false)
	good := recordOf(t, h, Personal, run.leader)
	with := func(edit func(*procRecord)) []byte {
		rec := good
		edit(&rec)
		b, _ := json.Marshal(rec)
		return b
	}
	valid := with(func(*procRecord) {})
	for name, raw := range map[string][]byte{
		"empty":         {},
		"truncated":     valid[:len(valid)/2],
		"trailing data": append(append([]byte(nil), valid...), []byte(" {}")...),
		"padded":        append(append([]byte(nil), valid...), []byte(strings.Repeat(" ", maxRecord))...),
		"group one":     with(func(r *procRecord) { r.PGID = 1 }),
		"group zero":    with(func(r *procRecord) { r.PGID = 0 }),
		"group too big": with(func(r *procRecord) { r.PGID = maxPID + 1 }),
		"no start":      with(func(r *procRecord) { r.Start = "" }),
		"no boot":       with(func(r *procRecord) { r.Boot = "" }),
		"no profile":    with(func(r *procRecord) { r.Profile = "" }),
		"unknown field": append(append([]byte(nil), valid[:len(valid)-1]...), []byte(`,"extra":1}`)...),
	} {
		t.Run(name, func(t *testing.T) {
			putRaw(t, h, Personal, raw)
			if err := h.StopLeftovers(); !errors.Is(err, ErrRecordDamaged) {
				t.Fatalf("StopLeftovers: %v", err)
			}
			if err := m.Start(context.Background(), acct(1), Personal); !errors.Is(err, ErrRecordDamaged) {
				t.Fatalf("Start: %v", err)
			}
			if !hasRecord(h, Personal) || signals.count() != 0 || !pidAlive(run.leader) {
				t.Fatalf("a damaged record: kept %v, %d signals", hasRecord(h, Personal), signals.count())
			}
		})
	}
	t.Run("a link", func(t *testing.T) {
		root := DesktopPaths(h.State).Root
		_ = os.Remove(recordPath(h, Personal))
		putRaw(t, h, Personal, valid)
		real := filepath.Join(root, "real.pid")
		if err := os.Rename(recordPath(h, Personal), real); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("real.pid", recordPath(h, Personal)); err != nil {
			t.Fatal(err)
		}
		if err := h.StopLeftovers(); !errors.Is(err, ErrRecordDamaged) {
			t.Fatalf("a linked record: %v", err)
		}
		if signals.count() != 0 || !pidAlive(run.leader) {
			t.Fatal("a linked record stopped a process")
		}
	})
	t.Run("a folder", func(t *testing.T) {
		_ = os.Remove(recordPath(h, Personal))
		if err := os.Mkdir(recordPath(h, Personal), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := h.StopLeftovers(); !errors.Is(err, ErrRecordDamaged) {
			t.Fatalf("a folder: %v", err)
		}
	})
}

func TestStopLeftoversDoesTheOtherKindWhenOneFails(t *testing.T) {
	h, _ := procHost(t)
	putRaw(t, h, Personal, []byte("{"))
	run := spawnEarlierRun(t, false)
	putRecord(t, h, Testing, recordOf(t, h, Testing, run.leader))
	if err := h.StopLeftovers(); !errors.Is(err, ErrRecordDamaged) {
		t.Fatalf("a damaged kind: %v", err)
	}
	if !waitDead(t, run.leader) || !waitDead(t, run.helper) {
		t.Fatal("the other kind's leftover was not stopped")
	}
}

func TestStopLeftoversRefusesRoot(t *testing.T) {
	h, m := procHost(t)
	run := spawnEarlierRun(t, false)
	putRecord(t, h, Personal, recordOf(t, h, Personal, run.leader))
	asUser(t, m, 0)
	if err := h.StopLeftovers(); !errors.Is(err, ErrRoot) {
		t.Fatalf("as root: %v", err)
	}
	if !pidAlive(run.leader) {
		t.Fatal("root swept")
	}
}

func TestKillIsNotSentWhenTheGroupChangedDuringTheGrace(t *testing.T) {
	h, _ := procHost(t)
	signals := recordSignals(t)
	run := spawnEarlierRun(t, true)
	putRecord(t, h, Personal, recordOf(t, h, Personal, run.leader))
	setSeam(t, &afterTerm, func() {
		processStartOf = func(int) (string, error) { return "someone-else", nil }
	})
	t.Cleanup(func() { processStartOf = processStart })
	if err := h.StopLeftovers(); err != nil {
		t.Fatal(err)
	}
	if signals.kills() != 0 || !pidAlive(run.leader) {
		t.Fatalf("KILL went to a group that changed: %d", signals.kills())
	}
}

func TestStopKillsHelpersAfterTheLeaderExits(t *testing.T) {
	h, m := procHost(t)
	root := DesktopPaths(h.State).Root
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "helper"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	helper := helperPid(t, h)
	t.Cleanup(func() { _ = syscall.Kill(helper, syscall.SIGKILL) })
	if err := m.Stop(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	if !waitDead(t, helper) {
		t.Fatal("a helper outlived its browser")
	}
	if hasRecord(h, Personal) {
		t.Fatal("record kept after the group was gone")
	}
}

func helperPid(t *testing.T, h *DesktopHost) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, err := os.ReadFile(filepath.Join(DesktopPaths(h.State).Root, "helper.pid"))
		if pid, perr := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && perr == nil {
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatal("the fake browser started no helper")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTheRecordOfASurvivingGroupIsKept(t *testing.T) {
	h, m := procHost(t)
	root := DesktopPaths(h.State).Root
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "helper"), []byte("trap"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := sendSignal
	setSeam(t, &sendSignal, func(pgid int, sig signal) error {
		if sig == syscall.SIGKILL {
			return nil
		}
		return old(pgid, sig)
	})
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	helper := helperPid(t, h)
	t.Cleanup(func() { _ = syscall.Kill(helper, syscall.SIGKILL) })
	h.mu.Lock()
	fd, err := syscall.Dup(int(h.held[Personal].life.Fd()))
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	keep := os.NewFile(uintptr(fd), "lifetime pipe held open")
	t.Cleanup(func() { keep.Close() })
	if err := m.Stop(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	if !pidAlive(helper) {
		t.Fatal("the helper did not survive: the test proves nothing")
	}
	if !hasRecord(h, Personal) {
		t.Fatal("the record of a group that still runs was removed")
	}
	other := &DesktopHost{State: h.State, Chrome: h.Chrome, Display: fakeDisplay}
	if _, err := other.acquire(Personal); err != nil {
		t.Fatalf("the lock was kept: %v", err)
	}
	other.release(Personal)
}

func TestTheExitWatcherEndsASessionWhoseLeaderExited(t *testing.T) {
	h, m := procHost(t)
	root := DesktopPaths(h.State).Root
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "helper"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	helper := helperPid(t, h)
	t.Cleanup(func() { _ = syscall.Kill(helper, syscall.SIGKILL) })
	if err := syscall.Kill(readLaunch(t, h, Personal).Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, _ := m.Status(context.Background(), acct(1))
		if !st[Personal].Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a session whose leader exited kept running")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !waitDead(t, helper) {
		t.Fatal("the helper of the ended session still runs")
	}
}

func TestOtherHostsStopOnlyTheLeader(t *testing.T) {
	for _, whole := range []bool{false, true} {
		cmd := exec.Command("/bin/sh", "-c", "sleep 300 & echo $!")
		NewGroup(cmd)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		line, _ := bufio.NewReader(out).ReadString('\n')
		helper, _ := strconv.Atoi(strings.TrimSpace(line))
		pgid := cmd.Process.Pid
		t.Cleanup(func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
		exited := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(exited)
		}()
		<-exited
		stopGroup(cmd, exited, 0, 300*time.Millisecond, whole, nil)
		if whole && !waitDead(t, helper) {
			t.Error("the whole group was not stopped")
		}
		if !whole && !pidAlive(helper) {
			t.Error("a host that doesn't ask for it had its helper stopped")
		}
	}
}

func lockTarget(t *testing.T, h *DesktopHost, kind Kind, target string) string {
	t.Helper()
	dir := h.profileOf(kind)
	if err := os.MkdirAll(filepath.Join(dir, "Default"), 0o700); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, "SingletonLock")
	_ = os.Remove(lock)
	if err := os.Symlink(target, lock); err != nil {
		t.Fatal(err)
	}
	return lock
}

func TestProfileLocks(t *testing.T) {
	host, _ := os.Hostname()
	live := spawnEarlierRun(t, false)
	dead := spawnEarlierRun(t, false)
	_ = syscall.Kill(-dead.leader, syscall.SIGKILL)
	if !waitDead(t, dead.leader) {
		t.Fatal("no dead process")
	}
	for _, kind := range []Kind{Personal, Testing} {
		for _, tc := range []struct {
			name   string
			host   string
			target string
			kept   bool
		}{
			{"a live process of this computer", host, fmt.Sprintf("%s-%d", host, live.leader), true},
			{"a dead process of this computer", host, fmt.Sprintf("%s-%d", host, dead.leader), false},
			{"another computer's name", host, fmt.Sprintf("%s-elsewhere-%d", host, dead.leader), true},
			{"no process number", host, host, true},
			{"a malformed number", host, host + "-abc", true},
			{"a hyphenated name, live", "my-host-name", fmt.Sprintf("my-host-name-%d", live.leader), true},
			{"a hyphenated name, dead", "my-host-name", fmt.Sprintf("my-host-name-%d", dead.leader), false},
		} {
			t.Run(string(kind)+" "+tc.name, func(t *testing.T) {
				h, m := procHost(t)
				setSeam(t, &hostName, func() (string, error) { return tc.host, nil })
				lock := lockTarget(t, h, kind, tc.target)
				marker := filepath.Join(h.profileOf(kind), "marker")
				if err := os.WriteFile(marker, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				sidecars := []string{filepath.Join(h.profileOf(kind), "SingletonSocket"), filepath.Join(h.profileOf(kind), "SingletonCookie")}
				for _, sidecar := range sidecars {
					if err := os.Symlink("/nowhere", sidecar); err != nil {
						t.Fatal(err)
					}
				}
				err := m.Start(context.Background(), acct(1), kind)
				_, lerr := os.Lstat(lock)
				_, merr := os.Stat(marker)
				for _, sidecar := range sidecars {
					_, serr := os.Lstat(sidecar)
					if kept := serr == nil; kept != tc.kept {
						t.Errorf("%s: kept %v, want %v", filepath.Base(sidecar), kept, tc.kept)
					}
				}
				if tc.kept {
					if !errors.Is(err, ErrProfileInUse) {
						t.Fatalf("start: %v", err)
					}
					if lerr != nil || merr != nil {
						t.Fatalf("a profile in use was changed: lock %v, marker %v", lerr, merr)
					}
					if _, err := os.Stat(filepath.Join(h.profileOf(kind), "Default", "Preferences")); err == nil {
						t.Fatal("the preferences of a profile in use were written")
					}
					return
				}
				if err != nil {
					t.Fatalf("a stale lock stopped the start: %v", err)
				}
				if lerr == nil {
					t.Fatal("a stale lock was kept")
				}
			})
		}
	}
	t.Run("a file in place of the link", func(t *testing.T) {
		h, m := procHost(t)
		lock := lockTarget(t, h, Personal, "x")
		_ = os.Remove(lock)
		if err := os.WriteFile(lock, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := m.Start(context.Background(), acct(1), Personal); !errors.Is(err, ErrProfileInUse) {
			t.Fatalf("start: %v", err)
		}
	})
}

func TestTheSweepRunsBeforeUnrelatedDirectories(t *testing.T) {
	h, m := procHost(t)
	run := spawnEarlierRun(t, false)
	putRecord(t, h, Personal, recordOf(t, h, Personal, run.leader))
	if err := os.WriteFile(DesktopPaths(h.State).Short, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), acct(1), Personal); err == nil {
		t.Fatal("a start with a broken run directory succeeded")
	}
	if !waitDead(t, run.leader) || !waitDead(t, run.helper) {
		t.Fatal("the leftover waited for unrelated directories")
	}
}

func TestRecordAndLockUseTheCheckedDirectory(t *testing.T) {
	h, m := procHost(t)
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	root := DesktopPaths(h.State).Root
	moved := root + ".moved"
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	decoy := filepath.Join(root, recordName(Personal))
	if err := os.WriteFile(decoy, []byte("decoy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(decoy); err != nil {
		t.Fatalf("the record was removed through the path, not the checked directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(moved, recordName(Personal))); err == nil {
		t.Fatal("the real record was left behind")
	}
}

func TestAStopWaitsOutAGroupThatAnswersNotPermittedWhileItEnds(t *testing.T) {
	h, m := procHost(t)
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	old := sendSignal
	var probes atomic.Int32
	setSeam(t, &sendSignal, func(pgid int, sig signal) error {
		if sig == 0 && probes.Add(1) <= 3 {
			return syscall.EPERM
		}
		return old(pgid, sig)
	})
	if err := m.Stop(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	if hasRecord(h, Personal) {
		t.Fatal("the record was left behind because the ending group answered not permitted")
	}
	if got := probes.Load(); got < 4 {
		t.Fatalf("the group was probed %d times, so the stop never waited for it", got)
	}
}

func TestChromePathWithAnEqualsSignIsRefused(t *testing.T) {
	h, m := procHost(t)
	dir := resolved(t, t.TempDir())
	chrome := filepath.Join(dir, "a=b", "chrome")
	writeProgram(t, chrome, "#!/bin/sh\nexit 0\n", 0o755)
	h.Chrome = chrome
	if err := m.Start(context.Background(), acct(1), Testing); err == nil || !strings.Contains(err.Error(), "equals sign") {
		t.Fatalf("a path env would read as a variable: %v", err)
	}
}

func TestAStaleStoppedCallbackChangesNothing(t *testing.T) {
	h, m := procHost(t)
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	pid := readLaunch(t, h, Personal).Pid
	h.Stopped(Personal, pid+1)
	if !hasRecord(h, Personal) || !pidAlive(pid) {
		t.Fatal("a callback for another launch removed the record")
	}
	if _, err := h.acquire(Personal); !errors.Is(err, ErrBrowserInUse) {
		t.Fatalf("a callback for another launch released the lock: %v", err)
	}
}

func TestTheGateDoesNotReleaseWhenItsWriterIsLost(t *testing.T) {
	dir := resolved(t, t.TempDir())
	ran := filepath.Join(dir, "ran")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", gateScript(3, 4), "sh", "/usr/bin/touch", ran)
	cmd.ExtraFiles = []*os.File{r, r}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r.Close()
	w.Close()
	if err := cmd.Wait(); err == nil {
		t.Fatal("a gate whose writer closed without releasing it let the program run")
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("the program ran")
	}
}

func TestKillIsNotSentWhenTheGroupLosesItsIdentityDuringTheGrace(t *testing.T) {
	for name, lookup := range map[string]func(int) (string, error){
		"the leader is gone":        func(int) (string, error) { return "", errNoProcess },
		"the leader can't be read":  func(int) (string, error) { return "", syscall.EPERM },
		"the leader has another id": func(int) (string, error) { return "someone-else", nil },
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := procHost(t)
			signals := recordSignals(t)
			run := spawnEarlierRun(t, true)
			putRecord(t, h, Personal, recordOf(t, h, Personal, run.leader))
			setSeam(t, &afterTerm, func() { processStartOf = lookup })
			t.Cleanup(func() { processStartOf = processStart })
			err := h.StopLeftovers()
			if signals.kills() != 0 || !pidAlive(run.leader) {
				t.Fatalf("KILL went to a group that could not be shown again: %d", signals.kills())
			}
			if name == "the leader has another id" {
				if err != nil || hasRecord(h, Personal) {
					t.Fatalf("a replaced group: %v, record kept %v", err, hasRecord(h, Personal))
				}
				return
			}
			if !errors.Is(err, ErrLeftoverUnverified) || !hasRecord(h, Personal) {
				t.Fatalf("an unverified group: %v, record kept %v", err, hasRecord(h, Personal))
			}
		})
	}
}

func TestReplacingAHeldLockFileDoesNotLetASecondHostSweep(t *testing.T) {
	for _, copied := range []bool{false, true} {
		name := "an empty file"
		if copied {
			name = "a copy of the held file's bytes"
		}
		t.Run(name, func(t *testing.T) {
			h, m := procHost(t)
			base, err := h.openBase()
			if err != nil {
				t.Fatal(err)
			}
			if err := base.WriteFile("personal.lock", []byte("contents of the lock file"), 0o600); err != nil {
				t.Fatal(err)
			}
			base.Close()
			if err := m.Start(context.Background(), acct(1), Personal); err != nil {
				t.Fatal(err)
			}
			pid := readLaunch(t, h, Personal).Pid
			lock := filepath.Join(DesktopPaths(h.State).Root, "personal.lock")
			var content []byte
			if copied {
				var err error
				if content, err = os.ReadFile(lock); err != nil || len(content) == 0 {
					t.Fatalf("the held lock file's bytes: %q, %v", content, err)
				}
			}
			if err := os.Remove(lock); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(lock, content, 0o600); err != nil {
				t.Fatal(err)
			}
			signals := recordSignals(t)
			other := &DesktopHost{State: h.State, Chrome: h.Chrome, Display: fakeDisplay, Grace: 300 * time.Millisecond}
			if err := other.StopLeftovers(); !errors.Is(err, ErrLockReplaced) {
				t.Fatalf("a second host after the lock file was replaced: %v", err)
			}
			m2 := NewManager(Config{Host: other, Tick: time.Hour})
			defer m2.Close()
			if err := m2.Start(context.Background(), acct(1), Personal); !errors.Is(err, ErrLockReplaced) {
				t.Fatalf("a second manager: %v", err)
			}
			if signals.count() != 0 || !pidAlive(pid) || !hasRecord(h, Personal) {
				t.Fatalf("a live browser was touched: %d signals, alive %v, record %v", signals.count(), pidAlive(pid), hasRecord(h, Personal))
			}
		})
	}
}

func TestTheRecordNamesTheLockFileItWasPublishedUnder(t *testing.T) {
	h, m := procHost(t)
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(DesktopPaths(h.State).Root, "personal.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if got := readStoredRecord(t, h, Personal).Lock; got == "" || got != fileID(fi) {
		t.Fatalf("the record names the lock file %q, which is %q", got, fileID(fi))
	}
}

func TestARefusedCleanOnTheSameHostKeepsTheLaunch(t *testing.T) {
	h, m := procHost(t)
	if err := m.Start(context.Background(), acct(1), Testing); err != nil {
		t.Fatal(err)
	}
	root := DesktopPaths(h.State).Root
	lock := filepath.Join(root, "testing.lock")
	if err := os.Rename(lock, lock+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.Clean(acct(1)); !errors.Is(err, ErrBrowserInUse) {
		t.Fatalf("Clean while this host runs the browser: %v", err)
	}
	if err := m.Stop(context.Background(), acct(1), Testing); err != nil {
		t.Fatal(err)
	}
	if hasRecord(h, Testing) {
		t.Fatal("the stopped browser's record was left behind")
	}
	if _, err := os.Stat(DesktopPaths(h.State).Testing()); err == nil {
		t.Fatal("the stopped browser's testing profile was left behind")
	}
	h.mu.Lock()
	held := len(h.held)
	h.mu.Unlock()
	if held != 0 {
		t.Fatalf("%d launches are still held", held)
	}
}

func TestCleanRefusesRoot(t *testing.T) {
	h, m := procHost(t)
	signals := recordSignals(t)
	run := spawnEarlierRun(t, false)
	putRecord(t, h, Testing, recordOf(t, h, Testing, run.leader))
	asUser(t, m, 0)
	if err := h.Clean(acct(1)); !errors.Is(err, ErrRoot) {
		t.Fatalf("Clean as root: %v", err)
	}
	if signals.count() != 0 || !pidAlive(run.leader) {
		t.Fatal("Clean as root swept")
	}
}

func TestElevatedCredentialsAreRefused(t *testing.T) {
	for _, tc := range []struct {
		uid, euid int
		elevated  bool
	}{
		{1000, 1000, false},
		{0, 0, true},
		{1000, 0, true},
		{0, 1000, true},
		{1000, 1001, true},
	} {
		if got := elevatedCredentials(tc.uid, tc.euid); got != tc.elevated {
			t.Errorf("uid %d, euid %d: %v", tc.uid, tc.euid, got)
		}
	}
}

func TestARecordWithTheSameFieldTwiceRefusesTheStart(t *testing.T) {
	h, _ := procHost(t)
	run := spawnEarlierRun(t, false)
	signals := recordSignals(t)
	valid, err := json.Marshal(recordOf(t, h, Personal, run.leader))
	if err != nil {
		t.Fatal(err)
	}
	for name, field := range map[string]string{
		"an upper case spelling": fmt.Sprintf(`"PGID":%d`, run.helper),
		"a mixed case spelling":  `"Boot":"x"`,
		"pgid":                   fmt.Sprintf(`"pgid":%d`, run.helper),
		"start":                  `"start":"x"`,
		"boot":                   `"boot":"x"`,
		"profile":                `"profile":"x"`,
		"lock":                   `"lock":"x"`,
	} {
		t.Run(name, func(t *testing.T) {
			putRaw(t, h, Personal, append(append([]byte(nil), valid[:len(valid)-1]...), []byte(","+field+"}")...))
			if err := h.StopLeftovers(); !errors.Is(err, ErrRecordDamaged) {
				t.Fatalf("a repeated %s: %v", name, err)
			}
			if signals.count() != 0 || !pidAlive(run.leader) || !hasRecord(h, Personal) {
				t.Fatal("an ambiguous record was acted on")
			}
		})
	}
}

func TestARecordWithoutAValidLockIdentityRefusesTheStart(t *testing.T) {
	h, _ := procHost(t)
	run := spawnEarlierRun(t, false)
	signals := recordSignals(t)
	for name, id := range map[string]string{"none": "", "no inode": "1", "not a number": "x:1", "an inode that is not a number": "1:x", "three parts": "1:2:3", "a negative inode": "1:-2"} {
		t.Run(name, func(t *testing.T) {
			rec := recordOf(t, h, Personal, run.leader)
			rec.Lock = id
			putRecord(t, h, Personal, rec)
			if err := h.StopLeftovers(); !errors.Is(err, ErrRecordDamaged) {
				t.Fatalf("a record with the lock %q: %v", id, err)
			}
			if signals.count() != 0 || !pidAlive(run.leader) {
				t.Fatal("a damaged record stopped a process")
			}
		})
	}
}

func TestAFifoInPlaceOfTheRecordRefusesTheStart(t *testing.T) {
	h, _ := procHost(t)
	root, err := h.openBase()
	if err != nil {
		t.Fatal(err)
	}
	root.Close()
	if err := syscall.Mkfifo(recordPath(h, Personal), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if f, err := os.OpenFile(recordPath(h, Personal), os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			f.Close()
		}
	})
	done := make(chan error, 1)
	go func() { done <- h.StopLeftovers() }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrRecordDamaged) {
			t.Fatalf("a pipe in place of the record: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reading a pipe in place of the record blocks")
	}
}

func TestProfileLockBoundaries(t *testing.T) {
	setSeam(t, &processGone, func(int) bool { return true })
	for name, tc := range map[string]struct {
		host   string
		target string
	}{
		"no separator before the number": {"", "-12345"},
		"a number of one":                {"box", "box-1"},
		"a number of zero":               {"box", "box-0"},
		"a number too large":             {"box", fmt.Sprintf("box-%d", maxPID+1)},
		"another computer":               {"box", "elsewhere-12345"},
		"not a number":                   {"box", "box-abc"},
		"a host name that can't be read": {"", "box-12345"},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := procHost(t)
			setSeam(t, &hostName, func() (string, error) {
				if name == "a host name that can't be read" {
					return "", errors.New("no name")
				}
				return tc.host, nil
			})
			lock := lockTarget(t, h, Personal, tc.target)
			root, err := h.openBase()
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			rel, err := filepath.Rel(DesktopPaths(h.State).Root, h.profileOf(Personal))
			if err != nil {
				t.Fatal(err)
			}
			if err := clearProfileLocks(root, rel); !errors.Is(err, ErrProfileInUse) {
				t.Fatalf("clearProfileLocks: %v", err)
			}
			if _, err := os.Lstat(lock); err != nil {
				t.Fatalf("the lock was removed: %v", err)
			}
		})
	}
	t.Run("a number in range of this computer", func(t *testing.T) {
		h, _ := procHost(t)
		setSeam(t, &hostName, func() (string, error) { return "box", nil })
		lock := lockTarget(t, h, Personal, "box-12345")
		root, err := h.openBase()
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		rel, _ := filepath.Rel(DesktopPaths(h.State).Root, h.profileOf(Personal))
		if err := clearProfileLocks(root, rel); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(lock); err == nil {
			t.Fatal("a stale lock was kept")
		}
	})
}

type countingCleaner struct {
	*DesktopHost
	cleans atomic.Int32
}

func (c *countingCleaner) Clean(a cliowner.Account) error {
	c.cleans.Add(1)
	return c.DesktopHost.Clean(a)
}

func TestAFailedStartDoesNotCleanTheTestingProfile(t *testing.T) {
	h, _ := procHost(t)
	h.Chrome = filepath.Join(h.State, "a=b")
	host := &countingCleaner{DesktopHost: h}
	m := NewManager(Config{Host: host, Tick: time.Hour, StopGrace: time.Second})
	if err := m.Start(context.Background(), acct(1), Testing); err == nil {
		t.Fatal("a start with an unusable Chrome succeeded")
	}
	m.Close()
	if n := host.cleans.Load(); n != 0 {
		t.Fatalf("a start that failed cleaned the testing profile %d times", n)
	}
}

func TestTheLaunchedBrowserHoldsNoDescriptorOfTheLock(t *testing.T) {
	h, m := procHost(t)
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(DesktopPaths(h.State).Root, "personal.lock"))
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	lock := fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	report := readLaunch(t, h, Personal)
	if len(report.Files) == 0 {
		t.Fatal("the fake browser reported no descriptors")
	}
	if slices.Contains(report.Files, lock) {
		t.Fatalf("the launched browser inherited the lock: %v", report.Files)
	}
}

func TestElevatedCredentialsRefuseEveryEntryPoint(t *testing.T) {
	configured := runningAsRoot
	h, _ := procHost(t)
	setSeam(t, &runningAsRoot, configured)
	run := spawnEarlierRun(t, false)
	signals := recordSignals(t)
	putRecord(t, h, Testing, recordOf(t, h, Testing, run.leader))
	setSeam(t, &credentialIDs, func() (int, int) { return 1000, 0 })
	if _, err := h.Start(acct(1), ProcSpec{Program: Chromium, Kind: Testing}, nil); !errors.Is(err, ErrRoot) {
		t.Errorf("Start with an effective root: %v", err)
	}
	if err := h.StopLeftovers(); !errors.Is(err, ErrRoot) {
		t.Errorf("StopLeftovers with an effective root: %v", err)
	}
	if err := h.Clean(acct(1)); !errors.Is(err, ErrRoot) {
		t.Errorf("Clean with an effective root: %v", err)
	}
	if signals.count() != 0 || !pidAlive(run.leader) {
		t.Fatal("a sweep ran with elevated credentials")
	}
	setSeam(t, &credentialIDs, func() (int, int) { return 1000, 1001 })
	if err := h.StopLeftovers(); !errors.Is(err, ErrRoot) {
		t.Errorf("StopLeftovers with two different ids: %v", err)
	}
	setSeam(t, &credentialIDs, func() (int, int) { return 1000, 1000 })
	if err := h.StopLeftovers(); errors.Is(err, ErrRoot) {
		t.Errorf("StopLeftovers with matching ids: %v", err)
	}
}

func TestARecordTooLargeToBeReadBackIsNeverPublished(t *testing.T) {
	h, _ := procHost(t)
	root, err := h.openBase()
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h.State = "/" + strings.Repeat("a", maxRecord)
	gateR, gateW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer gateR.Close()
	defer gateW.Close()
	if err := h.publish(&launch{root: root}, Personal, os.Getpid(), gateW); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("an oversized record: %v", err)
	}
	if _, err := root.Lstat(recordName(Personal)); err == nil {
		t.Fatal("a record that can't be read back was written")
	}
	_ = gateW.Close()
	if n, _ := gateR.Read(make([]byte, 1)); n != 0 {
		t.Fatal("the gate was released for a record that can't be read back")
	}
}

func TestATestingLinkToThePersonalProfileDoesNotRemoveItsFiles(t *testing.T) {
	h, m := procHost(t)
	root, err := h.openBase()
	if err != nil {
		t.Fatal(err)
	}
	root.Close()
	base := DesktopPaths(h.State).Root
	profile := h.profileOf(Personal)
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	cookie := filepath.Join(profile, "SingletonCookie")
	if err := os.Symlink("/nowhere", cookie); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(profile), filepath.Join(base, "testing")); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background(), acct(1), Testing); err == nil {
		t.Fatal("a testing profile that is a link was accepted")
	}
	if _, err := os.Lstat(cookie); err != nil {
		t.Fatalf("a file of the personal profile was removed: %v", err)
	}
}

func TestCleanDoesNotNeedTheDownloadFolders(t *testing.T) {
	h, m := desktopFixture(t)
	_ = m
	root := DesktopPaths(h.State).Root
	if err := os.MkdirAll(filepath.Join(root, "testing", "Default"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "testing", "Default", "Cookies"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/", filepath.Join(root, "downloads")); err != nil {
		t.Fatal(err)
	}
	if err := h.Clean(acct(1)); err != nil {
		t.Fatalf("Clean: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "testing")); err == nil {
		t.Error("the testing profile was kept")
	}
}

func TestABrowserIsLiveOnlyWhileItsRecordedProcessRuns(t *testing.T) {
	h, _ := procHost(t)
	want := func(what string, kinds ...Kind) {
		t.Helper()
		if live, err := Live(h.State); err != nil || !slices.Equal(live, kinds) {
			t.Fatalf("%s: %v %v", what, live, err)
		}
	}
	want("nothing ran")
	run := spawnEarlierRun(t, false)
	putRecord(t, h, Testing, recordOf(t, h, Testing, run.leader))
	want("one runs", Testing)
	if err := syscall.Kill(-run.leader, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if !waitDead(t, run.leader) || !waitDead(t, run.helper) {
		t.Fatal("the browser stayed")
	}
	want("it ended")
}

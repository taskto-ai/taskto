//go:build unix

package cliworker_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func inConversation(s cliworker.NodeTurnSpec, n int64) cliworker.NodeTurnSpec {
	s.Conversation = n
	return s
}

func callPID(t *testing.T, d cliworker.Dirs, cli cliworker.CLI) int {
	t.Helper()
	var pid int
	eventually(t, "the CLI to record its start", func() bool {
		calls := clitest.Calls(t, d.Config(cli))
		if len(calls) == 0 {
			return false
		}
		pid = calls[0].PID
		return true
	})
	return pid
}

func recordsOf(t *testing.T, h *nodeHarness) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(h.w.StateDirForTest(), "*.pid"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestNodeTurnEndsAtItsDeadlineAndLeavesNoProcess(t *testing.T) {
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	s := nspec("late", 1, cliworker.Claude, "x")
	s.TTLMillis = 700
	began := time.Now()
	turn := h.start(t, s)
	done := last(waitDone(t, turn, 20*time.Second))
	if took := time.Since(began); done.Status != cliworker.StatusFailed || !strings.Contains(done.Text, "ran longer than 700ms") || took < 600*time.Millisecond || took > 8*time.Second {
		t.Fatalf("done = %+v after %v", done, took)
	}
	pid := callPID(t, d, cliworker.Claude)
	eventually(t, "the CLI's process to be gone", func() bool { return !alive(pid) })
	eventually(t, "the record to be removed", func() bool { return len(recordsOf(t, h)) == 0 })
}

func TestNodeTurnQueuedPastItsDeadlineNeverLaunches(t *testing.T) {
	h := newNode(t, nil)
	claude := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	codex := h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	for i := int64(1); i <= 3; i++ {
		h.start(t, inConversation(nspec(strings.Repeat("r", int(i)), 1, cliworker.Claude, "x"), i))
	}
	eventually(t, "the three turns to be running", func() bool { return len(clitest.Calls(t, claude.Config(cliworker.Claude))) == 3 })
	s := inConversation(nspec("queued", 1, cliworker.Codex, "x"), 4)
	s.TTLMillis = 600
	began := time.Now()
	done := last(waitDone(t, h.start(t, s), 20*time.Second))
	if done.Status != cliworker.StatusFailed || !strings.Contains(done.Text, "before it started") || time.Since(began) > 8*time.Second {
		t.Fatalf("done = %+v after %v", done, time.Since(began))
	}
	if calls := clitest.Calls(t, codex.Config(cliworker.Codex)); len(calls) != 0 {
		t.Fatalf("a turn past its deadline launched the CLI: %+v", calls)
	}
}

func TestNodeAttachNeverMovesTheDeadline(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	s := nspec("fixed", 1, cliworker.Claude, "x")
	s.TTLMillis = 900
	turn := h.start(t, s)
	again := s
	again.TTLMillis = 3_600_000
	if attached, err := h.w.StartNode(again); err != nil || !attached {
		t.Fatalf("attach = %v, %v", attached, err)
	}
	began := time.Now()
	done := last(waitDone(t, turn, 20*time.Second))
	if done.Status != cliworker.StatusFailed || time.Since(began) > 6*time.Second {
		t.Fatalf("done = %+v after %v", done, time.Since(began))
	}
}

func TestNodeRefusesATimeThatHasPassed(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	arrived := time.Now()
	s := nspec("old", 1, cliworker.Claude, "x")
	s.TTLMillis = 1
	time.Sleep(20 * time.Millisecond)
	if _, err := h.w.StartNodeAtForTest(context.Background(), arrived, s); err == nil {
		t.Fatal("a turn whose time had passed before admission was admitted")
	}
	if turns, _ := h.w.NodeTurnList(nacct(1)); len(turns) != 0 {
		t.Fatalf("it started: %v", turns)
	}
}

func TestNodeStopCauseIsNotOverwrittenByASuccessWrittenWhileStopping(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000, SucceedOnTerm: true})
	s := nspec("graceful", 1, cliworker.Claude, "x")
	s.TTLMillis = 600
	done := last(waitDone(t, h.start(t, s), 20*time.Second))
	if done.Status != cliworker.StatusFailed {
		t.Fatalf("a CLI that printed a result while it was stopped by the deadline ended %+v", done)
	}
	h2 := newNode(t, nil)
	d2 := h2.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000, SucceedOnTerm: true})
	turn := h2.start(t, nspec("stopped", 1, cliworker.Claude, "x"))
	callPID(t, d2, cliworker.Claude)
	if over, err := h2.w.StopNode(nacct(1), "stopped"); err != nil || !over {
		t.Fatalf("stop = %v, %v", over, err)
	}
	if done := last(waitDone(t, turn, 20*time.Second)); done.Status != cliworker.StatusStopped {
		t.Fatalf("a stopped turn ended %+v", done)
	}
}

func TestNodeAConversationHasOneOpenTurn(t *testing.T) {
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000, Background: true})
	first := h.start(t, nspec("first", 1, cliworker.Claude, "x"))
	callPID(t, d, cliworker.Claude)
	second := nspec("second", 1, cliworker.Claude, "x")
	if _, err := h.w.StartNode(second); !errors.Is(err, cliworker.ErrTurnClash) {
		t.Fatalf("a second turn in the conversation: %v", err)
	}
	if calls := clitest.Calls(t, d.Config(cliworker.Claude)); len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	if attached, err := h.w.StartNode(nspec("first", 1, cliworker.Claude, "x")); err != nil || !attached {
		t.Fatalf("attach = %v, %v", attached, err)
	}
	if _, err := h.w.StartNode(inConversation(nspec("elsewhere", 1, cliworker.Claude, "x"), 9)); err != nil {
		t.Fatalf("another conversation: %v", err)
	}
	if over, err := h.w.StopNode(nacct(1), "first"); err != nil || !over {
		t.Fatalf("stop = %v, %v", over, err)
	}
	waitDone(t, first, 20*time.Second)
	eventually(t, "the conversation to be free again", func() bool {
		_, err := h.w.StartNode(second)
		return err == nil
	})
}

func TestNodeTwoTurnsRacingForOneConversationStartOneProcess(t *testing.T) {
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, id := range []string{"a1", "b1"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = h.w.StartNode(nspec(id, 1, cliworker.Claude, "x"))
		}()
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("errors = %v", errs)
	}
	callPID(t, d, cliworker.Claude)
	time.Sleep(300 * time.Millisecond)
	if calls := clitest.Calls(t, d.Config(cliworker.Claude)); len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
}

func TestNodeConversationStaysReservedUntilTheGroupIsGone(t *testing.T) {
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000, Background: true, SucceedOnTerm: true})
	h.start(t, nspec("holder", 1, cliworker.Claude, "x"))
	callPID(t, d, cliworker.Claude)
	var background int
	eventually(t, "the background process to be recorded", func() bool {
		b, err := os.ReadFile(filepath.Join(d.Config(cliworker.Claude), "background.pid"))
		if err != nil {
			return false
		}
		n, err := strconv.Atoi(string(b))
		background = n
		return err == nil && n > 1
	})
	release := make(chan struct{})
	restore := h.w.SetGroupExistsForTest(func(int) bool {
		select {
		case <-release:
			return false
		default:
			return true
		}
	})
	defer restore()
	go func() { _, _ = h.w.StopNode(nacct(1), "holder") }()
	time.Sleep(400 * time.Millisecond)
	if len(recordsOf(t, h)) != 1 {
		t.Fatal("the record of a group that is not confirmed gone was removed")
	}
	if _, err := h.w.StartNode(nspec("next", 1, cliworker.Claude, "x")); !errors.Is(err, cliworker.ErrTurnClash) {
		t.Fatalf("a turn started while the first one's group was not confirmed gone: %v", err)
	}
	close(release)
	eventually(t, "the conversation to be free after cleanup", func() bool {
		_, err := h.w.StartNode(nspec("next", 1, cliworker.Claude, "x"))
		return err == nil
	})
	eventually(t, "the background process to be gone", func() bool { return !alive(background) })
}

func TestNodeRecordIsPublishedBeforeTheCLIRunsAndRemovedAfter(t *testing.T) {
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	clitest.WriteScenario(t, d.Config(cliworker.Claude), clitest.Scenario{SleepMS: 60_000, RecordsDir: h.w.StateDirForTest()})
	turn := h.start(t, nspec("rec", 1, cliworker.Claude, "x"))
	pid := callPID(t, d, cliworker.Claude)
	seen := clitest.Calls(t, d.Config(cliworker.Claude))[0].Records
	if len(seen) != 1 {
		t.Fatalf("the CLI's first step saw records %q", seen)
	}
	fields := strings.Fields(seen[0])
	if len(fields) < 4 || fields[2] != strconv.Itoa(pid) || !strings.HasPrefix(fields[0], "turn-rec-") {
		t.Fatalf("record %q for pid %d", seen[0], pid)
	}
	records := recordsOf(t, h)
	if len(records) != 1 {
		t.Fatalf("records = %v", records)
	}
	if info, _ := os.Stat(records[0]); info.Mode().Perm() != 0o600 {
		t.Errorf("record mode %v", info.Mode())
	}
	if _, err := h.w.StopNode(nacct(1), "rec"); err != nil {
		t.Fatal(err)
	}
	waitDone(t, turn, 20*time.Second)
	eventually(t, "the record to be removed", func() bool { return len(recordsOf(t, h)) == 0 })
}

func TestNodeRecordThatCannotBePublishedMeansNoCLIAndNoPath(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a root process ignores folder modes")
	}
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	state := h.w.StateDirForTest()
	if err := os.Chmod(state, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(state, 0o700) }()
	done := last(waitDone(t, h.start(t, nspec("norec", 1, cliworker.Claude, "x")), 20*time.Second))
	if done.Status != cliworker.StatusFailed || strings.Contains(done.Text, state) || strings.Contains(done.Text, h.state) {
		t.Fatalf("done = %+v", done)
	}
	if calls := clitest.Calls(t, d.Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("the CLI ran without a record: %+v", calls)
	}
}

func TestNodeEachLaunchHasItsOwnRecordName(t *testing.T) {
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	clitest.WriteScenario(t, d.Config(cliworker.Claude), clitest.Scenario{RecordsDir: h.w.StateDirForTest()})
	s := nspec("same", 1, cliworker.Claude, "x")
	s.Resume, s.FallbackSession = true, "00000000-0000-4000-8000-0000000000ff"
	if done := last(waitDone(t, h.start(t, s), 30*time.Second)); done.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", done)
	}
	calls := clitest.Calls(t, d.Config(cliworker.Claude))
	if len(calls) != 2 || len(calls[0].Records) != 1 || len(calls[1].Records) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	if first, second := strings.Fields(calls[0].Records[0])[0], strings.Fields(calls[1].Records[0])[0]; first == second {
		t.Fatalf("two launches of one turn were recorded under %q", first)
	}
}

type fakeTunnel struct {
	mu         sync.Mutex
	up         bool
	seq        uint64
	changed    chan struct{}
	stopped    chan struct{}
	grants     chan struct{}
	afterState func()
}

func newFakeTunnel(up bool) *fakeTunnel {
	return &fakeTunnel{up: up, seq: 1, changed: make(chan struct{}), stopped: make(chan struct{}), grants: make(chan struct{}, 1)}
}

func (f *fakeTunnel) Stopped() <-chan struct{} { return f.stopped }

func (f *fakeTunnel) NoGrant() <-chan struct{} { return f.grants }

func (f *fakeTunnel) stop() { close(f.stopped) }

func (f *fakeTunnel) State() (bool, uint64) {
	f.mu.Lock()
	up, seq, hook := f.up, f.seq, f.afterState
	f.afterState = nil
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return up, seq
}

func (f *fakeTunnel) Changed() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.changed
}

func (f *fakeTunnel) set(up bool, tell bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.up, f.seq = up, f.seq+1
	if tell {
		close(f.changed)
		f.changed = make(chan struct{})
	}
}

func (f *fakeTunnel) announce() {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.changed)
	f.changed = make(chan struct{})
}

type manualTimers struct {
	mu      sync.Mutex
	armed   []chan time.Time
	stopped int
}

func (m *manualTimers) timer(time.Duration) (<-chan time.Time, func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := make(chan time.Time, 1)
	m.armed = append(m.armed, c)
	return c, func() { m.mu.Lock(); m.stopped++; m.mu.Unlock() }
}

func (m *manualTimers) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.armed)
}

func (m *manualTimers) fire(i int) {
	m.mu.Lock()
	c := m.armed[i]
	m.mu.Unlock()
	c <- time.Now()
}

func graceHarness(t *testing.T, tunnel *fakeTunnel) (*nodeHarness, *manualTimers, cliworker.Dirs, func()) {
	t.Helper()
	timers := &manualTimers{}
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) { m.Timer = timers.timer })
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() {
		_ = h.w.WatchTunnel(ctx, tunnel)
		close(ended)
	}()
	return h, timers, d, func() { cancel(); <-ended }
}

func TestNodeGraceStopsWhatRunsWhenTheTunnelStaysDown(t *testing.T) {
	tunnel := newFakeTunnel(true)
	h, timers, d, stop := graceHarness(t, tunnel)
	defer stop()
	turn := h.start(t, nspec("away", 1, cliworker.Claude, "x"))
	pid := callPID(t, d, cliworker.Claude)
	tunnel.set(false, true)
	eventually(t, "the grace timer", func() bool { return timers.count() == 1 })
	if turn.Over() {
		t.Fatal("the turn ended before the grace")
	}
	timers.fire(0)
	done := last(waitDone(t, turn, 20*time.Second))
	if done.Status != cliworker.StatusStopped {
		t.Fatalf("done = %+v", done)
	}
	eventually(t, "the process to be gone", func() bool { return !alive(pid) })
}

func TestNodeGraceKeepsWhatRunsWhenTheTunnelReturnsInTime(t *testing.T) {
	tunnel := newFakeTunnel(true)
	h, timers, _, stop := graceHarness(t, tunnel)
	defer stop()
	turn := h.start(t, nspec("kept", 1, cliworker.Claude, "x"))
	tunnel.set(false, true)
	eventually(t, "the grace timer", func() bool { return timers.count() == 1 })
	tunnel.set(true, true)
	eventually(t, "the timer to be stopped", func() bool {
		timers.mu.Lock()
		defer timers.mu.Unlock()
		return timers.stopped >= 1
	})
	timers.fire(0)
	time.Sleep(400 * time.Millisecond)
	if turn.Over() {
		t.Fatal("a turn was stopped although the tunnel came back inside the grace")
	}
	tunnel.set(false, true)
	eventually(t, "a new full grace for the next outage", func() bool { return timers.count() == 2 })
	if turn.Over() {
		t.Fatal("the second outage inherited the first one's timer")
	}
}

func TestNodeGraceIgnoresAnOutageThatEndedUnseen(t *testing.T) {
	tunnel := newFakeTunnel(true)
	h, timers, _, stop := graceHarness(t, tunnel)
	defer stop()
	turn := h.start(t, nspec("unseen", 1, cliworker.Claude, "x"))
	tunnel.set(false, true)
	eventually(t, "the grace timer", func() bool { return timers.count() == 1 })
	tunnel.set(true, false)
	tunnel.set(false, false)
	timers.fire(0)
	tunnel.announce()
	eventually(t, "the watcher to arm the new outage", func() bool { return timers.count() == 2 })
	if turn.Over() {
		t.Fatal("the grace of an outage that ended stopped a turn of the next one")
	}
}

func TestNodeGraceDoesNotLoseAChangeBetweenReadingTheStateAndWaiting(t *testing.T) {
	tunnel := newFakeTunnel(true)
	tunnel.afterState = func() { tunnel.set(false, true) }
	h, timers, _, stop := graceHarness(t, tunnel)
	defer stop()
	_ = h
	eventually(t, "the grace of an outage that began while the state was read", func() bool { return timers.count() == 1 })
}

func TestNodeGraceDoesNotStopWhileUp(t *testing.T) {
	tunnel := newFakeTunnel(true)
	h, timers, _, stop := graceHarness(t, tunnel)
	defer stop()
	turn := h.start(t, nspec("up", 1, cliworker.Claude, "x"))
	time.Sleep(300 * time.Millisecond)
	if timers.count() != 0 || turn.Over() {
		t.Fatalf("timers %d, over %v", timers.count(), turn.Over())
	}
}

func TestNodeStopAllStopsEveryTurn(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	a := h.start(t, inConversation(nspec("one", 1, cliworker.Claude, "x"), 1))
	b := h.start(t, inConversation(nspec("two", 1, cliworker.Claude, "x"), 2))
	h.w.StopAll()
	for _, turn := range []*cliworker.Turn{a, b} {
		if done := last(waitDone(t, turn, 20*time.Second)); done.Status != cliworker.StatusStopped {
			t.Fatalf("done = %+v", done)
		}
	}
}

func TestNodeWatchTunnelNeedsANodeWorker(t *testing.T) {
	h := newHarness(t, nil)
	if err := h.w.WatchTunnel(context.Background(), newFakeTunnel(true)); !errors.Is(err, cliworker.ErrNotNode) {
		t.Fatalf("err = %v", err)
	}
}

func TestNodeTurnsOfTheSameSessionStringAreNeverGuessed(t *testing.T) {
	h := newNode(t, nil)
	s1 := inConversation(nspec("a1", 1, cliworker.Claude, "x"), 1)
	s2 := inConversation(nspec("b1", 1, cliworker.Claude, "x"), 2)
	s2.Slot = "2"
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 2000, Probes: []string{"ask:" + s1.Session}})
	other, err := h.w.LayoutForTest().EnsureSlot(h.w.NodeHomeForTest(1), cliworker.Claude, "2")
	if err != nil {
		t.Fatal(err)
	}
	clitest.SignIn(t, "claude", other.ConfigOf(cliworker.Claude, "2"))
	clitest.WriteScenario(t, other.ConfigOf(cliworker.Claude, "2"), clitest.Scenario{SleepMS: 60_000})
	second := h.start(t, s2)
	eventually(t, "the second turn to be working", func() bool { events, _, _ := second.Events(0); return len(events) >= 2 })
	first := h.start(t, s1)
	done := last(waitDone(t, first, 30*time.Second))
	if got := probeResult(done.Text, "ask:"+s1.Session); !strings.Contains(got, "denied") {
		t.Fatalf("an ambiguous hook was answered: %q (%+v)", got, done)
	}
	for _, c := range []int64{1, 2} {
		if qs, _ := h.w.NodeQuestions(nacct(1), c); len(qs) != 0 {
			t.Fatalf("a question was made for an ambiguous hook: %+v", qs)
		}
	}
	_, _ = h.w.StopNode(nacct(1), s2.ID)
}

func TestNodeASingleTurnOfASessionStringIsAnswered(t *testing.T) {
	h := newNode(t, nil)
	s := nspec("only", 1, cliworker.Claude, "x")
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{Probes: []string{"ask:" + s.Session}})
	turn := h.start(t, s)
	q := nodeQuestion(t, h, 1)
	if err := h.w.NodeAnswerQuestion(nacct(1), 7, q.ID, true); err != nil {
		t.Fatal(err)
	}
	done := last(waitDone(t, turn, 30*time.Second))
	if got := probeResult(done.Text, "ask:"+s.Session); !strings.Contains(got, "ran") {
		t.Fatalf("a single match was refused: %q", got)
	}
}

func TestNodeAStoppingTurnDeniesEveryHook(t *testing.T) {
	h := newNode(t, nil)
	touch := &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{Tool: touch, SleepMS: 60_000, SucceedOnTerm: true})
	turn := h.start(t, nspec("quiet", 1, cliworker.Claude, "go"))
	callPID(t, d, cliworker.Claude)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		if over, err := h.w.StopNode(nacct(1), "quiet"); err != nil || !over {
			t.Errorf("stop = %v, %v", over, err)
		}
	}()
	for until := time.Now().Add(800 * time.Millisecond); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		if qs, _ := h.w.NodeQuestions(nacct(1), 7); len(qs) != 0 {
			t.Fatalf("a stopping turn asked: %+v", qs)
		}
	}
	<-stopped
	events := waitDone(t, turn, 30*time.Second)
	for _, e := range events {
		if e.Type == cliworker.EventText && strings.Contains(e.Text, "tool Bash: ran") {
			t.Fatalf("a tool ran after the stop: %q", e.Text)
		}
	}
}

func TestNodeCLISeesNoCredentialOfTheNodeOrTheServer(t *testing.T) {
	nodeCredential := strings.Join([]string{"node", "credential", "sentinel", "0f3a"}, "-")
	serverToken := strings.Join([]string{"server", "turn", "token", "sentinel", "7c1d"}, ".")
	t.Setenv("TASKTO_NODE_CREDENTIAL", nodeCredential)
	t.Setenv("TASKTO_SERVER_TOKEN", serverToken)
	for _, cli := range cliworker.CLIs {
		t.Run(string(cli), func(t *testing.T) {
			h := relayNode(t, &fakeRelay{})
			h.dirs(t, 1, cli, clitest.Scenario{Probes: []string{"leak:" + nodeCredential + "," + serverToken, "sockfds", "self"}})
			s := nspec("secret", 1, cli, "go")
			s.ToolsToken = serverToken
			done := last(waitDone(t, h.start(t, s), 30*time.Second))
			if done.Status != cliworker.StatusOK {
				t.Fatalf("done = %+v", done)
			}
			if got := probeResult(done.Text, "leak:"+nodeCredential+","+serverToken); got != "ok clean" {
				t.Fatalf("the CLI could see a credential: %q", got)
			}
			if got := strings.TrimSpace(probeResult(done.Text, "sockfds")); got != "ok" {
				t.Fatalf("the CLI inherited sockets: %q", got)
			}
			var shown []string
			for _, line := range strings.Split(done.Text, "\n") {
				if !strings.HasPrefix(line, "probe leak:") {
					shown = append(shown, line)
				}
			}
			if text := strings.Join(shown, "\n"); strings.Contains(text, nodeCredential) || strings.Contains(text, serverToken) {
				t.Fatal("a credential reached the turn's events")
			}
		})
	}
}

func TestNodeTurnOutlivesTheRequestThatStartedIt(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := h.w.StartNodeContext(ctx, nspec("outlives", 1, cliworker.Claude, "x")); err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(600 * time.Millisecond)
	turn, err := h.w.NodeTurnOf(nacct(1), "outlives")
	if err != nil || turn.Over() {
		t.Fatalf("turn = %v, over %v", err, err == nil && turn.Over())
	}
	_, _ = h.w.StopNode(nacct(1), "outlives")
}

func TestNodeDeadlineCountsFromTheRequestsArrivalNotFromItsBody(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	const ttl = time.Second
	s := nspec("slowbody", 1, cliworker.Claude, "x")
	s.TTLMillis = ttl.Milliseconds()
	body, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	reading := &firstReadBody{r: pr, first: make(chan struct{})}
	req := httptest.NewRequest(http.MethodPost, "/turns", reading)
	req.Header.Set("X-Taskto-Identity", cliworker.IdentityForTest(1))
	rec := httptest.NewRecorder()
	served := make(chan struct{})
	go func() {
		n.handler.ServeHTTP(rec, req)
		close(served)
	}()
	<-reading.first
	time.Sleep(ttl + 100*time.Millisecond)
	_, _ = pw.Write(body)
	_ = pw.Close()
	<-served
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("start: %d %s, want a refusal: the time to live ran out before the body came", rec.Code, rec.Body.String())
	}
	if turns, _ := h.w.NodeTurnList(nacct(1)); len(turns) != 0 {
		t.Fatalf("a turn started whose deadline had passed before its body arrived: %v", turns)
	}
}

type firstReadBody struct {
	r     io.Reader
	once  sync.Once
	first chan struct{}
}

func (b *firstReadBody) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.first) })
	return b.r.Read(p)
}

func TestNodeTurnIgnoresTheContainerWorkersTimeout(t *testing.T) {
	h := newNode(t, func(_ *cliworker.NodeMode, c *cliworker.Config) { c.TurnTimeout = 300 * time.Millisecond })
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 1200})
	if done := last(waitDone(t, h.start(t, nspec("long", 1, cliworker.Claude, "x")), 30*time.Second)); done.Status != cliworker.StatusOK {
		t.Fatalf("a node turn was cut by the per-launch timeout: %+v", done)
	}
}

func TestNodeStopAllCancelsALoginToo(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	l, err := h.w.StartLogin(nacct(1), cliworker.Claude, "")
	if err != nil {
		t.Fatal(err)
	}
	h.w.StopAll()
	select {
	case <-l.Done():
	case <-time.After(20 * time.Second):
		t.Fatal("the login did not end")
	}
	if got := l.Info().State; got != cliworker.LoginCancelled {
		t.Fatalf("login = %v", got)
	}
}

func TestNodeConversationStaysReservedWhileAGroupSurvivesItsTurn(t *testing.T) {
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	turn := h.start(t, nspec("first", 1, cliworker.Claude, "x"))
	callPID(t, d, cliworker.Claude)
	defer cliworker.SetRecordWaitForTest(200 * time.Millisecond)()
	var survives atomic.Bool
	survives.Store(true)
	defer h.w.SetGroupExistsForTest(func(int) bool { return survives.Load() })()
	if _, err := h.w.StopNode(nacct(1), "first"); err != nil {
		t.Fatal(err)
	}
	waitDone(t, turn, 20*time.Second)
	if _, err := h.w.StartNode(nspec("second", 1, cliworker.Claude, "x")); !errors.Is(err, cliworker.ErrTurnClash) {
		t.Fatalf("a turn started beside a group that was not confirmed gone: %v", err)
	}
	survives.Store(false)
	if _, err := h.w.StartNode(nspec("second", 1, cliworker.Claude, "x")); err != nil {
		t.Fatalf("the conversation stayed reserved after its group was gone: %v", err)
	}
}

func TestNodeMissingSessionIsNotRetriedBesideASurvivingGroup(t *testing.T) {
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	defer cliworker.SetRecordWaitForTest(100 * time.Millisecond)()
	defer h.w.SetGroupExistsForTest(func(int) bool { return true })()
	s := nspec("retry", 1, cliworker.Claude, "x")
	s.Resume, s.FallbackSession = true, "00000000-0000-4000-8000-0000000000ff"
	done := last(waitDone(t, h.start(t, s), 30*time.Second))
	if done.Status == cliworker.StatusOK || len(clitest.Calls(t, d.Config(cliworker.Claude))) != 1 {
		t.Fatalf("done = %+v, calls %d", done, len(clitest.Calls(t, d.Config(cliworker.Claude))))
	}
}

func TestNodeMissingSessionIsRetriedOnceTheGroupIsGone(t *testing.T) {
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	s := nspec("retry", 1, cliworker.Claude, "x")
	s.Resume, s.FallbackSession = true, "00000000-0000-4000-8000-0000000000ff"
	done := last(waitDone(t, h.start(t, s), 30*time.Second))
	if done.Status != cliworker.StatusOK || len(clitest.Calls(t, d.Config(cliworker.Claude))) != 2 {
		t.Fatalf("done = %+v, calls %d", done, len(clitest.Calls(t, d.Config(cliworker.Claude))))
	}
}

func TestNodeStartWhoseTimePassesWhileItIsAdmittedIsRefused(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	defer cliworker.SetStartPauseForTest(func() { time.Sleep(400 * time.Millisecond) })()
	s := nspec("slow", 1, cliworker.Claude, "x")
	s.TTLMillis = 150
	if _, err := h.w.StartNode(s); err == nil {
		t.Fatal("a start whose time passed during its admission was admitted")
	}
	if turns, _ := h.w.NodeTurnList(nacct(1)); len(turns) != 0 {
		t.Fatalf("it started: %v", turns)
	}
}

func TestNodeTurnThatEndsAsItsDeadlinePassesIsNotOK(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	defer cliworker.SetExitPauseForTest(func() { time.Sleep(900 * time.Millisecond) })()
	s := nspec("edge", 1, cliworker.Claude, "x")
	s.TTLMillis = 600
	if done := last(waitDone(t, h.start(t, s), 30*time.Second)); done.Status != cliworker.StatusFailed || !strings.Contains(done.Text, "ran longer than 600ms") {
		t.Fatalf("a turn that finished after its deadline ended %+v", done)
	}
}

func TestNodeConversationIsFreeOnceItsGroupWasConfirmedGoneEvenIfTheNumberIsReused(t *testing.T) {
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	turn := h.start(t, nspec("first", 1, cliworker.Claude, "x"))
	callPID(t, d, cliworker.Claude)
	if _, err := h.w.StopNode(nacct(1), "first"); err != nil {
		t.Fatal(err)
	}
	waitDone(t, turn, 20*time.Second)
	defer h.w.SetGroupExistsForTest(func(int) bool { return true })()
	if _, err := h.w.StartNode(nspec("second", 1, cliworker.Claude, "x")); err != nil {
		t.Fatalf("a group number that another group now holds kept the conversation reserved: %v", err)
	}
}

func TestNodeConversationStaysReservedPastRetentionWhileAGroupSurvives(t *testing.T) {
	h := newNode(t, func(_ *cliworker.NodeMode, c *cliworker.Config) { c.Keep = 200 * time.Millisecond })
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	turn := h.start(t, nspec("first", 1, cliworker.Claude, "x"))
	callPID(t, d, cliworker.Claude)
	defer cliworker.SetRecordWaitForTest(100 * time.Millisecond)()
	var survives atomic.Bool
	survives.Store(true)
	defer h.w.SetGroupExistsForTest(func(int) bool { return survives.Load() })()
	if _, err := h.w.StopNode(nacct(1), "first"); err != nil {
		t.Fatal(err)
	}
	waitDone(t, turn, 20*time.Second)
	time.Sleep(900 * time.Millisecond)
	if _, err := h.w.StartNode(nspec("second", 1, cliworker.Claude, "x")); !errors.Is(err, cliworker.ErrTurnClash) {
		t.Fatalf("a turn started beside a group that outlived the turn's retention: %v", err)
	}
	survives.Store(false)
	eventually(t, "the conversation to be free once its group is gone", func() bool {
		_, err := h.w.StartNode(nspec("second", 1, cliworker.Claude, "x"))
		return err == nil
	})
}

func TestNodeGraceDoesNotStopATurnAdmittedAfterTheReconnect(t *testing.T) {
	tunnel := newFakeTunnel(true)
	h, timers, _, stop := graceHarness(t, tunnel)
	defer stop()
	old := h.start(t, inConversation(nspec("old", 1, cliworker.Claude, "x"), 1))
	tunnel.set(false, true)
	eventually(t, "the grace timer", func() bool { return timers.count() == 1 })
	var fresh *cliworker.Turn
	tunnel.mu.Lock()
	tunnel.afterState = func() {
		tunnel.set(true, false)
		fresh = h.start(t, inConversation(nspec("fresh", 1, cliworker.Claude, "x"), 2))
	}
	tunnel.mu.Unlock()
	timers.fire(0)
	if done := last(waitDone(t, old, 20*time.Second)); done.Status != cliworker.StatusStopped {
		t.Fatalf("the turn of the outage ended %+v", done)
	}
	time.Sleep(400 * time.Millisecond)
	if fresh == nil || fresh.Over() {
		t.Fatal("a turn admitted after the tunnel returned was stopped by the grace of the outage before it")
	}
	_, _ = h.w.StopNode(nacct(1), "fresh")
}

func TestNodeStartWhoseTimePassesWhilePairingIsBoundIsRefused(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	var slept atomic.Bool
	defer cliworker.SetFaultForTest(func(op, path string) error {
		if op == "filesync" && filepath.Base(path) == "identity" && slept.CompareAndSwap(false, true) {
			time.Sleep(500 * time.Millisecond)
		}
		return nil
	})()
	s := nspec("binding", 1, cliworker.Claude, "x")
	s.TTLMillis = 200
	if _, err := h.w.StartNode(s); err == nil {
		t.Fatal("a start whose time passed while the pairing was written was admitted")
	}
	if turns, _ := h.w.NodeTurnList(nacct(1)); len(turns) != 0 {
		t.Fatalf("it started: %v", turns)
	}
}

func TestAMissingSessionIsRetriedByTheContainerWorkerWhateverItsGroupDoes(t *testing.T) {
	h := newHarness(t, nil)
	dirs := h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
	defer h.w.SetGroupExistsForTest(func(int) bool { return true })()
	s := spec("container-missing", 1, cliworker.Claude, "hi")
	s.Session, s.Resume, s.FreshPrompt = "00000000-0000-4000-8000-00000000dead", true, "the story so far, then: hi"
	if done := last(run(t, h.w, s)); done.Status != cliworker.StatusOK || len(clitest.Calls(t, dirs.Config(cliworker.Claude))) != 2 {
		t.Fatalf("done = %+v", done)
	}
}

func TestNodeCLIInheritsNoDescriptorTheNodeItselfInherited(t *testing.T) {
	syscall.ForkLock.Lock()
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	syscall.ForkLock.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(pair[0])
	defer syscall.Close(pair[1])
	for _, cli := range cliworker.CLIs {
		t.Run(string(cli), func(t *testing.T) {
			h := relayNode(t, &fakeRelay{})
			h.dirs(t, 1, cli, clitest.Scenario{Probes: []string{"sockfds"}})
			done := last(waitDone(t, h.start(t, nspec("inherited", 1, cli, "go")), 30*time.Second))
			if done.Status != cliworker.StatusOK {
				t.Fatalf("done = %+v", done)
			}
			if got := strings.TrimSpace(probeResult(done.Text, "sockfds")); got != "ok" {
				t.Fatalf("the CLI inherited sockets: %q", got)
			}
		})
	}
}

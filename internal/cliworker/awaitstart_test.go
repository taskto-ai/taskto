//go:build unix

package cliworker_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func awaiting(id string) cliworker.TurnSpec {
	s := spec(id, 1, cliworker.Claude, "hello")
	s.AwaitsStart = true
	return s
}

func readyTurn(t *testing.T, w *cliworker.Worker, id string) *cliworker.Turn {
	t.Helper()
	turn, _, err := w.Start(awaiting(id))
	if err != nil {
		t.Fatal(err)
	}
	waitReady(t, turn)
	return turn
}

func aged(w *cliworker.Worker, by time.Duration) cliworker.Mark {
	m := w.Mark()
	m.At -= by
	return m
}

func waitReady(t *testing.T, turn *cliworker.Turn) {
	t.Helper()
	waitLaunch(t, turn, 1)
}

func waitLaunch(t *testing.T, turn *cliworker.Turn, number int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		events, _, _ := turn.Events(0)
		if slices.ContainsFunc(events, func(e cliworker.Event) bool { return e.Type == cliworker.EventReady && e.Launch == number }) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the turn never said it is ready")
}

func TestATurnThatAwaitsItsStartRunsOnlyOnceItIsLetGo(t *testing.T) {
	h := newHarness(t, nil)
	dirs := h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
	turn := readyTurn(t, h.w, "go")
	time.Sleep(100 * time.Millisecond)
	if n := len(clitest.Calls(t, dirs.Config(cliworker.Claude))); n != 0 {
		t.Fatalf("the CLI ran %d times before it was let go", n)
	}
	if err := h.w.BeginTurnOf(context.Background(), acct(2), "go", 1, h.w.Mark()); !errors.Is(err, cliworker.ErrNotAwaiting) {
		t.Fatalf("another person let it go: %v", err)
	}
	if err := h.w.BeginTurnOf(context.Background(), acct(1), "go", 1, h.w.Mark()); err != nil {
		t.Fatal(err)
	}
	if done := last(waitDone(t, turn, 20*time.Second)); done.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", done)
	}
}

func TestATurnThatIsNeverLetGoNeverRuns(t *testing.T) {
	for name, end := range map[string]func(h *harness){
		"no word": func(*harness) {},
		"stopped": func(h *harness) { h.w.StopTurnOf(acct(1), "stay") },
		"stopped, go": func(h *harness) {
			h.w.StopTurnOf(acct(1), "stay")
			_ = h.w.BeginTurnOf(context.Background(), acct(1), "stay", 1, h.w.Mark())
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, func(c *cliworker.Config) { c.StartTimeout = 300 * time.Millisecond })
			dirs := h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
			turn := readyTurn(t, h.w, "stay")
			end(h)
			if done := last(waitDone(t, turn, 20*time.Second)); done.Status == cliworker.StatusOK {
				t.Fatalf("done = %+v", done)
			}
			if n := len(clitest.Calls(t, dirs.Config(cliworker.Claude))); n != 0 {
				t.Fatalf("the CLI ran %d times", n)
			}
			if err := h.w.BeginTurnOf(context.Background(), acct(1), "stay", 1, h.w.Mark()); !errors.Is(err, cliworker.ErrNotAwaiting) {
				t.Fatalf("a turn that ended was let go: %v", err)
			}
		})
	}
}

func TestATurnInTheWorkersQueueIsNotReady(t *testing.T) {
	h := newHarness(t, func(c *cliworker.Config) { c.MaxTurns, c.MaxTurnsPerUser = 1, 1 })
	h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
	first := readyTurn(t, h.w, "first")
	second, _, err := h.w.Start(awaiting("second"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := h.w.BeginTurnOf(context.Background(), acct(1), "second", 1, h.w.Mark()); !errors.Is(err, cliworker.ErrNotAwaiting) {
		t.Fatalf("a queued turn was let go: %v", err)
	}
	h.w.StopTurnOf(acct(1), "first")
	waitDone(t, first, 20*time.Second)
	waitReady(t, second)
	h.w.StopTurnOf(acct(1), "second")
	waitDone(t, second, 20*time.Second)
}

func TestATurnThatAwaitsItsStartIsLetGoThroughTheWorkersAPI(t *testing.T) {
	h := newHarness(t, nil)
	h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
	remote := serve(t, h)
	if _, _, err := remote.StartTurn(awaiting("far")); err != nil {
		t.Fatal(err)
	}
	turn, ok := h.w.TurnOf(acct(1), "far")
	if !ok {
		t.Fatal("the worker has no such turn")
	}
	waitReady(t, turn)
	if err := remote.BeginTurn(t.Context(), acct(1), "far", 1, h.w.Mark()); err != nil {
		t.Fatal(err)
	}
	if done := last(waitDone(t, turn, 20*time.Second)); done.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", done)
	}
}

func TestAnOlderWorkerNeverRunsATurnThatAwaitsItsStart(t *testing.T) {
	h := newHarness(t, nil)
	dirs := h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
	var asked []string
	remote := serveWrapped(t, h, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.URL.Path)
			if r.URL.Path != "/turns" {
				http.NotFound(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	if _, _, err := remote.StartTurn(awaiting("old")); err == nil {
		t.Fatal("an older worker took the turn")
	}
	if len(asked) != 1 || asked[0] == "/turns" {
		t.Fatalf("the older worker was asked %v", asked)
	}
	if n := len(clitest.Calls(t, dirs.Config(cliworker.Claude))); n != 0 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

func calls(t *testing.T, dirs cliworker.Dirs) int {
	t.Helper()
	return len(clitest.Calls(t, dirs.Config(cliworker.Claude)))
}

func TestAStopBeforeTheLaunchKeepsAnAuthorizedTurnFromLaunching(t *testing.T) {
	h := newHarness(t, nil)
	dirs := h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
	turn := readyTurn(t, h.w, "between")
	paused, resume := make(chan struct{}), make(chan struct{})
	t.Cleanup(cliworker.SetLaunchPauseForTest(func() { close(paused); <-resume }))
	begun := make(chan error, 1)
	go func() { begun <- h.w.BeginTurnOf(context.Background(), acct(1), "between", 1, h.w.Mark()) }()
	<-paused
	h.w.StopTurnOf(acct(1), "between")
	select {
	case err := <-begun:
		t.Fatalf("the start was answered before the launch was decided: %v", err)
	default:
	}
	close(resume)
	if err := <-begun; !errors.Is(err, cliworker.ErrNotAwaiting) {
		t.Fatalf("the start of a turn that never launched = %v", err)
	}
	waitDone(t, turn, 20*time.Second)
	if n := calls(t, dirs); n != 0 {
		t.Fatalf("the CLI ran %d times after the stop", n)
	}
}

func TestAnAuthorizationThatRanOutWhileTheLaunchWaitedLaunchesNothing(t *testing.T) {
	h := newHarness(t, nil)
	dirs := h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
	turn := readyTurn(t, h.w, "late")
	t.Cleanup(cliworker.SetLaunchPauseForTest(func() { time.Sleep(400 * time.Millisecond) }))
	if err := h.w.BeginTurnOf(context.Background(), acct(1), "late", 1, aged(h.w, 1800*time.Millisecond)); !errors.Is(err, cliworker.ErrNotAwaiting) {
		t.Fatalf("begin = %v", err)
	}
	waitDone(t, turn, 20*time.Second)
	if n := calls(t, dirs); n != 0 {
		t.Fatalf("the CLI ran %d times on an authorization that had run out", n)
	}
}

func TestTheRetryOfAMissingSessionNeedsItsOwnAuthorization(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		t.Run(map[bool]string{true: "given", false: "not given"}[allowed], func(t *testing.T) {
			h := newHarness(t, func(c *cliworker.Config) { c.StartTimeout = 5 * time.Second })
			dirs := h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
			s := awaiting("again")
			s.Session, s.Resume, s.FreshPrompt = "00000000-0000-4000-8000-00000000dead", true, "from the start"
			turn, _, err := h.w.Start(s)
			if err != nil {
				t.Fatal(err)
			}
			waitLaunch(t, turn, 1)
			for _, early := range []int{0, 2} {
				if err := h.w.BeginTurnOf(context.Background(), acct(1), "again", early, h.w.Mark()); !errors.Is(err, cliworker.ErrNotAwaiting) {
					t.Fatalf("launch %d before it was announced = %v", early, err)
				}
			}
			if err := h.w.BeginTurnOf(context.Background(), acct(1), "again", 1, h.w.Mark()); err != nil {
				t.Fatal(err)
			}
			waitLaunch(t, turn, 2)
			time.Sleep(100 * time.Millisecond)
			if n := calls(t, dirs); n != 1 {
				t.Fatalf("the CLI ran %d times on one authorization", n)
			}
			if err := h.w.BeginTurnOf(context.Background(), acct(1), "again", 1, h.w.Mark()); err != nil {
				t.Fatalf("the first launch's start, sent again = %v", err)
			}
			time.Sleep(100 * time.Millisecond)
			if n := calls(t, dirs); n != 1 {
				t.Fatalf("the CLI ran %d times: the first launch's start let the second one go", n)
			}
			if !allowed {
				h.w.StopTurnOf(acct(1), "again")
				waitDone(t, turn, 20*time.Second)
				if n := calls(t, dirs); n != 1 {
					t.Fatalf("the CLI ran %d times after the stop", n)
				}
				return
			}
			if err := h.w.BeginTurnOf(context.Background(), acct(1), "again", 2, h.w.Mark()); err != nil {
				t.Fatal(err)
			}
			if done := last(waitDone(t, turn, 20*time.Second)); done.Status != cliworker.StatusOK {
				t.Fatalf("done = %+v", done)
			}
			for _, c := range clitest.Calls(t, dirs.Config(cliworker.Claude)) {
				if !slices.Contains(c.Args, "WebFetch,WebSearch") {
					t.Errorf("a launch kept its web tools: %q", c.Args)
				}
			}
		})
	}
}

func TestAnEndedTurnIsNeverStartedEvenWhenItsStartArrivesLater(t *testing.T) {
	h := newHarness(t, nil)
	h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
	remote := serve(t, h)
	end, err := remote.EndTurn(t.Context(), acct(1), "early")
	if err != nil || end.Known || !end.Over || end.Launched {
		t.Fatalf("end of an unknown turn = %+v, %v", end, err)
	}
	if _, _, err := remote.StartTurn(awaiting("early")); !errors.Is(err, cliworker.ErrStopped) {
		t.Fatalf("a start after the stop = %v", err)
	}
	other := awaiting("early")
	other.User, other.Identity = 2, acct(2).Identity
	h.user(t, 2, cliworker.Claude, clitest.Scenario{}, true)
	if _, _, err := h.w.Start(other); err != nil {
		t.Fatalf("another account's turn was refused: %v", err)
	}
}

func TestTheEndOfATurnSaysWhetherItLaunchedAndHowItEnded(t *testing.T) {
	h := newHarness(t, nil)
	h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
	remote := serve(t, h)
	readyTurn(t, h.w, "waits")
	if end, err := remote.EndTurn(t.Context(), acct(1), "waits"); err != nil || !end.Known || !end.Over || end.Launched || end.Status != cliworker.StatusStopped {
		t.Fatalf("end = %+v, %v", end, err)
	}
	turn := readyTurn(t, h.w, "runs")
	if err := remote.BeginTurn(t.Context(), acct(1), "runs", 1, h.w.Mark()); err != nil {
		t.Fatal(err)
	}
	waitDone(t, turn, 20*time.Second)
	if end, err := remote.EndTurn(t.Context(), acct(1), "runs"); err != nil || !end.Over || !end.Launched || end.Status != cliworker.StatusOK {
		t.Fatalf("end = %+v, %v", end, err)
	}
	if _, err := remote.EndTurn(t.Context(), acct(2), "runs"); !errors.Is(err, cliworker.ErrTurnClash) {
		t.Fatalf("another account's word about it = %v", err)
	}
	known, err := remote.KnownTurns(t.Context())
	if err != nil || len(known) != 2 || !known[0].Over || known[0].ID != "runs" || known[0].User != 1 || known[0].Identity != acct(1).Identity {
		t.Fatalf("known = %+v, %v", known, err)
	}
}

func TestAnAllowIsRefusedOnceTheTurnIsToldToStop(t *testing.T) {
	h := newHarness(t, nil)
	h.user(t, 1, cliworker.Claude, clitest.Scenario{Tool: touch}, true)
	remote := serve(t, h)
	turn := readyTurn(t, h.w, "asks")
	if err := remote.BeginTurn(t.Context(), acct(1), "asks", 1, h.w.Mark()); err != nil {
		t.Fatal(err)
	}
	q := question(t, h.w, 1)
	if err := remote.Answer(t.Context(), acct(1), 7, q.ID, true); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("an allow with no authorization = %v", err)
	}
	if _, err := remote.EndTurn(t.Context(), acct(1), "asks"); err != nil {
		t.Fatal(err)
	}
	if err := remote.AllowQuestion(t.Context(), acct(1), "asks", q.ID, h.w.Mark()); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("an allow after the stop = %v", err)
	}
	for _, p := range permissionEvents(waitDone(t, turn, 20*time.Second)) {
		if p.Status == cliworker.PermissionAllowed {
			t.Fatalf("the turn was allowed: %+v", p)
		}
	}
}

func TestAnAllowWithAnAuthorizationIsFollowed(t *testing.T) {
	h := newHarness(t, nil)
	h.user(t, 1, cliworker.Claude, clitest.Scenario{Tool: touch}, true)
	remote := serve(t, h)
	turn := readyTurn(t, h.w, "asks")
	if err := remote.BeginTurn(t.Context(), acct(1), "asks", 1, h.w.Mark()); err != nil {
		t.Fatal(err)
	}
	q := question(t, h.w, 1)
	if err := remote.AllowQuestion(t.Context(), acct(1), "asks", q.ID, h.w.Mark()); err != nil {
		t.Fatal(err)
	}
	if got := toolOutcome(last(waitDone(t, turn, 20*time.Second)).Text); !strings.HasPrefix(got, "ran") {
		t.Fatalf("tool: %s", got)
	}
}

func TestAStartWhoseReplyWasCutShortIsNotARefusal(t *testing.T) {
	h := newHarness(t, nil)
	h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
	remote := serveWrapped(t, h, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(discardBody{w}, r)
		})
	})
	if _, _, err := remote.StartTurn(awaiting("cut")); !errors.Is(err, cliworker.ErrBadReply) {
		t.Fatalf("start = %v", err)
	}
	if _, ok := h.w.TurnOf(acct(1), "cut"); !ok {
		t.Fatal("the worker did not take the turn")
	}
}

type discardBody struct{ http.ResponseWriter }

func (d discardBody) Write(b []byte) (int, error) { return len(b), nil }

func TestATurnWithoutFilesRunsApartFromTheWorkingFolder(t *testing.T) {
	h := newHarness(t, nil)
	dirs := h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
	old := filepath.Join(dirs.Conversation(7), "files", "old.md")
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("a space's text"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := spec("apart", 1, cliworker.Claude, "hello")
	s.NoFiles = true
	if done := last(run(t, h.w, s)); done.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", done)
	}
	got := clitest.Calls(t, dirs.Config(cliworker.Claude))[0].Dir
	want, err := filepath.EvalSymlinks(dirs.WorkDir(7, true))
	if err != nil || got != want && got != dirs.WorkDir(7, true) {
		t.Fatalf("it ran in %q, want %q (%v)", got, want, err)
	}
	if entries, err := os.ReadDir(want); err != nil || len(entries) != 0 {
		t.Fatalf("its directory holds %v, %v", entries, err)
	}
	if err := os.Remove(want); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dirs.Conversation(7), want); err != nil {
		t.Fatal(err)
	}
	s.ID = "linked"
	if done := last(run(t, h.w, s)); done.Status != cliworker.StatusFailed {
		t.Fatalf("a turn ran in a linked directory: %+v", done)
	}
}

func TestAStartSentAgainIsTheSameLaunchWithItsRealOutcome(t *testing.T) {
	h := newHarness(t, nil)
	dirs := h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
	remote := serve(t, h)
	turn := readyTurn(t, h.w, "twice")
	answers := make(chan error, 5)
	for range cap(answers) {
		go func() { answers <- remote.BeginTurn(t.Context(), acct(1), "twice", 1, h.w.Mark()) }()
	}
	for range cap(answers) {
		if err := <-answers; err != nil {
			t.Fatalf("a repeated start = %v", err)
		}
	}
	waitDone(t, turn, 20*time.Second)
	if err := remote.BeginTurn(t.Context(), acct(1), "twice", 1, h.w.Mark()); err != nil {
		t.Fatalf("a start sent again after the end = %v", err)
	}
	if n := calls(t, dirs); n != 1 {
		t.Fatalf("the CLI ran %d times", n)
	}

	refused := readyTurn(t, h.w, "refused")
	resume := cliworker.SetLaunchPauseForTest(func() { h.w.StopTurnOf(acct(1), "refused") })
	for range 2 {
		if err := remote.BeginTurn(t.Context(), acct(1), "refused", 1, h.w.Mark()); !errors.Is(err, cliworker.ErrNotAwaiting) {
			t.Fatalf("a start that launched nothing = %v", err)
		}
	}
	resume()
	waitDone(t, refused, 20*time.Second)
	if n := calls(t, dirs); n != 1 {
		t.Fatalf("the CLI ran %d times", n)
	}
}

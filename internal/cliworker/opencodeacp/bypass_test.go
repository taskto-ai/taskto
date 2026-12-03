package opencodeacp

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func toolUpdate(session, id, kind, status string) string {
	fields := `"sessionUpdate":"tool_call_update","toolCallId":"` + id + `","status":"` + status + `"`
	if kind != "" {
		fields += `,"kind":"` + kind + `"`
	}
	return `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + session + `","update":{` + fields + `}}}`
}

type answers struct {
	mu    sync.Mutex
	count int
}

func (a *answers) Write(b []byte) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.count += strings.Count(string(b), `"outcome":`)
	return len(b), nil
}

func (a *answers) seen() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.count
}

func runScripted(t *testing.T, lines []string, turn Turn, handler Handler) (Result, error) {
	t.Helper()
	read, write := io.Pipe()
	defer read.Close()
	out := &answers{}
	go func() {
		defer write.Close()
		for _, line := range lines {
			before := out.seen()
			if _, err := io.WriteString(write, line+"\n"); err != nil {
				return
			}
			if strings.Contains(line, "session/request_permission") {
				for range 500 {
					if out.seen() > before {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
		}
	}()
	return Run(read, out, turn, handler)
}

func askFor(id string) string {
	return strings.Replace(permission, "tool-1", id, 1)
}

func askKind(id, kind string) string {
	return strings.Replace(askFor(id), `"title"`, `"kind":"`+kind+`","title"`, 1)
}

func TestRunStopsAMutatingToolThatRanWithoutTheOwnersApproval(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enforce bool
		allow   bool
		lines   []string
		bypass  bool
	}{
		{"no request", true, true, []string{toolUpdate("ses_test", "tool-1", "execute", "completed")}, true},
		{"read needs none", true, true, []string{toolUpdate("ses_test", "tool-1", "read", "completed")}, false},
		{"unknown kind", true, true, []string{toolUpdate("ses_test", "tool-1", "other", "completed")}, false},
		{"approved", true, true, []string{toolUpdate("ses_test", "tool-1", "execute", "in_progress"), permission, toolUpdate("ses_test", "tool-1", "", "completed")}, false},
		{"denied but ran", true, false, []string{permission, toolUpdate("ses_test", "tool-1", "edit", "completed")}, true},
		{"denied and failed", true, false, []string{permission, toolUpdate("ses_test", "tool-1", "edit", "failed")}, false},
		{"kind from an earlier update", true, true, []string{toolUpdate("ses_test", "tool-1", "fetch", "pending"), toolUpdate("ses_test", "tool-1", "", "completed")}, true},
		{"approval of another call", true, true, []string{askFor("tool-2"), toolUpdate("ses_test", "tool-1", "delete", "completed")}, true},
		{"approval is used once", true, true, []string{toolUpdate("ses_test", "tool-1", "move", "pending"), permission, toolUpdate("ses_test", "tool-1", "move", "completed"), toolUpdate("ses_test", "tool-1", "move", "completed")}, true},
		{"approval of a kind the earlier update did not name", true, true, []string{toolUpdate("ses_test", "tool-1", "fetch", "pending"), askKind("tool-1", "execute"), toolUpdate("ses_test", "tool-1", "", "completed")}, true},
		{"approval that names no kind and none is known", true, true, []string{permission, toolUpdate("ses_test", "tool-1", "execute", "completed")}, true},
		{"approval of the kind the call completes as", true, true, []string{askKind("tool-1", "execute"), toolUpdate("ses_test", "tool-1", "execute", "completed")}, false},
		{"denied request names the kind, the completion names none", true, false, []string{askKind("tool-1", "execute"), toolUpdate("ses_test", "tool-1", "", "completed")}, true},
		{"approved request names the kind, the completion names none", true, true, []string{askKind("tool-1", "execute"), toolUpdate("ses_test", "tool-1", "", "completed")}, false},
		{"operation changed after approval", true, true, []string{toolUpdate("ses_test", "tool-1", "read", "pending"), permission, toolUpdate("ses_test", "tool-1", "execute", "completed")}, true},
		{"another session is ignored", true, true, []string{toolUpdate("ses_other", "tool-1", "execute", "completed")}, false},
		{"not enforced", false, true, []string{toolUpdate("ses_test", "tool-1", "execute", "completed")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := append([]string{initialized, created}, tc.lines...)
			lines = append(lines, prompted)
			_, err := runScripted(t, lines, Turn{Enforce: tc.enforce}, Handler{
				Allow: func(ToolCall) bool { return tc.allow },
			})
			if got := errors.Is(err, ErrApprovalBypass); got != tc.bypass || (!tc.bypass && err != nil) {
				t.Fatalf("bypass = %v, err = %v", got, err)
			}
		})
	}
}

func TestRunDoesNotPassABypassedUpdateOn(t *testing.T) {
	var updates []Update
	_, err := Run(strings.NewReader(strings.Join([]string{initialized, created, toolUpdate("ses_test", "tool-1", "execute", "completed"), prompted}, "\n")), io.Discard, Turn{Enforce: true}, Handler{
		Update: func(u Update) { updates = append(updates, u) },
	})
	if !errors.Is(err, ErrApprovalBypass) || len(updates) != 0 {
		t.Fatalf("err = %v, updates = %+v", err, updates)
	}
}

type waitingRun struct {
	err          error
	whileWaiting error
	out          string
}

func runWhileAQuestionWaits(t *testing.T, after []string) waitingRun {
	t.Helper()
	read, write := io.Pipe()
	defer read.Close()
	asked := make(chan struct{})
	release := make(chan struct{})
	tripped := make(chan error, 1)
	go func() {
		defer write.Close()
		for _, line := range []string{initialized, created, toolUpdate("ses_test", "tool-1", "execute", "pending"), askKind("tool-1", "execute")} {
			if _, err := io.WriteString(write, line+"\n"); err != nil {
				return
			}
		}
		<-asked
		for _, line := range after {
			if _, err := io.WriteString(write, line+"\n"); err != nil {
				return
			}
		}
		select {
		case <-release:
		case <-time.After(10 * time.Second):
		}
	}()
	var out bytes.Buffer
	var mu sync.Mutex
	var allowErr error
	_, err := Run(read, &safeWriter{mu: &mu, w: &out}, Turn{Enforce: true}, Handler{
		Allow: func(ToolCall) bool {
			close(asked)
			select {
			case failure := <-tripped:
				allowErr = failure
			case <-time.After(5 * time.Second):
				allowErr = errors.New("the question was still waiting and nothing had stopped the turn")
			}
			close(release)
			return true
		},
		Tripped: func(err error) { tripped <- err },
	})
	mu.Lock()
	defer mu.Unlock()
	return waitingRun{err: err, whileWaiting: allowErr, out: out.String()}
}

type safeWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (s *safeWriter) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(b)
}

func TestRunStopsAtOnceWhenAToolCompletesWhileTheOwnerIsStillBeingAsked(t *testing.T) {
	for name, after := range map[string][]string{
		"the call being asked about": {toolUpdate("ses_test", "tool-1", "execute", "completed")},
		"another call":               {toolUpdate("ses_test", "tool-2", "edit", "completed")},
	} {
		t.Run(name, func(t *testing.T) {
			run := runWhileAQuestionWaits(t, after)
			if !errors.Is(run.whileWaiting, ErrApprovalBypass) {
				t.Fatalf("while the question waited: %v", run.whileWaiting)
			}
			if !errors.Is(run.err, ErrApprovalBypass) {
				t.Fatalf("err = %v", run.err)
			}
			if strings.Contains(run.out, `"selected"`) {
				t.Fatalf("an approval was sent after the tool had completed: %s", run.out)
			}
		})
	}
}

func TestRunStopsWhenTheStreamFloodsWhileTheOwnerIsStillBeingAsked(t *testing.T) {
	run := runWhileAQuestionWaits(t, []string{strings.Repeat("\n", maxQueued/queueEntryCost+10)})
	if !errors.Is(run.whileWaiting, errTooManyUpdates) || !errors.Is(run.err, errTooManyUpdates) {
		t.Fatalf("while the question waited: %v, run: %v", run.whileWaiting, run.err)
	}
}

func TestRunFailsClosedWhenItCannotTrackEveryToolCall(t *testing.T) {
	long := strings.Repeat("x", maxToolIDLen+1)
	lines := []string{initialized, created, toolUpdate("ses_test", long, "read", "pending"), prompted}
	if _, err := Run(strings.NewReader(strings.Join(lines, "\n")), io.Discard, Turn{Enforce: true}, Handler{}); !errors.Is(err, errTooManyTools) {
		t.Fatalf("long id: %v", err)
	}
	lines = []string{initialized, created}
	for i := range maxToolIDs + 1 {
		lines = append(lines, toolUpdate("ses_test", "tool-"+strconv.Itoa(i), "read", "pending"))
	}
	lines = append(lines, prompted)
	if _, err := Run(strings.NewReader(strings.Join(lines, "\n")), io.Discard, Turn{Enforce: true}, Handler{}); !errors.Is(err, errTooManyTools) {
		t.Fatalf("too many ids: %v", err)
	}
}

func TestRunFailsClosedWhenAPermissionRequestsNamesACallItCannotTrack(t *testing.T) {
	long := strings.Repeat("x", maxToolIDLen+1)
	lines := []string{initialized, created, askFor(long), prompted}
	if _, err := Run(strings.NewReader(strings.Join(lines, "\n")), io.Discard, Turn{Enforce: true}, Handler{}); !errors.Is(err, errTooManyTools) {
		t.Fatalf("long id: %v", err)
	}
	lines = []string{initialized, created}
	for i := range maxToolIDs + 1 {
		lines = append(lines, askFor("ask-"+strconv.Itoa(i)))
	}
	lines = append(lines, prompted)
	if _, err := Run(strings.NewReader(strings.Join(lines, "\n")), io.Discard, Turn{Enforce: true}, Handler{}); !errors.Is(err, errTooManyTools) {
		t.Fatalf("too many ids: %v", err)
	}
}

func TestRunDoesNotLetAnEarlierAllowCoverALaterDeniedCheck(t *testing.T) {
	for name, verdicts := range map[string][2]bool{"denied first": {false, true}, "denied second": {true, false}} {
		t.Run(name, func(t *testing.T) {
			answersGiven := 0
			lines := []string{initialized, created, toolUpdate("ses_test", "tool-1", "execute", "pending"), permission, strings.Replace(permission, `"id":"approval"`, `"id":"second"`, 1), toolUpdate("ses_test", "tool-1", "execute", "completed"), prompted}
			_, err := runScripted(t, lines, Turn{Enforce: true}, Handler{Allow: func(ToolCall) bool {
				answersGiven++
				return verdicts[answersGiven-1]
			}})
			if !errors.Is(err, ErrApprovalBypass) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestRunStopsAtOnceWhenAnEarlierApprovalMeetsASecondQuestionStillWaiting(t *testing.T) {
	read, write := io.Pipe()
	defer read.Close()
	first := make(chan struct{})
	secondAsked := make(chan struct{})
	release := make(chan struct{})
	tripped := make(chan error, 1)
	second := strings.Replace(askKind("tool-1", "execute"), `"id":"approval"`, `"id":"second"`, 1)
	go func() {
		defer write.Close()
		for _, line := range []string{initialized, created, toolUpdate("ses_test", "tool-1", "execute", "pending"), askKind("tool-1", "execute")} {
			if _, err := io.WriteString(write, line+"\n"); err != nil {
				return
			}
		}
		<-first
		if _, err := io.WriteString(write, second+"\n"); err != nil {
			return
		}
		<-secondAsked
		if _, err := io.WriteString(write, toolUpdate("ses_test", "tool-1", "execute", "completed")+"\n"); err != nil {
			return
		}
		<-release
	}()
	var out bytes.Buffer
	var mu sync.Mutex
	var whileWaiting error
	calls := 0
	_, err := Run(read, &safeWriter{mu: &mu, w: &out}, Turn{Enforce: true}, Handler{
		Allow: func(ToolCall) bool {
			calls++
			if calls == 1 {
				close(first)
				return true
			}
			close(secondAsked)
			select {
			case failure := <-tripped:
				whileWaiting = failure
			case <-time.After(5 * time.Second):
				whileWaiting = errors.New("the second question was still waiting and nothing had stopped the turn")
			}
			close(release)
			return true
		},
		Tripped: func(err error) { tripped <- err },
	})
	mu.Lock()
	defer mu.Unlock()
	if !errors.Is(whileWaiting, ErrApprovalBypass) || !errors.Is(err, ErrApprovalBypass) {
		t.Fatalf("while the second question waited: %v, run: %v", whileWaiting, err)
	}
	if got := strings.Count(out.String(), `"selected"`); got != 1 {
		t.Fatalf("%d approvals were sent: %s", got, out.String())
	}
}

type heldReply struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	replying chan struct{}
	release  chan struct{}
	once     sync.Once
}

func (h *heldReply) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte(`"outcome":`)) {
		h.once.Do(func() { close(h.replying) })
		<-h.release
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.buf.Write(b)
}

func TestRunDoesNotCountAnAnswerAsGivenBeforeItsReplyHasBeenWritten(t *testing.T) {
	read, write := io.Pipe()
	defer read.Close()
	out := &heldReply{replying: make(chan struct{}), release: make(chan struct{})}
	tripped := make(chan error, 1)
	observed := make(chan error, 1)
	go func() {
		defer write.Close()
		for _, line := range []string{initialized, created, toolUpdate("ses_test", "tool-1", "execute", "pending"), askKind("tool-1", "execute")} {
			if _, err := io.WriteString(write, line+"\n"); err != nil {
				return
			}
		}
		<-out.replying
		if _, err := io.WriteString(write, toolUpdate("ses_test", "tool-1", "execute", "completed")+"\n"); err != nil {
			return
		}
		select {
		case failure := <-tripped:
			observed <- failure
		case <-time.After(5 * time.Second):
			observed <- errors.New("the reply was still being written and nothing had stopped the turn")
		}
		close(out.release)
	}()
	_, err := Run(read, out, Turn{Enforce: true}, Handler{
		Allow:   func(ToolCall) bool { return true },
		Tripped: func(err error) { tripped <- err },
	})
	if failure := <-observed; !errors.Is(failure, ErrApprovalBypass) {
		t.Fatalf("while the reply was held: %v", failure)
	}
	if !errors.Is(err, ErrApprovalBypass) {
		t.Fatalf("err = %v", err)
	}
}

func heldTextNotification(size int) []byte {
	return []byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_test","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"` + strings.Repeat("a", size) + `"}}}}`)
}

func TestUpdatesHeldBeforeTheSessionIsBoundStayWithinTheQueuesBudget(t *testing.T) {
	t.Run("text notifications keep nothing", func(t *testing.T) {
		w := newWatch(true)
		for range 20 {
			if err := w.observe(heldTextNotification(1 << 20)); err != nil {
				t.Fatal(err)
			}
		}
		if w.budget.used != 0 {
			t.Fatalf("%d bytes kept for text notifications", w.budget.used)
		}
	})
	t.Run("tool updates stop at the budget and release it at bind", func(t *testing.T) {
		w := newWatch(true)
		var err error
		n := 0
		for ; err == nil && n < 2*maxQueued/queueEntryCost; n++ {
			err = w.observe([]byte(toolUpdate("ses_test", "tool-"+strconv.Itoa(n), "read", "pending")))
		}
		if !errors.Is(err, errTooManyUpdates) || w.budget.used > maxQueued {
			t.Fatalf("after %d updates: err = %v, kept = %d", n, err, w.budget.used)
		}
		w = newWatch(true)
		if err := w.observe([]byte(toolUpdate("ses_test", "tool-1", "read", "pending"))); err != nil || w.budget.used == 0 {
			t.Fatalf("err = %v, kept = %d", err, w.budget.used)
		}
		if err := w.bind("ses_test"); err != nil || w.budget.used != 0 {
			t.Fatalf("after bind: err = %v, kept = %d", err, w.budget.used)
		}
	})
	t.Run("they and the queued lines share one budget", func(t *testing.T) {
		w := newWatch(true)
		if err := w.observe([]byte(toolUpdate("ses_test", "tool-1", "read", "pending"))); err != nil {
			t.Fatal(err)
		}
		if !w.budget.take(maxQueued - w.budget.used - 1) {
			t.Fatal("the budget could not be filled")
		}
		f := newFeed(strings.NewReader("{}\n"), w, nil)
		if in := f.pop(); !errors.Is(in.err, errTooManyUpdates) {
			t.Fatalf("a line was queued past the shared budget: %+v", in)
		}
	})
}

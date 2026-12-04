//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

type returningLink struct {
	*fakeLink
	mu    sync.Mutex
	away  bool
	calls int
	back  func()
}

func (l *returningLink) goAway() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.away, l.calls = true, 0
}

func (l *returningLink) Remote(user, node int64) (*cliworker.Remote, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.away {
		l.calls++
		if l.calls == 1 {
			return nil, ErrNodeOffline
		}
		l.away = false
		l.back()
	}
	return l.fakeLink.Remote(user, node)
}

func TestAPageThatComesAfterTheWaitBudgetIsDiscarded(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{SleepMS: 1500})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	c := e.clock()
	link := &returningLink{fakeLink: e.link(), back: func() { c.advance(nodeWaitBudget + time.Minute) }}
	e.svc.SetNodes(link)
	e.svc.poll = 5 * time.Millisecond
	away := false
	e.svc.afterNodePage = func(bool) {
		if !away {
			away = true
			link.goAway()
		}
	}
	events := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if d := lastEvent(events); d.Type != cliworker.EventDone || d.Status != cliworker.StatusFailed || d.Text != backText {
		t.Fatalf("a computer that came back after the budget: done = %+v", d)
	}
	if e.endKind(id) != "revoked" {
		t.Fatalf("row = %q", e.endKind(id))
	}
}

func TestAStalledReadEndsAtTheDeadline(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openAt(e.owner.id, conv, n.id, r, id, "boot1", 2*time.Minute)
	skew := 2*time.Minute - 1500*time.Millisecond
	e.svc.clock = func() time.Time { return time.Now().Add(skew) }
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, req *http.Request) bool {
		if strings.HasSuffix(req.URL.Path, "/events") {
			<-req.Context().Done()
			return true
		}
		return false
	}
	n.mu.Unlock()
	e.svc.poll = 5 * time.Millisecond
	began := time.Now()
	_, events := e.replay(conv, id)
	if took := time.Since(began); took > 8*time.Second {
		t.Fatalf("a read that stalled held the stream for %s past a 1.5 s deadline", took)
	}
	if d := lastEvent(events); d.Type != cliworker.EventDone || e.endKind(id) != "expired" {
		t.Fatalf("done = %+v, row = %q", d, e.endKind(id))
	}
}

func TestTheInterruptionNoteSurvivesAPromptAtTheLimit(t *testing.T) {
	e, n, _, conv, id := lostSetup(t)
	body := turnBody{Turn: strings.TrimPrefix(id, fmt.Sprintf("c%d-", conv)), CLI: "claude", Model: "default", Prompt: strings.Repeat("x", maxPromptBytes)}
	e.postWith(context.Background(), conv, "/cli/turn", body)
	e.postWith(context.Background(), conv, "/cli/turn", body)
	starts := n.starts()
	if len(starts) != 1 {
		t.Fatalf("starts = %d", len(starts))
	}
	var spec cliworker.NodeTurnSpec
	if err := json.Unmarshal(starts[0].body, &spec); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(spec.Prompt, interruptedNote) {
		t.Fatalf("the replacement's prompt lost the warning: it starts %q", spec.Prompt[:80])
	}
	if len(spec.Prompt) > maxPromptBytes {
		t.Fatalf("prompt is %d bytes", len(spec.Prompt))
	}
}

func TestAReplacementsWireIdIsNeverAnOrdinaryTurnsId(t *testing.T) {
	valid := regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	first := nodeRow{turnID: "c1-t1", execution: "c1-t1", attempt: 1}
	second := nodeRow{turnID: "c1-t1", execution: "c1-t1~r2", attempt: 2}
	other := nodeRow{turnID: "c1-t1-r2", execution: "c1-t1-r2", attempt: 1}
	if second.wire() == other.wire() || second.wire() == first.wire() || !valid.MatchString(second.wire()) {
		t.Fatalf("wire ids: replacement %q, ordinary %q and %q", second.wire(), other.wire(), first.wire())
	}
	longest := nodeRow{turnID: "c" + strings.Repeat("9", 19) + "-" + strings.Repeat("a", 40), attempt: 2}
	if !valid.MatchString(longest.wire()) {
		t.Fatalf("the longest replacement id %q is refused by the computer", longest.wire())
	}
}

func TestAReplacementIsNotMistakenForAnOrdinaryTurnOfTheSameName(t *testing.T) {
	e, n, _, conv, id := lostSetup(t)
	ordinary := e.turn(conv, turnBody{Turn: "t1-r2", CLI: "claude", Model: "default", Prompt: "other"})
	if d := lastEvent(ordinary); d.Status != cliworker.StatusOK {
		t.Fatalf("ordinary turn = %+v", d)
	}
	e.replay(conv, id)
	_, events := e.replay(conv, id)
	if d := lastEvent(events); d.Type != cliworker.EventDone || d.Status != cliworker.StatusOK {
		t.Fatalf("the replacement = %+v", d)
	}
	if got := e.endKind(id + "~r2"); got != "done" {
		t.Fatalf("replacement row = %q", got)
	}
	if len(n.starts()) != 2 {
		t.Fatalf("starts = %d", len(n.starts()))
	}
}

func (e *turnEnv) skewedClock() *atomic.Int64 {
	var offset atomic.Int64
	e.svc.clock = func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }
	return &offset
}

func TestAnOfflinePollDoesNotCrossTheDeadline(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openAt(e.owner.id, conv, n.id, r, id, "boot1", 2*time.Minute)
	e.skewedClock().Store(int64(2*time.Minute - 250*time.Millisecond))
	e.svc.SetNodes(&offlineLink{fakeNodes: fakeNodes{}})
	e.svc.poll = time.Second
	began := time.Now()
	_, events := e.replay(conv, id)
	if took := time.Since(began); took > 800*time.Millisecond {
		t.Fatalf("the stream stayed open %s with 250 ms left of the deadline", took)
	}
	if d := lastEvent(events); d.Type != cliworker.EventDone || e.endKind(id) != "expired" {
		t.Fatalf("done = %+v, row = %q", d, e.endKind(id))
	}
}

func TestAReadThatStallsEndsAtTheOutageBudget(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openAt(e.owner.id, conv, n.id, r, id, "boot1", 30*time.Minute)
	offset := e.skewedClock()
	link := &returningLink{fakeLink: e.link(), back: func() { offset.Store(int64(nodeWaitBudget - 1500*time.Millisecond)) }}
	e.svc.SetNodes(link)
	link.goAway()
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, req *http.Request) bool {
		if strings.HasSuffix(req.URL.Path, "/events") {
			<-req.Context().Done()
			return true
		}
		return false
	}
	n.mu.Unlock()
	e.svc.poll = 5 * time.Millisecond
	began := time.Now()
	_, events := e.replay(conv, id)
	if took := time.Since(began); took > 8*time.Second {
		t.Fatalf("a read that stalled held the stream for %s with 1.5 s of the outage budget left", took)
	}
	if d := lastEvent(events); d.Type != cliworker.EventDone || e.endKind(id) != "revoked" {
		t.Fatalf("done = %+v, row = %q", d, e.endKind(id))
	}
}

func TestAHealthReplyAfterTheOutageBudgetDoesNotAllowAReplacement(t *testing.T) {
	e, n, _, conv, id := lostSetup(t)
	offset := e.skewedClock()
	link := &returningLink{fakeLink: e.link(), back: func() { offset.Store(int64(nodeWaitBudget - time.Second)) }}
	e.svc.SetNodes(link)
	link.goAway()
	n.mu.Lock()
	n.healthed = func() { offset.Add(int64(2 * time.Second)) }
	n.mu.Unlock()
	e.replay(conv, id)
	if got := e.endKind(id); got != "revoked" {
		t.Fatalf("a restart found after the outage budget ended the row as %q", got)
	}
	n.mu.Lock()
	n.healthed = nil
	n.mu.Unlock()
	e.replay(conv, id)
	if len(n.starts()) != 0 {
		t.Fatalf("a turn whose outage budget ran out was replaced: %d starts", len(n.starts()))
	}
}

package conversations

import (
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/usageprices"
)

func (e *env) limitTurns(limit int) *instancelimits.Counter {
	e.t.Helper()
	turns := instancelimits.NewCounter(instancelimits.Turns)
	turns.SetLimit(limit)
	e.svc.SetBudgets(budgets.LimitTurns(budgets.New(e.db, usageprices.New(e.db)), turns))
	return turns
}

func (e *env) settled(turns *instancelimits.Counter) {
	e.t.Helper()
	for i := 0; i < 300 && turns.Held() != 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if n := turns.Held(); n != 0 {
		e.t.Fatalf("%d turn slots still held after the turns settled", n)
	}
}

func TestASendOverTheInstanceTurnLimitIsRefusedWithItsCodeAndNothingReachesTheAgent(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	provider := e.fundedProvider(ws)
	e.useModel(c.agentIDForTest(t, e), agentrt.ModelRef{Provider: provider, ModelID: "m1"})
	turns := e.limitTurns(1)
	running, err := turns.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	send := path(ws, fmt.Sprintf("/%d/messages", c.ID))
	before := e.submitted()

	body := decode[map[string]any](t, owner.expect(http.StatusTooManyRequests, http.MethodPost, send, map[string]any{"content": "hello"}))
	params, _ := body["params"].(map[string]any)
	if body["code"] != string(apierr.CodeInstanceTurnsBusy) || params["max"] != float64(1) {
		t.Fatalf("body = %v", body)
	}
	if e.submitted() != before {
		t.Fatal("a message was sent over the instance limit")
	}

	running()
	owner.expect(http.StatusAccepted, http.MethodPost, send, map[string]any{"content": "hello"})
	e.settled(turns)
}

func TestLoweringTheInstanceTurnLimitKeepsRunningTurnsAndRefusesTheNext(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	provider := e.fundedProvider(ws)
	e.useModel(c.agentIDForTest(t, e), agentrt.ModelRef{Provider: provider, ModelID: "m1"})
	turns := e.limitTurns(0)
	var running []func()
	for range 3 {
		release, err := turns.Acquire()
		if err != nil {
			t.Fatal(err)
		}
		running = append(running, release)
	}
	turns.SetLimit(2)
	if turns.Held() != 3 {
		t.Fatalf("lowering the limit changed the running turns: %d", turns.Held())
	}
	owner.expect(http.StatusTooManyRequests, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})
	for _, release := range running {
		release()
	}
}

func TestTheInstanceTurnLimitHoldsUnderParallelSends(t *testing.T) {
	e := newEnv(t, false)
	e.svc.admitLimit = 30 * time.Second
	owner, ws := e.setup()
	provider := e.fundedProvider(ws)
	turns := e.limitTurns(3)
	hold, err := turns.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	var sends []string
	for range 12 {
		c := owner.create(ws, nil)
		e.useModel(c.agentIDForTest(t, e), agentrt.ModelRef{Provider: provider, ModelID: "m1"})
		sends = append(sends, path(ws, fmt.Sprintf("/%d/messages", c.ID)))
	}
	finish := make(chan struct{})
	e.rt.mu.Lock()
	e.rt.settle = finish
	e.rt.mu.Unlock()
	var accepted, refused atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, send := range sends {
		wg.Go(func() {
			<-start
			rec := owner.do(http.MethodPost, send, map[string]any{"content": "hello"})
			switch rec.Code {
			case http.StatusAccepted:
				accepted.Add(1)
			case http.StatusTooManyRequests:
				refused.Add(1)
			default:
				t.Errorf("status %d: %s", rec.Code, rec.Body)
			}
		})
	}
	close(start)
	wg.Wait()
	if accepted.Load() != 2 || refused.Load() != 10 {
		t.Fatalf("accepted %d and refused %d, want 2 and 10 beside 1 running turn under a limit of 3", accepted.Load(), refused.Load())
	}
	if turns.Held() != 3 {
		t.Fatalf("held = %d, want 3", turns.Held())
	}
	close(finish)
	hold()
	e.settled(turns)
}

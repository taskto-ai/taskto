//go:build unix

package cliaccounts

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestAComputersApprovedCallRunsOnAPoolOfOneConnection(t *testing.T) {
	c := newComputerTools(t)
	dbtest.OnOneConnection(t, c.db, func() {
		admit := c.admit(c.token, c.n.id)
		call := c.writeCall("one.md")
		id := c.allowed(admit, call)
		if !c.runWith(admit, call, id) {
			t.Error("the allowed call did not run")
		}
		if got := c.state(id); got != "used" {
			t.Errorf("the approval is %q", got)
		}
	})
}

func (e *turnEnv) labelledWhileItMovesToTheServer() *httptest.ResponseRecorder {
	e.t.Helper()
	unlock := e.svc.lockAccount(watchKey{e.owner.id, ref{cli: cliworker.Claude}})
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- e.owner.patch("claude", map[string]any{"label": "Work"}) }()
	time.Sleep(200 * time.Millisecond)
	if _, err := e.db.Exec(`UPDATE cli_accounts SET node_id = NULL WHERE user_id = ?`, e.owner.id); err != nil {
		e.t.Error(err)
	}
	unlock()
	return <-done
}

func TestAnUpdateOfAnAccountThatJustMovedToTheServerAsksTheServersRuleOnAPoolOfOneConnection(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.onComputer("claude", 1)
	e.svc.mode = Local
	dbtest.OnOneConnection(t, e.db, func() {
		rec := e.labelledWhileItMovesToTheServer()
		if got := errorCode(t, rec); rec.Code != http.StatusConflict || got != string(apierr.CodeCLIWorkersNoBoundary) {
			t.Errorf("answer = %d %s", rec.Code, rec.Body)
		}
	})
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.label != "" || got.node != 0 {
		t.Fatalf("a refused update left %+v", got)
	}
}

func TestAnUpdateAsksTheWorkerForItsCLIsWithNoTransactionOpen(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.onComputer("claude", 1)
	h := e.hooked()
	h.onCheck = func() {
		if n := e.db.Stats().InUse; n != 0 {
			t.Errorf("%d connections are held while the worker is asked", n)
		}
	}
	dbtest.OnOneConnection(t, e.db, func() {
		if rec := e.labelledWhileItMovesToTheServer(); rec.Code != http.StatusOK {
			t.Errorf("answer = %d %s", rec.Code, rec.Body)
		}
	})
	if h.checked.Load() == 0 {
		t.Fatal("the worker was not asked, so the account did not move in time")
	}
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.label != "Work" || got.node != 0 {
		t.Fatalf("the account is %+v", got)
	}
}

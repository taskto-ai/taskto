package conversations

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/budgets"
)

func expectNotReady(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	body := decode[struct {
		Code apierr.Code `json:"code"`
	}](t, rec)
	if rec.Code != http.StatusServiceUnavailable || body.Code != apierr.CodeAgentNotReady || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("answered %d %s, want 503 agent_not_ready with Retry-After", rec.Code, rec.Body.String())
	}
}

func TestASendWhoseAdmissionRunsOutBeforeItIsSentIsNotReadyNotInternal(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.svc.capability = func(int64, int64) string { return "taskto-capability" }
	e.svc.skillIndex = func(ctx context.Context, _, _, _ int64) string {
		<-ctx.Done()
		return ""
	}
	expectNotReady(t, owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"}))
	if n := e.submitted(); n != 0 {
		t.Fatalf("%d messages were sent by a refused send", n)
	}
}

type lateGate struct{}

func (lateGate) Reserve(ctx context.Context, _ budgets.Turn) (*budgets.Reservation, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestASendWhoseReservationOutlastsItsAdmissionIsNotReadyNotInternal(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	id := e.fundedSend(owner, ws)
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", id)), map[string]any{"content": "first"})
	e.svc.background.Wait()
	sent := e.submitted()

	e.svc.SetBudgets(lateGate{})
	expectNotReady(t, owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", id)), map[string]any{"content": "second"}))
	if n := e.submitted(); n != sent {
		t.Fatalf("%d messages were sent by a refused send", n-sent)
	}
}

func TestAnExpiredAdmissionNeverHidesAnotherFailure(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	live, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	rec := httptest.NewRecorder()
	admissionError(live, rec, r, &agentrt.StatusError{Code: http.StatusTeapot})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("a failure inside the admission answered %d, want 500", rec.Code)
	}
}

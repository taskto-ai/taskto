package conversations

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/instancelimits"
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
	e.admitsBriefly()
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

type lateGate struct{ refusal error }

func (g lateGate) Reserve(ctx context.Context, _ budgets.Turn) (*budgets.Reservation, error) {
	return nil, afterAdmission(ctx, g.refusal)
}

type lateSelection struct {
	testSelection
	refusal error
}

func (l lateSelection) AdmitTurn(ctx context.Context, _ Principal, _, _, _ string) error {
	return afterAdmission(ctx, l.refusal)
}

func afterAdmission(ctx context.Context, refusal error) error {
	<-ctx.Done()
	if refusal != nil {
		return refusal
	}
	return ctx.Err()
}

type admissionStep struct {
	name    string
	attempt func(t *testing.T, refusal error) *httptest.ResponseRecorder
}

func admissionSteps() []admissionStep {
	return []admissionStep{
		{"a send's model check", func(t *testing.T, refusal error) *httptest.ResponseRecorder {
			e := newEnv(t, false)
			e.admitsBriefly()
			e.admitsBriefly()
			owner, ws := e.setup()
			c := owner.create(ws, nil)
			e.svc.SetAccountSelector(lateSelection{testSelection{owner.id}, refusal})
			return e.refusedLate(owner, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})
		}},
		{"a send's reservation", func(t *testing.T, refusal error) *httptest.ResponseRecorder {
			e := newEnv(t, false)
			e.admitsBriefly()
			e.admitsBriefly()
			owner, ws := e.setup()
			id := e.fundedSend(owner, ws)
			e.svc.SetBudgets(lateGate{refusal})
			return e.refusedLate(owner, path(ws, fmt.Sprintf("/%d/messages", id)), map[string]any{"content": "hello"})
		}},
		{"a continue's reservation", func(t *testing.T, refusal error) *httptest.ResponseRecorder {
			e := newEnv(t, false)
			e.admitsBriefly()
			e.admitsBriefly()
			owner, ws := e.setup()
			c := owner.create(ws, nil)
			e.svc.SetBudgets(lateGate{refusal})
			return e.refusedLate(owner, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7))
		}},
	}
}

func (e *env) refusedLate(owner *client, url string, body map[string]any) *httptest.ResponseRecorder {
	e.t.Helper()
	rec := owner.do(http.MethodPost, url, body)
	if n := e.submitted() + len(e.continues()); n != 0 {
		e.t.Fatalf("%d turns were started by a refused request", n)
	}
	return rec
}

func TestAnAdmissionStepThatOutlastsTheAdmissionIsNotReadyNotInternal(t *testing.T) {
	for _, step := range admissionSteps() {
		t.Run(step.name, func(t *testing.T) {
			expectNotReady(t, step.attempt(t, nil))
		})
	}
}

func TestADefiniteRefusalIsAnsweredAsItselfAfterTheAdmissionRanOut(t *testing.T) {
	refusals := []struct {
		name   string
		err    error
		status int
		check  func(t *testing.T, body map[string]any)
	}{
		{"the spending cap", &budgets.ExceededError{Cap: "1", Currency: "USD", Resets: "2026-02-01"}, http.StatusForbidden, wantBudgetExceeded},
		{"the policy", &agentpolicy.DeniedError{Reason: agentpolicy.ReasonModel}, http.StatusForbidden, func(t *testing.T, body map[string]any) {
			wantDenied(t, body, string(agentpolicy.ReasonModel))
		}},
		{"the turn limit", &instancelimits.FullError{Resource: instancelimits.Turns, Limit: 3}, http.StatusTooManyRequests, wantCode(apierr.CodeInstanceTurnsBusy)},
		{"an unknown model", ErrModelUnknown, http.StatusBadRequest, wantCode(apierr.CodeModelUnknown)},
	}
	for _, step := range admissionSteps() {
		for _, refusal := range refusals {
			t.Run(step.name+", "+refusal.name, func(t *testing.T) {
				rec := step.attempt(t, refusal.err)
				if rec.Code != refusal.status {
					t.Fatalf("answered %d %s, want %d", rec.Code, rec.Body.String(), refusal.status)
				}
				refusal.check(t, decode[map[string]any](t, rec))
			})
		}
	}
}

func wantCode(code apierr.Code) func(*testing.T, map[string]any) {
	return func(t *testing.T, body map[string]any) {
		t.Helper()
		if body["code"] != string(code) {
			t.Fatalf("body = %v, want %s", body, code)
		}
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

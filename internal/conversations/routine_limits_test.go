package conversations

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
)

func TestProviderLimitsExcludeBillingAndUnrelatedErrors(t *testing.T) {
	for text, want := range map[string]bool{
		"rate limit reached": true, "HTTP 429": true, "Usage limit reached": true,
		"HTTP 402: insufficient credit": false, "billing account unavailable": false,
		"401 invalid API key": false, "context length exceeded": false, "quota billing": false,
		"HTTP 500: rate limit backend down": false,
	} {
		if got := providerLimit(text); got != want {
			t.Errorf("providerLimit(%q)=%v", text, got)
		}
	}
}

func TestRefusedSendKeepsRoutineWait(t *testing.T) {
	a := newAttemptEnv(t)
	start, err := a.svc.Start(t.Context(), Start{Workspace: a.ws, User: a.owner.id, Prompt: "Check", Origin: Origin{Kind: "routine", Key: "routine-run:1", RoutineID: 1}})
	if err != nil {
		t.Fatal(err)
	}
	id := start.Conversation.ID
	url := path(a.ws, fmt.Sprintf("/%d/messages", id))
	for _, refused := range []bool{true, false} {
		status := http.StatusAccepted
		a.rt.mu.Lock()
		a.rt.submitErr = nil
		if refused {
			status = http.StatusConflict
			a.rt.submitErr = &agentrt.StatusError{Code: status, Reason: "busy"}
		}
		a.rt.mu.Unlock()
		a.owner.expect(status, http.MethodPost, url, map[string]any{"content": "new direction"})
		var interrupted bool
		err := a.db.QueryRow("SELECT routine_interrupted FROM conversations WHERE id=?", id).Scan(&interrupted)
		if err != nil || interrupted == refused {
			t.Fatalf("refused=%t interrupted=%t err=%v", refused, interrupted, err)
		}
	}
}

func TestBusyRefusalKeepsARoutineWaitOnlyBelowTheCap(t *testing.T) {
	a := newAttemptEnv(t)
	tx := func(q string, args ...any) {
		t.Helper()
		if _, err := a.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	tx(`INSERT INTO routines(workspace_id,owner_id,title,prompt,calendar,notify) VALUES(?,?,'r','p','{}','always')`, a.ws, a.owner.id)
	for _, tc := range []struct {
		name    string
		count   int
		waiting string
		attempt string
		want    bool
		wantRun string
		wantN   int
	}{
		{"below the cap", 2, "attempt", "attempt", true, "scheduled", 3},
		{"at the cap", MaxLimitWaits, "attempt", "attempt", false, "attempt", MaxLimitWaits},
		{"another attempt", 2, "other", "attempt", false, "other", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx(`DELETE FROM routine_runs`)
			tx(`INSERT INTO routine_runs(routine_id,occurrence,state,wait_count,waiting) VALUES((SELECT id FROM routines),?,'running',?,?)`, tc.name, tc.count, tc.waiting)
			var run int64
			if err := a.db.QueryRow(`SELECT id FROM routine_runs`).Scan(&run); err != nil {
				t.Fatal(err)
			}
			dbtx, err := a.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = dbtx.Rollback() }()
			got, err := a.svc.rewaitRoutine(t.Context(), dbtx, LimitWait{Run: run, Count: tc.count}, tc.attempt)
			if err != nil || got != tc.want {
				t.Fatalf("again=%v err=%v", got, err)
			}
			var waiting string
			var n int
			if err := dbtx.QueryRow(`SELECT waiting,wait_count FROM routine_runs WHERE id=?`, run).Scan(&waiting, &n); err != nil || waiting != tc.wantRun || n != tc.wantN {
				t.Fatalf("waiting=%q count=%d err=%v", waiting, n, err)
			}
		})
	}
}

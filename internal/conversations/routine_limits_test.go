package conversations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/providers"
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

type routineWait struct {
	*attemptEnv
	w        LimitWait
	id       int64
	agent    int64
	run      int64
	provider string
}

func newRoutineWait(t *testing.T) *routineWait {
	t.Helper()
	a := newAttemptEnv(t)
	r := &routineWait{attemptEnv: a, provider: fmt.Sprintf("ws%d-main", a.ws)}
	a.exec(`INSERT INTO cli_switching(user_id,wait_for_limit) VALUES(?,1)`, a.owner.id)
	a.exec(`INSERT INTO provider_accounts(workspace_id,name,display_name,kind,base_url,api_key,models) VALUES(?,'main','Main','openai-compatible','https://models.example.com/v1',x'0102030405060708','[]')`, a.ws)
	a.exec(`INSERT INTO routines(workspace_id,owner_id,title,prompt,calendar,notify) VALUES(?,?,'r','p','{}','always')`, a.ws, a.owner.id)
	routine := int64(a.countRows(`SELECT id FROM routines`))
	a.exec(`INSERT INTO routine_runs(routine_id,occurrence,state) VALUES(?,'o','running')`, routine)
	r.run = int64(a.countRows(`SELECT id FROM routine_runs`))
	start, err := a.svc.Start(t.Context(), Start{Workspace: a.ws, User: a.owner.id, Prompt: "Check", Origin: Origin{Kind: "routine", Key: fmt.Sprintf("routine-run:%d", r.run), RoutineID: routine}})
	if err != nil {
		t.Fatal(err)
	}
	r.id, r.agent = start.Conversation.ID, start.Conversation.agentID
	a.exec(`UPDATE routine_runs SET conversation_id=?,submission_id=? WHERE id=?`, r.id, start.Submission, r.run)
	a.rt.mu.Lock()
	a.rt.models[r.agent] = agentrt.ModelRef{Provider: r.provider, ModelID: "m1"}
	a.rt.rawEntries[r.agent] = []json.RawMessage{json.RawMessage(`{"id":1,"kind":"pi.user","model":[{"role":"user","content":"hi"}]}`)}
	a.rt.mu.Unlock()
	a.runnable = []providers.Choice{{Provider: r.provider, Name: "Main", Scope: providers.ScopeWorkspace, Models: []providers.ModelChoice{{ID: "m1", Name: "M1"}}}}
	rt, err := a.svc.startRuntime(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	limit := a.svc.routineLimit(t.Context(), rt, Ref{Workspace: a.ws, User: a.owner.id, Conversation: r.id}, r.agent, start.Submission, json.RawMessage(`"rate limit reached"`))
	if limit == nil {
		t.Fatal("the failed run was not eligible to wait")
	}
	r.w = *limit
	return r
}

func (r *routineWait) arm() {
	r.t.Helper()
	tx, err := r.db.Begin()
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := r.w.ScheduleRoutine(r.t.Context(), tx, r.sch, r.run, 0); err != nil {
		r.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		r.t.Fatal(err)
	}
}

func (r *routineWait) wake() {
	r.clock.advance(2 * time.Hour)
	r.sch.RunDue(r.t.Context())
}

func (r *routineWait) continues() int {
	r.rt.mu.Lock()
	defer r.rt.mu.Unlock()
	return r.rt.continueCalls
}

func TestRoutineWaitEndsWhenTheProviderCredentialChanges(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change string
		resume bool
	}{
		{"unchanged", `UPDATE provider_accounts SET display_name='Renamed'`, true},
		{"another key", `UPDATE provider_accounts SET api_key=x'0807060504030201'`, false},
		{"another endpoint", `UPDATE provider_accounts SET base_url='https://other.example.com/v1'`, false},
		{"recreated", `DELETE FROM provider_accounts; INSERT INTO provider_accounts(workspace_id,name,display_name,kind,base_url,api_key,models) VALUES(` + "%d" + `,'main','Main','openai-compatible','https://models.example.com/v1',x'0102030405060708','[]')`, false},
		{"removed", `DELETE FROM provider_accounts`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRoutineWait(t)
			r.arm()
			change := tc.change
			if tc.name == "recreated" {
				change = fmt.Sprintf(change, r.ws)
			}
			for _, q := range strings.Split(change, "; ") {
				r.exec(q)
			}
			r.wake()
			if got := r.continues() == 1; got != tc.resume {
				t.Fatalf("resumed=%v continues=%d", got, r.continues())
			}
			if n := r.countRows(`SELECT count(*) FROM continue_attempts WHERE conversation_id=?`, r.id); !tc.resume && n != 0 {
				t.Fatalf("an attempt was made on another credential: %d", n)
			}
		})
	}
}

func TestRoutineWaitRechecksItsClaimBeforeSendingAndWhenRefused(t *testing.T) {
	for _, tc := range []string{"interrupted", "claim lost"} {
		t.Run(tc+" before the send", func(t *testing.T) {
			r := newRoutineWait(t)
			r.arm()
			trigger := fmt.Sprintf(`UPDATE conversations SET routine_interrupted=1 WHERE id=%d`, r.id)
			if tc == "claim lost" {
				trigger = `DELETE FROM scheduled_jobs WHERE kind='conversation.limit'`
			}
			r.exec(`CREATE TRIGGER lose_before_send AFTER INSERT ON scheduled_jobs WHEN NEW.kind='conversation.continue' BEGIN ` + trigger + `; END`)
			r.wake()
			if r.continues() != 0 {
				t.Fatal("the continuation was sent after the claim was lost")
			}
		})
		t.Run(tc+" while refused", func(t *testing.T) {
			r := newRoutineWait(t)
			r.arm()
			r.rt.continueErr = &agentrt.StatusError{Code: http.StatusBadRequest, Message: "unknown model", Reason: "unknown_model"}
			r.rt.setOnContinue(func() {
				r.exec(`DELETE FROM scheduled_jobs WHERE kind='conversation.continue'`)
				if tc == "claim lost" {
					r.exec(`DELETE FROM scheduled_jobs WHERE kind='conversation.limit'`)
				} else {
					c := Conversation{ID: r.id, agentID: r.agent}
					c.Owner.ID = r.owner.id
					if err := r.svc.interruptRoutine(t.Context(), c); err != nil {
						t.Error(err)
					}
				}
			})
			r.wake()
			if n := r.countRows(`SELECT count(*) FROM continue_attempts WHERE conversation_id=? AND state='admitted'`, r.id); n != 0 {
				t.Fatal("the runtime admitted a refused continuation")
			}
			if got := r.countRows(`SELECT count(*) FROM continue_attempts WHERE conversation_id=? AND state='refused'`, r.id); got != 0 {
				t.Fatalf("a refusal was written after the claim was lost")
			}
		})
	}
}

func TestParticipantSendDoesNotInterruptTheOwnersRoutine(t *testing.T) {
	r := newRoutineWait(t)
	other := r.invite(r.owner, r.ws, "participant@example.com")
	r.owner.expect(http.StatusOK, http.MethodPut, path(r.ws, fmt.Sprintf("/%d/members/%d", r.id, other.id)), map[string]any{"role": "participant"})
	other.expect(http.StatusAccepted, http.MethodPost, path(r.ws, fmt.Sprintf("/%d/messages", r.id)), map[string]any{"content": "a thought"})
	var interrupted bool
	if err := r.db.QueryRow(`SELECT routine_interrupted FROM conversations WHERE id=?`, r.id).Scan(&interrupted); err != nil || interrupted {
		t.Fatalf("a participant's message interrupted the routine: interrupted=%v err=%v", interrupted, err)
	}
	r.exec(`DELETE FROM conversation_members WHERE conversation_id=?`, r.id)
	r.exec(`UPDATE conversations SET tools_held=0 WHERE id=?`, r.id)
	r.arm()
	r.owner.expect(http.StatusAccepted, http.MethodPost, path(r.ws, fmt.Sprintf("/%d/messages", r.id)), map[string]any{"content": "new direction"})
	if err := r.db.QueryRow(`SELECT routine_interrupted FROM conversations WHERE id=?`, r.id).Scan(&interrupted); err != nil || !interrupted || r.jobsOf(KindLimitWait) != 0 {
		t.Fatalf("the owner's own message left the wait: interrupted=%v jobs=%d err=%v", interrupted, r.jobsOf(KindLimitWait), err)
	}
}

func TestRefusedMentionSendLeavesTheRoutineWaitAbleToResume(t *testing.T) {
	r := newRoutineWait(t)
	r.runnable = append(r.runnable, providers.Choice{Provider: "backup", Name: "Backup", Scope: providers.ScopeInstance, Models: []providers.ModelChoice{{ID: "b-1", Name: "B one"}}})
	r.arm()
	r.rt.mu.Lock()
	r.rt.submitErr = &agentrt.StatusError{Code: http.StatusConflict, Reason: "busy"}
	before := r.rt.revs[r.agent]
	r.rt.mu.Unlock()
	r.owner.expect(http.StatusConflict, http.MethodPost, path(r.ws, fmt.Sprintf("/%d/messages", r.id)), mention("backup", "b-1", "try this"))
	r.rt.mu.Lock()
	r.rt.submitErr = nil
	after := r.rt.revs[r.agent]
	r.rt.mu.Unlock()
	if after == before {
		t.Fatal("the refused send did not move the model's revision")
	}
	if r.jobsOf(KindLimitWait) != 1 {
		t.Fatal("a refused send cancelled the wait")
	}
	r.wake()
	if r.continues() != 1 {
		t.Fatalf("the wait did not resume after a refused send: continues=%d", r.continues())
	}
}

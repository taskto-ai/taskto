package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/quota"
)

type fakeTurns struct {
	mu         sync.Mutex
	calls      []AgentTurn
	started    map[string]AgentTurnStarted
	failing    []error
	outcome    *AgentOutcome
	outcomeErr error
	stops      int
}

func newFakeTurns() *fakeTurns { return &fakeTurns{started: map[string]AgentTurnStarted{}} }

func (f *fakeTurns) StartAppTurn(_ context.Context, t AgentTurn) (AgentTurnStarted, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, t)
	if len(f.failing) > 0 {
		err := f.failing[0]
		f.failing = f.failing[1:]
		if err != nil {
			return AgentTurnStarted{}, err
		}
	}
	if s, ok := f.started[t.OriginKey]; ok {
		return s, nil
	}
	n := int64(len(f.started) + 1)
	s := AgentTurnStarted{Conversation: 100 + n, Submission: 200 + n}
	f.started[t.OriginKey] = s
	return s, nil
}

func (f *fakeTurns) OutcomeAppTurn(_ context.Context, _ AgentTurn, _, _ int64, _ time.Duration) (AgentOutcome, error) {
	if f.outcomeErr != nil {
		return AgentOutcome{}, f.outcomeErr
	}
	if f.outcome != nil {
		return *f.outcome, nil
	}
	return AgentOutcome{Settled: true, Status: "done", Reply: "summary"}, nil
}
func (f *fakeTurns) StopAppTurn(_ context.Context, _ AgentTurn, _ int64) error { f.stops++; return nil }

func (f *fakeTurns) called() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeTurns) conversations() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.started)
}

func (f *fakeTurns) failNext(errs ...error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failing = errs
}

type agentFX struct {
	*fx
	notes  App
	turns  *fakeTurns
	editor *user
}

func notesDefinition() Definition {
	comp := func(s string) json.RawMessage { return json.RawMessage(s) }
	return Definition{
		Components: []json.RawMessage{
			comp(`{"id":"root","component":"Column","children":["title","add"]}`),
			comp(`{"id":"title","component":"Text","text":"Notes"}`),
			comp(`{"id":"add-label","component":"Text","text":"Add"}`),
			comp(`{"id":"add","component":"Button","child":"add-label","action":{"event":{"name":"add_note","context":{"text":{"path":"/draft/text"}}}}}`),
		},
		Collection: Collection{Fields: []Field{
			{Name: "text", Type: TypeString, Required: true, MaxLength: 500},
			{Name: "summary", Type: TypeString, MaxLength: 500},
		}},
		Actions: map[string]Action{
			"add_note": {Kind: ActionInsert, Effects: []Effect{{Kind: EffectRunAgent, Prompt: "Summarize: {{text}}", ResultField: "summary"}}},
		},
	}
}

func newAgentFX(t *testing.T) *agentFX { return newAgentFXWith(t, notesDefinition()) }

func newAgentFXWith(t *testing.T, def Definition) *agentFX {
	t.Helper()
	f := newFX(t)
	a := &agentFX{fx: f, turns: newFakeTurns(), editor: f.mallory}
	f.e.addMember(f.owner, f.shared, a.editor, access.RoleEditor)
	rec := f.alice.do(http.MethodPost, appsPath(f.shared, ""), map[string]any{"name": "Notes", "definition": def})
	expect(t, rec, http.StatusCreated)
	a.notes = f.publish(f.alice, f.shared, decode[App](t, rec))
	f.e.s.SetAgentTurns(a.turns)
	return a
}

func (a *agentFX) settle() { a.later(agentPoll); a.work() }

func (a *agentFX) own(u *user) string { return mine(u, "own") }

func (a *agentFX) consent(u *user, provider, model string) {
	a.e.t.Helper()
	if _, err := a.e.db.Exec(`INSERT INTO app_agent_consents (app_id, user_id, provider, model_id, granted_at) VALUES (?, ?, ?, ?, '2026-01-01T00:00:00.000Z')
		ON CONFLICT (app_id, user_id) DO UPDATE SET provider = excluded.provider, model_id = excluded.model_id`, a.notes.ID, u.id, provider, model); err != nil {
		a.e.t.Fatal(err)
	}
}

func (a *agentFX) allow(u *user) { a.consent(u, a.own(u), "small") }

func (a *agentFX) revoke(u *user) {
	a.e.t.Helper()
	if _, err := a.e.db.Exec(`DELETE FROM app_agent_consents WHERE app_id = ? AND user_id = ?`, a.notes.ID, u.id); err != nil {
		a.e.t.Fatal(err)
	}
}

var noteOperations int

func (a *agentFX) add(u *user, text string) {
	a.e.t.Helper()
	noteOperations++
	act := action(a.notes, "add_note", map[string]any{"text": text})
	act.Operation = fmt.Sprintf("note-op-%06d", noteOperations)
	expect(a.e.t, u.do(http.MethodPost, appPath(a.shared, a.notes.ID, "/actions"), act), http.StatusOK)
}

type agentEntry struct {
	ID       int64
	State    string
	Code     string
	Attempts int
	Next     string
	Result   map[string]any
}

func (a *agentFX) entry() agentEntry {
	a.e.t.Helper()
	var e agentEntry
	var code, result *string
	if err := a.e.db.QueryRow(`SELECT id, state, error_code, attempts, next_attempt_at, result FROM app_effects WHERE app_id = ? AND kind = 'run_agent' ORDER BY id DESC LIMIT 1`,
		a.notes.ID).Scan(&e.ID, &e.State, &code, &e.Attempts, &e.Next, &result); err != nil {
		a.e.t.Fatal(err)
	}
	if code != nil {
		e.Code = *code
	}
	if result != nil {
		if err := json.Unmarshal([]byte(*result), &e.Result); err != nil {
			a.e.t.Fatal(err)
		}
	}
	return e
}

func (a *agentFX) turnRows() int { return a.count(`SELECT count(*) FROM app_agent_turns`) }

func (a *agentFX) turnState(effect int64) string {
	a.e.t.Helper()
	var state string
	if err := a.e.db.QueryRow(`SELECT state FROM app_agent_turns WHERE effect_id = ?`, effect).Scan(&state); err != nil {
		a.e.t.Fatal(err)
	}
	return state
}

func (a *agentFX) seedTurns(u *user, n int, state string, age time.Duration) {
	a.e.t.Helper()
	at := a.e.s.stamp(a.e.s.clock().Add(-age))
	for i := 0; i < n; i++ {
		var conversation, submission any
		if state != turnStarting {
			conversation, submission = 1, 1
		}
		if _, err := a.e.db.Exec(`INSERT INTO app_agent_turns (effect_id, app_id, record_id, user_id, provider, model_id, conversation_id, submission_id, state, created_at)
			VALUES (?, ?, 1, ?, 'p', 'm', ?, ?, ?, ?)`, 900000+a.count(`SELECT count(*) FROM app_agent_turns`), a.notes.ID, u.id, conversation, submission, state, at); err != nil {
			a.e.t.Fatal(err)
		}
	}
}

func (a *agentFX) failOnRecord() (restore func()) {
	a.e.t.Helper()
	if _, err := a.e.db.Exec(`CREATE TEMP TRIGGER no_record BEFORE UPDATE ON app_agent_turns BEGIN SELECT RAISE(ABORT, 'the record is lost'); END`); err != nil {
		a.e.t.Fatal(err)
	}
	return func() {
		if _, err := a.e.db.Exec(`DROP TRIGGER no_record`); err != nil {
			a.e.t.Fatal(err)
		}
	}
}

func TestARunAgentEntryStartsOneTurnForThePersonWhoActed(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "the gate squeaks")
	if a.turns.called() != 0 {
		t.Fatal("a turn started before the worker ran")
	}
	a.work()
	a.settle()
	e := a.entry()
	if e.State != StateDone || e.Result["conversation_id"] != float64(101) || e.Result["space_id"] != float64(a.shared.ID) || e.Result["workspace_id"] != float64(a.ws) {
		t.Fatalf("entry = %+v", e)
	}
	if len(a.turns.calls) != 1 {
		t.Fatalf("%d calls", len(a.turns.calls))
	}
	got := a.turns.calls[0]
	want := AgentTurn{
		Workspace: a.ws, User: a.alice.id, SpaceID: a.shared.ID, AppID: a.notes.ID, EffectID: e.ID,
		OriginKey: fmt.Sprintf("app-effect:%d", e.ID), Title: fmt.Sprintf("Notes · #%d", a.next), Provider: a.own(a.alice), ModelID: "small",
		Prompt: "Summarize: the gate squeaks", PromptSpace: a.shared.ID,
	}
	if got != want {
		t.Fatalf("turn = %+v, want %+v", got, want)
	}
	if a.turnState(e.ID) != "done" || a.turnRows() != 1 {
		t.Fatalf("turn rows = %d, state %s", a.turnRows(), a.turnState(e.ID))
	}
	a.work()
	if a.turns.called() != 1 {
		t.Fatalf("the done entry started another turn: %d calls", a.turns.called())
	}
}

func TestNothingIsSentWithoutTheConsentOfThePersonWhoActed(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.editor, "someone else acts")
	a.work()
	e := a.entry()
	if e.State != StateFailed || e.Code != "app_agent_no_consent" || a.turns.called() != 0 || a.turnRows() != 0 {
		t.Fatalf("entry = %+v, %d calls, %d rows: another person's consent was used", e, a.turns.called(), a.turnRows())
	}
	if n := len(a.failedNotices(a.editor.id)); n != 1 {
		t.Fatalf("%d notices for the person who acted", n)
	}
	if n := len(a.failedNotices(a.alice.id)); n != 0 {
		t.Fatalf("%d notices for a person who didn't act", n)
	}
}

func TestConsentIsReadAgainWhenTheEntryRuns(t *testing.T) {
	cases := map[string]func(a *agentFX){
		"revoked after the entry was queued": func(a *agentFX) { a.revoke(a.alice) },
		"a model of someone else's provider": func(a *agentFX) { a.consent(a.alice, a.own(a.bob), "small") },
		"a provider of another workspace":    func(a *agentFX) { a.consent(a.alice, fmt.Sprintf("ws%d-team", a.other), "small") },
		"a CLI login's provider":             func(a *agentFX) { a.consent(a.alice, "cli-claude", "sonnet") },
		"a model on their own computer":      func(a *agentFX) { a.consent(a.alice, fmt.Sprintf("u%d-_computer9", a.alice.id), "small") },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			a := newAgentFX(t)
			a.allow(a.alice)
			a.add(a.alice, "x")
			change(a)
			a.work()
			if e := a.entry(); e.State != StateFailed || e.Code != "app_agent_no_consent" {
				t.Fatalf("entry = %+v", e)
			}
			if a.turns.called() != 0 || a.turnRows() != 0 {
				t.Fatalf("%d calls, %d rows after a consent that no longer held", a.turns.called(), a.turnRows())
			}
		})
	}
}

func TestOneConversationWhateverCrashes(t *testing.T) {
	t.Run("after the turn was started and recorded", func(t *testing.T) {
		a := newAgentFX(t)
		a.allow(a.alice)
		a.add(a.alice, "x")
		a.e.s.hooks.afterWork = func(e effectRow) error {
			if e.kind == EffectRunAgent {
				return errCrash
			}
			return nil
		}
		a.work()
		a.later(agentPoll)
		a.work()
		if a.turns.called() != 1 || a.entry().State != StateRunning {
			t.Fatalf("%d calls, entry %+v", a.turns.called(), a.entry())
		}
		a.e.s.hooks.afterWork = nil
		a.revoke(a.alice)
		a.later(leaseTime + time.Second)
		a.work()
		a.settle()
		if e := a.entry(); e.State != StateDone || e.Result["conversation_id"] != float64(101) {
			t.Fatalf("entry = %+v", e)
		}
		if a.turns.called() != 1 || a.turns.conversations() != 1 || a.turnRows() != 1 {
			t.Fatalf("%d calls, %d conversations, %d rows: the retry sent again", a.turns.called(), a.turns.conversations(), a.turnRows())
		}
	})
	t.Run("after the turn was started and before it was recorded", func(t *testing.T) {
		a := newAgentFX(t)
		a.allow(a.alice)
		a.add(a.alice, "x")
		restore := a.failOnRecord()
		a.work()
		e := a.entry()
		if a.turns.called() != 1 || e.State != StatePending || a.turnState(e.ID) != turnStarting {
			t.Fatalf("%d calls, entry %+v, turn %s", a.turns.called(), e, a.turnState(e.ID))
		}
		restore()
		a.later(time.Minute)
		a.work()
		a.settle()
		if e := a.entry(); e.State != StateDone || e.Result["conversation_id"] != float64(101) {
			t.Fatalf("entry = %+v", e)
		}
		if a.turns.conversations() != 1 || a.turnRows() != 1 || a.turnState(e.ID) != "done" {
			t.Fatalf("%d conversations, %d rows: a second turn was made", a.turns.conversations(), a.turnRows())
		}
	})
	t.Run("after the turn was admitted and before it was started", func(t *testing.T) {
		a := newAgentFX(t)
		a.allow(a.alice)
		a.add(a.alice, "x")
		a.turns.failNext(errors.New("the runtime dropped the call"))
		a.work()
		e := a.entry()
		if a.turns.conversations() != 0 || e.State != StatePending || a.turnState(e.ID) != turnStarting {
			t.Fatalf("entry %+v, %d conversations", e, a.turns.conversations())
		}
		a.later(time.Minute)
		a.work()
		a.settle()
		if e := a.entry(); e.State != StateDone || a.turns.conversations() != 1 || a.turnRows() != 1 {
			t.Fatalf("entry %+v, %d conversations, %d rows", e, a.turns.conversations(), a.turnRows())
		}
	})
}

func TestARetryAfterTheConsentChangedStartsNothing(t *testing.T) {
	cases := map[string]func(a *agentFX){
		"revoked":       func(a *agentFX) { a.revoke(a.alice) },
		"another model": func(a *agentFX) { a.consent(a.alice, a.own(a.alice), "large") },
		"another provider": func(a *agentFX) {
			a.consent(a.alice, fmt.Sprintf("ws%d-team", a.ws), "small")
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			a := newAgentFX(t)
			a.allow(a.alice)
			a.add(a.alice, "x")
			restore := a.failOnRecord()
			a.work()
			restore()
			if a.turns.called() != 1 {
				t.Fatalf("%d calls", a.turns.called())
			}
			change(a)
			a.later(time.Minute)
			a.work()
			if e := a.entry(); e.State != StateFailed || e.Code != "app_agent_no_consent" {
				t.Fatalf("entry = %+v", e)
			}
			if a.turns.called() != 1 {
				t.Fatalf("%d calls: the retry sent a turn on a model the person no longer chose", a.turns.called())
			}
		})
	}
}

func TestAnEntryThatLostItsLeaseAdmitsNothing(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	ctx := context.Background()
	stale, found, err := a.e.s.claim(ctx)
	if err != nil || !found {
		t.Fatalf("claim = %v, %v", found, err)
	}
	a.later(leaseTime + time.Second)
	if _, found, err := a.e.s.claim(ctx); err != nil || !found {
		t.Fatalf("second claim = %v, %v", found, err)
	}
	if _, err := a.e.s.runAgent(ctx, stale); !errors.Is(err, errLeaseLost) {
		t.Fatalf("runAgent with a lost lease = %v", err)
	}
	if a.turns.called() != 0 || a.turnRows() != 0 {
		t.Fatalf("%d calls, %d rows from an entry that lost its lease", a.turns.called(), a.turnRows())
	}
}

func TestAnEntryWhosePersonLostTheAppStartsNothing(t *testing.T) {
	t.Run("removed from the space", func(t *testing.T) {
		a := newAgentFX(t)
		a.allow(a.alice)
		a.add(a.alice, "x")
		expect(t, a.owner.do(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/members/%d", a.ws, a.shared.ID, a.alice.id), nil), http.StatusNoContent)
		a.work()
		if e := a.entry(); e.State != StateFailed || e.Code != "app_effect_app_access" {
			t.Fatalf("entry = %+v", e)
		}
		if a.turns.called() != 0 || a.turnRows() != 0 {
			t.Fatalf("%d calls, %d rows", a.turns.called(), a.turnRows())
		}
	})
	t.Run("account disabled", func(t *testing.T) {
		a := newAgentFX(t)
		a.allow(a.alice)
		a.add(a.alice, "x")
		if _, err := a.e.db.Exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, a.alice.id); err != nil {
			t.Fatal(err)
		}
		a.work()
		if e := a.entry(); e.State != StatePending || e.Code != "" || a.turns.called() != 0 {
			t.Fatalf("entry = %+v, %d calls", e, a.turns.called())
		}
	})
}

func TestAPersonsTurnsAreLimitedPerDayAndInFlight(t *testing.T) {
	t.Run("fifty turns in a day", func(t *testing.T) {
		a := newAgentFX(t)
		a.allow(a.alice)
		a.seedTurns(a.alice, 50, turnStarted, 23*time.Hour)
		a.seedTurns(a.bob, 50, turnStarted, time.Hour)
		a.add(a.alice, "x")
		a.work()
		e := a.entry()
		if e.State != StatePending || e.Code != "app_agent_daily_limit" || e.Attempts != 0 || a.turns.called() != 0 {
			t.Fatalf("entry = %+v, %d calls", e, a.turns.called())
		}
		a.later(59 * time.Minute)
		a.work()
		if e := a.entry(); e.State != StatePending || a.turns.called() != 0 {
			t.Fatalf("entry = %+v before the oldest turn was a day old", e)
		}
		a.later(2 * time.Minute)
		a.work()
		a.settle()
		if e := a.entry(); e.State != StateDone || a.turns.called() != 1 {
			t.Fatalf("entry = %+v, %d calls once a place was free", e, a.turns.called())
		}
	})
	t.Run("three running at once", func(t *testing.T) {
		a := newAgentFX(t)
		a.allow(a.alice)
		a.seedTurns(a.alice, 3, turnStarted, time.Minute)
		a.add(a.alice, "x")
		a.work()
		if e := a.entry(); e.State != StatePending || e.Code != "app_agent_daily_limit" || a.turns.called() != 0 {
			t.Fatalf("entry = %+v, %d calls", e, a.turns.called())
		}
		a.later(11 * time.Minute)
		a.work()
		a.settle()
		if e := a.entry(); e.State != StateDone || a.turns.called() != 1 {
			t.Fatalf("entry = %+v, %d calls once the turns were older than the window", e, a.turns.called())
		}
	})
	t.Run("an admitted entry is not counted among those running", func(t *testing.T) {
		a := newAgentFX(t)
		a.allow(a.alice)
		a.seedTurns(a.alice, maxAgentTurnsInFlight-1, turnStarted, time.Second)
		a.add(a.alice, "x")
		a.turns.failNext(errors.New("the runtime dropped the call"))
		a.work()
		if e := a.entry(); e.State != StatePending || a.turnState(e.ID) != turnStarting {
			t.Fatalf("entry = %+v", e)
		}
		a.later(time.Minute)
		a.work()
		a.settle()
		if e := a.entry(); e.State != StateDone {
			t.Fatalf("entry = %+v: the retry was held back by its own row", e)
		}
	})
	t.Run("an admitted entry is not counted against itself", func(t *testing.T) {
		a := newAgentFX(t)
		a.allow(a.alice)
		a.seedTurns(a.alice, 47, turnStarted, time.Hour)
		a.seedTurns(a.alice, 2, "done", 20*time.Minute)
		a.add(a.alice, "x")
		a.turns.failNext(errors.New("the runtime dropped the call"))
		a.work()
		if e := a.entry(); e.State != StatePending || a.turnState(e.ID) != turnStarting {
			t.Fatalf("entry = %+v", e)
		}
		a.later(time.Minute)
		a.work()
		a.settle()
		if e := a.entry(); e.State != StateDone || a.turns.conversations() != 1 {
			t.Fatalf("entry = %+v, %d conversations: the retry was held back by its own row", e, a.turns.conversations())
		}
	})
}

func TestWithoutTheRuntimeAnEntryWaitsAndIsNeverFailed(t *testing.T) {
	t.Run("nothing wired yet", func(t *testing.T) {
		a := newAgentFX(t)
		a.allow(a.alice)
		a.e.s.SetAgentTurns(nil)
		a.add(a.alice, "x")
		for i := 0; i < maxAttempts+2; i++ {
			a.work()
			a.later(2 * agentWait)
		}
		e := a.entry()
		if e.State != StatePending || e.Code != "app_agent_unavailable" || e.Attempts != 0 || a.turnRows() != 0 {
			t.Fatalf("entry = %+v, %d rows", e, a.turnRows())
		}
		a.e.s.SetAgentTurns(a.turns)
		a.work()
		a.settle()
		if e := a.entry(); e.State != StateDone || a.turns.called() != 1 {
			t.Fatalf("entry = %+v, %d calls", e, a.turns.called())
		}
	})
	t.Run("the runtime does not answer", func(t *testing.T) {
		a := newAgentFX(t)
		a.allow(a.alice)
		a.add(a.alice, "x")
		for i := 0; i < maxAttempts+2; i++ {
			a.turns.failNext(ErrAgentUnavailable)
			a.work()
			a.later(2 * agentWait)
		}
		e := a.entry()
		if e.State != StatePending || e.Code != "app_agent_unavailable" || e.Attempts != 0 {
			t.Fatalf("entry = %+v", e)
		}
		a.work()
		a.settle()
		if e := a.entry(); e.State != StateDone || a.turns.conversations() != 1 || a.turnRows() != 1 {
			t.Fatalf("entry = %+v, %d conversations", e, a.turns.conversations())
		}
	})
}

func TestTheRuntimesRefusalsAreTheEntrysFailures(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		code string
	}{
		"a model the person may not use":  {ErrAgentModelUnknown, "app_agent_no_consent"},
		"a person who left the workspace": {ErrAgentNotMember, "app_effect_app_access"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAgentFX(t)
			a.allow(a.alice)
			a.add(a.alice, "x")
			a.turns.failNext(c.err)
			a.work()
			if e := a.entry(); e.State != StateFailed || e.Code != c.code {
				t.Fatalf("entry = %+v", e)
			}
		})
	}
}

func TestAnEmptyPromptStartsNothing(t *testing.T) {
	def := notesDefinition()
	def.Actions["add_note"] = Action{Kind: ActionInsert, Effects: []Effect{{Kind: EffectRunAgent, Prompt: " {{summary}} ", ResultField: "summary"}}}
	a := newAgentFXWith(t, def)
	a.allow(a.alice)
	a.add(a.alice, "x")
	a.work()
	if e := a.entry(); e.State != StateFailed || e.Code != "app_effect_invalid" || a.turns.called() != 0 {
		t.Fatalf("entry = %+v, %d calls", e, a.turns.called())
	}
}

func TestWhatATurnReturnsIsToldOnlyToThePersonWhoActed(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	a.work()
	a.settle()
	list := func(u *user) EffectView {
		rec := u.do(http.MethodGet, appPath(a.shared, a.notes.ID, "/effects"), nil)
		expect(t, rec, http.StatusOK)
		l := decode[EffectList](t, rec)
		return only(t, l, EffectRunAgent)
	}
	if v := list(a.alice); v.Status != StateDone || v.Result["conversation_id"] != float64(101) {
		t.Fatalf("the person who acted sees %+v", v)
	}
	if v := list(a.owner); v.Status != StateDone || v.Result != nil {
		t.Fatalf("an admin sees %+v: another person's conversation was named", v)
	}
}

func TestARefusalThatSentNothingReleasesItsPlace(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	for i := 0; i < maxAgentTurnsInFlight+1; i++ {
		a.add(a.alice, "x")
		a.turns.failNext(ErrAgentModelUnknown)
		a.work()
	}
	if a.turnRows() != 0 {
		t.Fatalf("%d rows left by refusals that sent nothing", a.turnRows())
	}
	a.add(a.alice, "y")
	a.work()
	a.settle()
	if e := a.entry(); e.State != StateDone {
		t.Fatalf("entry = %+v: refused attempts held the person's places", e)
	}
}

func TestAnEntryResumedAfterALongOutageIsHeldToTheLimitsAgain(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	a.turns.failNext(errors.New("the runtime dropped the call"))
	a.work()
	a.later(30 * time.Minute)
	a.seedTurns(a.alice, maxAgentTurnsInFlight, turnStarted, time.Second)
	a.work()
	if e := a.entry(); e.State != StatePending || e.Code != "app_agent_daily_limit" || a.turns.called() != 1 {
		t.Fatalf("entry = %+v, %d calls: a resumed entry skipped the limits", e, a.turns.called())
	}
	a.later(11 * time.Minute)
	a.work()
	a.settle()
	e := a.entry()
	if e.State != StateDone || a.turns.conversations() != 1 {
		t.Fatalf("entry = %+v, %d conversations", e, a.turns.conversations())
	}
	var at string
	if err := a.e.db.QueryRow(`SELECT created_at FROM app_agent_turns WHERE effect_id = ?`, e.ID).Scan(&at); err != nil {
		t.Fatal(err)
	}
	if want := a.e.s.stamp(a.e.s.clock()); at < a.e.s.stamp(a.e.s.clock().Add(-time.Minute)) || at > want {
		t.Fatalf("the turn counts from %s, not from when it started (%s)", at, want)
	}
}

func TestAgentWaitsForAReplyAndWritesItOnceAfterCrash(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	a.turns.outcome = &AgentOutcome{}
	a.work()
	a.settle()
	if e := a.entry(); e.State != StatePending || e.Code != "" || e.Attempts != 0 {
		t.Fatalf("waiting entry = %+v", e)
	}
	a.turns.outcome = &AgentOutcome{Settled: true, Status: "done", Reply: "answer"}
	if _, err := a.e.db.Exec(`UPDATE app_effects SET attempts = ? WHERE id = ?`, maxAttempts-1, a.entry().ID); err != nil {
		t.Fatal(err)
	}
	a.e.s.hooks.afterWork = func(e effectRow) error {
		if e.kind == EffectRunAgent {
			return errCrash
		}
		return nil
	}
	a.settle()
	if e := a.entry(); e.State != StateRunning || a.turnState(e.ID) != "done" {
		t.Fatalf("crashed entry = %+v", e)
	}
	count := a.count(`SELECT count(*) FROM record_history WHERE effect IS NOT NULL`)
	if count != 1 {
		t.Fatalf("history rows = %d", count)
	}
	a.e.s.hooks.afterWork = nil
	a.later(leaseTime + time.Second)
	a.work()
	if e := a.entry(); e.State != StateDone || a.count(`SELECT count(*) FROM record_history WHERE effect IS NOT NULL`) != count || a.turns.called() != 1 {
		t.Fatalf("replayed entry = %+v", e)
	}
}

func TestAgentTimeoutRetainsItsReasonOnRetry(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	a.turns.outcome = &AgentOutcome{}
	a.work()
	a.later(agentTurnMax)
	a.work()
	e := a.entry()
	if e.State != StateFailed || e.Code != "app_agent_timed_out" || a.turnState(e.ID) != "failed" || a.turns.stops != 1 {
		t.Fatalf("timed out entry = %+v, stops %d", e, a.turns.stops)
	}
	rec := a.alice.do(http.MethodPost, appPath(a.shared, a.notes.ID, fmt.Sprintf("/effects/%d/retry", e.ID)), map[string]any{})
	expect(t, rec, http.StatusOK)
	a.work()
	if e := a.entry(); e.State != StateFailed || e.Code != "app_agent_timed_out" || a.turns.called() != 1 {
		t.Fatalf("retried entry = %+v", e)
	}
}

func TestAgentRuntimeOutageWhileWaitingDoesNotUseAttempts(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	a.work()
	a.turns.outcomeErr = ErrAgentUnavailable
	for i := 0; i < maxAttempts+1; i++ {
		a.later(2 * agentWait)
		a.work()
	}
	if e := a.entry(); e.State != StatePending || e.Code != "app_agent_unavailable" || e.Attempts != 0 {
		t.Fatalf("entry = %+v", e)
	}
	a.turns.outcomeErr = nil
	a.later(2 * agentWait)
	a.work()
	if e := a.entry(); e.State != StateDone || a.turns.called() != 1 {
		t.Fatalf("entry = %+v", e)
	}
}

func TestAgentReplyRefusedAfterSpaceAccessLost(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	a.work()
	expect(t, a.owner.do(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/members/%d", a.ws, a.shared.ID, a.alice.id), nil), http.StatusNoContent)
	a.settle()
	if e := a.entry(); e.State != StateFailed || e.Code != "app_effect_app_access" {
		t.Fatalf("entry = %+v", e)
	}
	if n := a.count(`SELECT count(*) FROM record_history WHERE effect IS NOT NULL`); n != 0 {
		t.Fatalf("agent history rows = %d", n)
	}
}

func TestAgentReplyOverTheStorageQuotaFailsAsTheQuota(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	a.e.s.WithQuota(quota.New(a.e.db, quota.Limits{Workspace: 1}, nil))
	a.work()
	a.settle()
	if e := a.entry(); e.State != StateFailed || e.Code != "app_effect_quota" {
		t.Fatalf("entry = %+v", e)
	}
	if n := a.count(`SELECT count(*) FROM record_history WHERE effect IS NOT NULL`); n != 0 {
		t.Fatalf("agent history rows = %d", n)
	}
}

func TestAgentTimeoutSurvivesCrashAfterStop(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	a.turns.outcome = &AgentOutcome{}
	a.work()
	a.later(agentTurnMax)
	if _, err := a.e.db.Exec(`UPDATE app_effects SET attempts = ? WHERE id = ?`, maxAttempts-1, a.entry().ID); err != nil {
		t.Fatal(err)
	}
	e, found, err := a.e.s.claim(context.Background())
	if err != nil || !found {
		t.Fatalf("claim: %v, %v", found, err)
	}
	if _, err := a.e.s.runAgent(context.Background(), e); !isCode(err, apierr.CodeAppAgentTimedOut) {
		t.Fatalf("timeout = %v", err)
	}
	a.later(leaseTime + time.Second)
	a.work()
	if got := a.entry(); got.State != StateFailed || got.Code != "app_agent_timed_out" {
		t.Fatalf("entry after crash = %+v", got)
	}
}

func TestNewerAgentReplySupersedesOlder(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "first")
	old := a.entry().ID
	if _, err := a.e.db.Exec(`UPDATE app_effects SET next_attempt_at = ? WHERE id = ?`, a.e.s.stamp(a.e.s.clock().Add(time.Hour)), old); err != nil {
		t.Fatal(err)
	}
	a.add(a.alice, "second")
	newer := a.entry().ID
	if _, err := a.e.db.Exec(`UPDATE app_effects SET record_id = (SELECT record_id FROM app_effects WHERE id = ?) WHERE id = ?`, newer, old); err != nil {
		t.Fatal(err)
	}
	a.turns.outcome = &AgentOutcome{Settled: true, Status: "done", Reply: "new"}
	a.work()
	a.settle()
	a.turns.outcome.Reply = "old"
	if _, err := a.e.db.Exec(`UPDATE app_effects SET next_attempt_at = ? WHERE id = ?`, a.e.s.stamp(a.e.s.clock()), old); err != nil {
		t.Fatal(err)
	}
	a.work()
	a.settle()
	var result string
	if err := a.e.db.QueryRow(`SELECT result FROM app_effects WHERE id = ?`, old).Scan(&result); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(result), &got); err != nil {
		t.Fatal(err)
	}
	if got["superseded"] != true {
		t.Fatalf("result = %s", result)
	}
	if n := a.count(`SELECT count(*) FROM record_history WHERE effect IS NOT NULL`); n != 1 {
		t.Fatalf("agent history rows = %d", n)
	}
}

func TestAgentEffectConversationIsOnlyVisibleToActor(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "a note")
	a.work()
	path := appPath(a.shared, a.notes.ID, "/effects")
	for _, tc := range []struct {
		user *user
		want string
	}{{a.alice, `"conversation":101`}, {a.editor, `"conversation":`}} {
		rec := tc.user.do(http.MethodGet, path, nil)
		expect(t, rec, http.StatusOK)
		has := strings.Contains(rec.Body.String(), tc.want)
		if has != (tc.user == a.alice) {
			t.Fatalf("conversation visibility for user %d: %s", tc.user.id, rec.Body.String())
		}
	}
	a.settle()
	rec := a.alice.do(http.MethodGet, path, nil)
	expect(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), `"conversation":`) {
		t.Fatalf("completed effect has pending conversation: %s", rec.Body.String())
	}
}

func TestActionConsentFollowsApplicableAgentEffect(t *testing.T) {
	def := notesDefinition()
	def.Actions["add_note"].Effects[0].When = &Rule{Field: "text", Op: OpEq, Value: "summarize"}
	a := newAgentFXWith(t, def)
	path := appPath(a.shared, a.notes.ID, "/actions")
	ordinary := action(a.notes, "add_note", map[string]any{"text": "save only"})
	ordinary.RequireAgentConsent = true
	ordinary.Operation = "skip-agent-01"
	expect(t, a.alice.do(http.MethodPost, path, ordinary), http.StatusOK)
	agent := action(a.notes, "add_note", map[string]any{"text": "summarize"})
	agent.RequireAgentConsent = true
	agent.Operation = "use-agent-01"
	expectCode(t, a.alice.do(http.MethodPost, path, agent), http.StatusUnprocessableEntity, "app_agent_no_consent")

	count := func() (rows, effects int) {
		t.Helper()
		if err := a.e.db.QueryRow(`SELECT (SELECT count(*) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')),
			(SELECT count(*) FROM app_effects WHERE app_id = ?)`, a.notes.ID, a.notes.ID).Scan(&rows, &effects); err != nil {
			t.Fatal(err)
		}
		return rows, effects
	}
	if rows, effects := count(); rows != 1 || effects != 0 {
		t.Fatalf("before consent: %d rows, %d effects", rows, effects)
	}
	a.allow(a.alice)
	expect(t, a.alice.do(http.MethodPost, path, agent), http.StatusOK)
	if rows, effects := count(); rows != 2 || effects != 1 {
		t.Fatalf("after consent: %d rows, %d effects", rows, effects)
	}
}

func TestATurnKeepsTheSpaceItsPromptWasWrittenInWhenTheAppMoves(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "the gate squeaks")
	from := a.shared.ID
	if _, err := a.e.db.Exec(`UPDATE apps SET space_id = ? WHERE id = ?`, a.maint.ID, a.notes.ID); err != nil {
		t.Fatal(err)
	}
	a.work()
	if len(a.turns.calls) != 1 || a.turns.calls[0].SpaceID != a.maint.ID || a.turns.calls[0].PromptSpace != from {
		t.Fatalf("turns = %+v, want one in space %d with a prompt of space %d", a.turns.calls, a.maint.ID, from)
	}
}

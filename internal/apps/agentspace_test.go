package apps

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/apierr"
)

func (a *agentFX) denySpaces(spaces ...int64) {
	a.e.t.Helper()
	service := policytest.Recording(a.e.db)
	policytest.PutDeniedSpaces(a.e.t, a.e.db, service, a.ws, a.owner.id, spaces...)
	a.e.s.SetPolicy(service)
}

func (a *agentFX) reply(app App) (state, code, summary string) {
	a.e.t.Helper()
	var c, s *string
	if err := a.e.db.QueryRow(`SELECT state, error_code FROM app_effects WHERE app_id = ? AND kind = 'run_agent' ORDER BY id DESC LIMIT 1`, app.ID).Scan(&state, &c); err != nil {
		a.e.t.Fatal(err)
	}
	if err := a.e.db.QueryRow(`SELECT json_extract(r.data, '$.summary') FROM records r JOIN record_collections c ON c.id = r.collection_id WHERE c.app_id = ? ORDER BY r.id DESC LIMIT 1`, app.ID).Scan(&s); err != nil {
		a.e.t.Fatal(err)
	}
	if c != nil {
		code = *c
	}
	if s != nil {
		summary = *s
	}
	return state, code, summary
}

func (a *agentFX) notesIn(space access.Space, u *user) App {
	a.e.t.Helper()
	rec := u.do(http.MethodPost, appsPath(space, ""), map[string]any{"name": "Notes", "definition": notesDefinition()})
	expect(a.e.t, rec, http.StatusCreated)
	app := a.publish(u, space, decode[App](a.e.t, rec))
	if _, err := a.e.db.Exec(`INSERT INTO app_agent_consents (app_id, user_id, provider, model_id, granted_at) VALUES (?, ?, ?, 'small', '2026-01-01T00:00:00.000Z')`, app.ID, u.id, a.own(u)); err != nil {
		a.e.t.Fatal(err)
	}
	return app
}

func (a *agentFX) addTo(space access.Space, app App, u *user, text string) {
	a.e.t.Helper()
	noteOperations++
	act := action(app, "add_note", map[string]any{"text": text})
	act.Operation = fmt.Sprintf("note-op-%06d", noteOperations)
	expect(a.e.t, u.do(http.MethodPost, appPath(space, app.ID, "/actions"), act), http.StatusOK)
}

func TestAnAppTurnInADeniedSpaceFailsWithTheCodeSendsNothingAndRunsOnceAllowed(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.denySpaces(a.shared.ID)
	a.add(a.alice, "x")
	a.work()

	e := a.entry()
	if e.State != StateFailed || e.Code != string(apierr.CodeAgentSpaceDenied) {
		t.Fatalf("entry = %+v", e)
	}
	if a.turns.called() != 0 || a.turnRows() != 0 || a.turns.conversations() != 0 {
		t.Fatalf("%d calls, %d rows, %d conversations for a denied space", a.turns.called(), a.turnRows(), a.turns.conversations())
	}
	if _, _, summary := a.reply(a.notes); summary != "" {
		t.Fatalf("a record was written: %q", summary)
	}
	if got := policytest.Denials(t, a.e.db, a.alice.id, agentpolicy.ReasonSpace); got != 1 {
		t.Fatalf("%d refusals counted, want 1", got)
	}
	if got := policytest.AllDenials(t, a.e.db); got != 1 {
		t.Fatalf("%d refusals counted in all", got)
	}

	a.denySpaces()
	expect(t, a.alice.do(http.MethodPost, appPath(a.shared, a.notes.ID, fmt.Sprintf("/effects/%d/retry", e.ID)), map[string]any{}), http.StatusOK)
	a.work()
	a.settle()
	if e := a.entry(); e.State != StateDone {
		t.Fatalf("retried entry = %+v", e)
	}
	if a.turns.called() != 1 {
		t.Fatalf("%d calls after the space was allowed", a.turns.called())
	}
	if _, _, summary := a.reply(a.notes); summary != "summary" {
		t.Fatalf("summary = %q", summary)
	}
	if got := policytest.AllDenials(t, a.e.db); got != 1 {
		t.Fatalf("%d refusals counted after the retry", got)
	}
}

func TestADeniedSpaceStopsOnlyTheAppsOfThatSpace(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	allowed := a.notesIn(a.maint, a.alice)
	mine := a.notesIn(a.alicePrivate, a.alice)
	a.denySpaces(a.shared.ID)

	a.add(a.alice, "denied")
	a.addTo(a.maint, allowed, a.alice, "allowed")
	a.addTo(a.alicePrivate, mine, a.alice, "private")
	a.work()
	a.settle()

	if e := a.entry(); e.State != StateFailed || e.Code != string(apierr.CodeAgentSpaceDenied) {
		t.Fatalf("the denied space's entry = %+v", e)
	}
	for name, app := range map[string]App{"another shared space": allowed, "a private space": mine} {
		if state, code, summary := a.reply(app); state != StateDone || code != "" || summary != "summary" {
			t.Errorf("%s: %q %q %q", name, state, code, summary)
		}
	}
	if a.turns.called() != 2 {
		t.Fatalf("%d turns started, want 2", a.turns.called())
	}
	for _, call := range a.turns.calls {
		if call.SpaceID == a.shared.ID {
			t.Fatalf("a turn was sent for the denied space: %+v", call)
		}
	}
}

func TestAnotherWorkspacesDeniedSpaceDoesNotStopThisWorkspacesApp(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	if _, err := a.e.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin') ON CONFLICT (workspace_id, user_id) DO UPDATE SET role = 'admin'`, a.other, a.owner.id); err != nil {
		t.Fatal(err)
	}
	service := policytest.Recording(a.e.db)
	policytest.PutDeniedSpaces(t, a.e.db, service, a.other, a.owner.id, a.otherShared.ID)
	a.e.s.SetPolicy(service)

	a.add(a.alice, "x")
	a.work()
	a.settle()
	if e := a.entry(); e.State != StateDone {
		t.Fatalf("entry = %+v", e)
	}
	if got := policytest.AllDenials(t, a.e.db); got != 0 {
		t.Fatalf("%d refusals counted", got)
	}
}

func TestAnAppTurnIsNotStartedWithNoPolicyAtAll(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.e.s.SetPolicy(nil)
	a.add(a.alice, "x")
	a.work()
	if a.turns.called() != 0 || a.turnRows() != 0 {
		t.Fatalf("%d calls and %d rows with no policy", a.turns.called(), a.turnRows())
	}
	if e := a.entry(); e.State == StateDone {
		t.Fatalf("entry = %+v", e)
	}
}

func TestASpaceDeniedAfterTheTurnStartedKeepsItsReplyOutOfTheRecord(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	a.work()
	if a.turns.called() != 1 {
		t.Fatalf("%d calls", a.turns.called())
	}
	a.denySpaces(a.shared.ID)
	a.settle()

	e := a.entry()
	if e.State != StateFailed || e.Code != string(apierr.CodeAgentSpaceDenied) {
		t.Fatalf("entry = %+v", e)
	}
	if _, _, summary := a.reply(a.notes); summary != "" {
		t.Fatalf("the reply was written: %q", summary)
	}
	if n := a.count(`SELECT count(*) FROM record_history WHERE effect IS NOT NULL`); n != 0 {
		t.Fatalf("agent history rows = %d", n)
	}
	if got := policytest.Denials(t, a.e.db, a.alice.id, agentpolicy.ReasonSpace); got != 1 {
		t.Fatalf("%d refusals counted, want 1", got)
	}

	a.denySpaces()
	expect(t, a.alice.do(http.MethodPost, appPath(a.shared, a.notes.ID, fmt.Sprintf("/effects/%d/retry", e.ID)), map[string]any{}), http.StatusOK)
	a.work()
	a.settle()
	if e := a.entry(); e.State != StateDone {
		t.Fatalf("retried entry = %+v", e)
	}
	if _, _, summary := a.reply(a.notes); summary != "summary" {
		t.Fatalf("summary = %q", summary)
	}
	if a.turns.called() != 1 || a.turns.conversations() != 1 {
		t.Fatalf("%d calls, %d conversations: the retry started another turn", a.turns.called(), a.turns.conversations())
	}
}

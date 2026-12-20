package conversations

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"
)

func (e *env) effortOf(id int64) *string {
	e.t.Helper()
	var v *string
	if err := e.db.QueryRow(`SELECT effort FROM conversations WHERE id = ?`, id).Scan(&v); err != nil {
		e.t.Fatal(err)
	}
	return v
}

func (e *env) auditCount() int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM audit_events`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func same(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func TestTheOwnerSetsAndClearsTheEffort(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	one := path(ws, fmt.Sprintf("/%d", conv.ID))

	if conv.Effort != nil {
		t.Fatalf("a new conversation has effort %q, want none", *conv.Effort)
	}
	for _, level := range []string{"low", "medium", "high"} {
		got := decode[Conversation](t, owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"effort": level}))
		if got.Effort == nil || *got.Effort != level {
			t.Fatalf("after %q: %+v", level, got.Effort)
		}
		if read := decode[Conversation](t, owner.expect(http.StatusOK, http.MethodGet, one, nil)); read.Effort == nil || *read.Effort != level {
			t.Fatalf("read back after %q: %+v", level, read.Effort)
		}
	}
	list := decode[map[string][]Conversation](t, owner.expect(http.StatusOK, http.MethodGet, path(ws, ""), nil))["conversations"]
	if len(list) != 1 || list[0].Effort == nil || *list[0].Effort != "high" {
		t.Fatalf("the list does not carry the effort: %+v", list)
	}
	got := decode[Conversation](t, owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"effort": "default"}))
	if got.Effort != nil || e.effortOf(conv.ID) != nil {
		t.Fatalf("default did not clear the effort: %+v %v", got.Effort, e.effortOf(conv.ID))
	}
}

func TestAnEffortOutsideTheLevelsIsRefusedAndKeepsTheOldOne(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	one := path(ws, fmt.Sprintf("/%d", conv.ID))
	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"effort": "medium"})

	for _, bad := range []string{"extreme", "xhigh", "max", "", "High", " low", "off"} {
		owner.expect(http.StatusBadRequest, http.MethodPatch, one, map[string]any{"effort": bad})
		if got := e.effortOf(conv.ID); got == nil || *got != "medium" {
			t.Fatalf("a refused %q changed the effort to %v", bad, got)
		}
	}
	owner.expect(http.StatusBadRequest, http.MethodPatch, one, map[string]any{})
}

func TestTheDatabaseRefusesAnEffortOutsideTheLevels(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	for _, bad := range []string{"extreme", "xhigh", "", "HIGH"} {
		if _, err := e.db.Exec(`UPDATE conversations SET effort = ? WHERE id = ?`, bad, conv.ID); err == nil {
			t.Fatalf("the column took %q", bad)
		}
	}
	for _, good := range []string{"low", "medium", "high"} {
		if _, err := e.db.Exec(`UPDATE conversations SET effort = ? WHERE id = ?`, good, conv.ID); err != nil {
			t.Fatalf("the column refused %q: %v", good, err)
		}
	}
}

func TestOnlyTheOwnerChangesTheEffort(t *testing.T) {
	l := newLiveEnv(t)
	l.owner.expect(http.StatusOK, http.MethodPatch, l.one(""), map[string]any{"effort": "low"})

	for name, who := range map[string]*client{"participant": l.poster, "viewer": l.reader} {
		for _, level := range []string{"high", "default"} {
			who.expectCode(http.StatusForbidden, "conversation_read_only", http.MethodPatch, l.one(""), map[string]any{"effort": level})
			if got := l.effortOf(l.conv.ID); got == nil || *got != "low" {
				t.Fatalf("the %s's refused %q changed the effort to %v", name, level, got)
			}
		}
	}
	for _, level := range []string{"high", "default"} {
		l.outsider.expectCode(http.StatusNotFound, "conversation_not_found", http.MethodPatch, l.one(""), map[string]any{"effort": level})
	}
	if got := l.effortOf(l.conv.ID); got == nil || *got != "low" {
		t.Fatalf("a refused request changed the effort to %v", got)
	}
}

func TestAnotherWorkspaceCannotChangeTheEffort(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	outsider := e.invite(owner, ws, "outsider@example.com")
	other := e.workspace(owner, outsider)
	conv := owner.create(ws, nil)

	owner.expect(http.StatusNotFound, http.MethodPatch, path(other, fmt.Sprintf("/%d", conv.ID)), map[string]any{"effort": "high"})
	outsider.expect(http.StatusNotFound, http.MethodPatch, path(other, fmt.Sprintf("/%d", conv.ID)), map[string]any{"effort": "high"})
	if got := e.effortOf(conv.ID); got != nil {
		t.Fatalf("the effort is %q", *got)
	}
}

func TestChangingTheEffortIsNotAnAuditedActionAndLeavesPermissionsAlone(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	one := path(ws, fmt.Sprintf("/%d", conv.ID))

	before := e.auditCount()
	for _, level := range []string{"high", "low", "default"} {
		got := decode[Conversation](t, owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"effort": level}))
		if got.CLIPermissions != "ask" {
			t.Fatalf("the effort %q changed the permissions to %q", level, got.CLIPermissions)
		}
	}
	if after := e.auditCount(); after != before {
		t.Fatalf("changing the effort wrote %d audit rows", after-before)
	}
}

func TestTheEffortGoesWithEverySendAndContinue(t *testing.T) {
	l := newLiveEnv(t)
	efforts := func() []string {
		var out []string
		for _, in := range l.inputs() {
			out = append(out, in.Effort)
		}
		return out
	}

	l.say(l.owner, "none")
	l.owner.expect(http.StatusOK, http.MethodPatch, l.one(""), map[string]any{"effort": "high"})
	l.say(l.owner, "by the owner")
	l.say(l.poster, "by a participant")
	l.owner.expect(http.StatusOK, http.MethodPatch, l.one(""), map[string]any{"effort": "default"})
	l.say(l.owner, "cleared")
	if got, want := efforts(), []string{"", "high", "high", ""}; !slices.Equal(got, want) {
		t.Fatalf("the agent got efforts %q, want %q", got, want)
	}

	l.owner.expect(http.StatusOK, http.MethodPatch, l.one(""), map[string]any{"effort": "medium"})
	l.owner.expect(http.StatusAccepted, http.MethodPost, l.one("/continue"), l.continueBody("script", "script-1", 7))
	l.owner.expect(http.StatusOK, http.MethodPatch, l.one(""), map[string]any{"effort": "default"})
	l.owner.expect(http.StatusAccepted, http.MethodPost, l.one("/continue"), l.continueBody("script", "script-1", 8))
	l.rt.mu.Lock()
	got := append([]string(nil), l.rt.continueEfforts...)
	l.rt.mu.Unlock()
	if want := []string{"medium", ""}; !slices.Equal(got, want) {
		t.Fatalf("continue got efforts %q, want %q", got, want)
	}
}

func TestASendUsesTheEffortAsItIsWhenTheMessageIsAdmitted(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	owner.expect(http.StatusOK, http.MethodPatch, path(ws, fmt.Sprintf("/%d", conv.ID)), map[string]any{"effort": "low"})

	e.rt.setOnRead(func(op string) {
		if op == "model" {
			if _, err := e.db.Exec(`UPDATE conversations SET effort = 'high' WHERE id = ?`, conv.ID); err != nil {
				t.Error(err)
			}
		}
	})
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", conv.ID)), map[string]any{"content": "hi"})

	e.rt.mu.Lock()
	inputs := e.rt.inputs[conv.agentIDForTest(t, e)]
	e.rt.mu.Unlock()
	if len(inputs) != 1 || inputs[0].Effort != "high" {
		t.Fatalf("the send carried %+v, want the effort the row had when it was admitted", inputs)
	}
}

func TestTheEffortOfAConversationIsNotAnothers(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	a, b := owner.create(ws, nil), owner.create(ws, nil)
	owner.expect(http.StatusOK, http.MethodPatch, path(ws, fmt.Sprintf("/%d", a.ID)), map[string]any{"effort": "high"})
	if got := e.effortOf(b.ID); got != nil {
		t.Fatalf("the other conversation has effort %q", *got)
	}
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", b.ID)), map[string]any{"content": "hi"})
	e.rt.mu.Lock()
	inputs := e.rt.inputs[b.agentIDForTest(t, e)]
	e.rt.mu.Unlock()
	if len(inputs) != 1 || inputs[0].Effort != "" {
		t.Fatalf("the other conversation's send carried %+v", inputs)
	}
	if !same(e.effortOf(b.ID), nil) {
		t.Fatal("the other conversation's effort changed")
	}
}

func (e *env) setEffort(id int64, level string) {
	e.t.Helper()
	if _, err := e.db.Exec(`UPDATE conversations SET effort = ? WHERE id = ?`, level, id); err != nil {
		e.t.Error(err)
	}
}

func TestAChangeAfterTheTurnWasAdmittedOnlyAffectsTheNextOne(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	e.setEffort(conv.ID, "high")
	send := path(ws, fmt.Sprintf("/%d/messages", conv.ID))
	e.rt.onSubmit = func() { e.setEffort(conv.ID, "low") }
	owner.expect(http.StatusAccepted, http.MethodPost, send, map[string]any{"content": "first"})
	e.rt.onSubmit = nil
	owner.expect(http.StatusAccepted, http.MethodPost, send, map[string]any{"content": "second"})

	e.rt.mu.Lock()
	inputs := e.rt.inputs[conv.agentIDForTest(t, e)]
	e.rt.mu.Unlock()
	if len(inputs) != 2 || inputs[0].Effort != "high" || inputs[1].Effort != "low" {
		t.Fatalf("efforts = %+v, want high then low", inputs)
	}
}

func TestAContinueUsesTheEffortAtItsAdmission(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	e.setEffort(conv.ID, "low")
	e.rt.setOnRead(func(op string) {
		if op == "model" {
			e.setEffort(conv.ID, "high")
		}
	})
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", conv.ID)), e.continueBody("script", "script-1", 7))
	e.rt.setOnRead(nil)
	e.rt.setOnContinue(func() { e.setEffort(conv.ID, "medium") })
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", conv.ID)), e.continueBody("script", "script-1", 8))

	e.rt.mu.Lock()
	got := append([]string(nil), e.rt.continueEfforts...)
	e.rt.mu.Unlock()
	if want := []string{"high", "high"}; !slices.Equal(got, want) {
		t.Fatalf("continue efforts = %q, want %q", got, want)
	}
	if v := e.effortOf(conv.ID); v == nil || *v != "medium" {
		t.Fatalf("the row holds %v", v)
	}
}

func TestAServerStartedTurnUsesTheEffortAtItsAdmission(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	st := Start{Workspace: workspace, User: owner.id, Origin: Origin{Kind: "app", Key: "app-effect:effort", SpaceID: 3, AppID: 5}, Title: "Report", Prompt: "Go."}
	e.rt.setOnRead(func(op string) {
		if op == "model" {
			if _, err := e.db.Exec(`UPDATE conversations SET effort = 'high'`); err != nil {
				t.Error(err)
			}
		}
	})
	e.rt.onSubmit = func() {
		if _, err := e.db.Exec(`UPDATE conversations SET effort = 'low'`); err != nil {
			t.Error(err)
		}
	}
	started, err := e.svc.Start(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	inputs := e.rt.inputs[started.Conversation.agentID]
	if len(inputs) != 1 || inputs[0].Effort != "high" {
		t.Fatalf("the turn carried %+v, want the effort the row had when it was admitted", inputs)
	}
	if v := e.effortOf(started.Conversation.ID); v == nil || *v != "low" {
		t.Fatalf("the row holds %v, want the later change kept for the next turn", v)
	}
}

func TestAMentionsModelIsPutBackWhenTheEffortCannotBeRead(t *testing.T) {
	e := newEnv(t, false)
	e.svc.admitLimit, e.svc.admitMargin = 50*time.Millisecond, time.Millisecond
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	send := path(ws, fmt.Sprintf("/%d/messages", c.ID))
	agent := c.agentIDForTest(t, e)

	e.svc.capability = func(conversation, agentConversation int64) string { return "taskto-capability" }
	e.svc.skillIndex = func(ctx context.Context, workspace, user, conversation int64) string {
		<-ctx.Done()
		return ""
	}
	e.rt.mu.Lock()
	before := e.rt.models[agent]
	e.rt.mu.Unlock()

	rec := owner.do(http.MethodPost, send, mention("cli-codex", "default", "hello"))
	if rec.Code == http.StatusAccepted {
		t.Fatalf("the send answered %d though its admission time was spent", rec.Code)
	}
	e.rt.mu.Lock()
	got, inputs := e.rt.models[agent], len(e.rt.inputs[agent])
	e.rt.mu.Unlock()
	if got != before || inputs != 0 {
		t.Fatalf("the model is %+v with %d inputs after a send that failed reading the effort, want %+v and none", got, inputs, before)
	}
}

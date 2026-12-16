package conversations

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func completion(c Conversation, value bool) map[string]any {
	return map[string]any{"created_at": c.CreatedAt, "updated_at": c.UpdatedAt, "completed": value}
}

func TestCompletionIsPrivateAndAParticipantReplyRevivesIt(t *testing.T) {
	l := newLiveEnv(t)
	set := l.one("/completion")
	body := completion(l.conv, true)
	l.outsider.expect(http.StatusNotFound, http.MethodPut, set, body)
	l.reader.expect(http.StatusForbidden, http.MethodPut, set, body)
	l.poster.expect(http.StatusForbidden, http.MethodPut, set, body)
	l.owner.expect(http.StatusNoContent, http.MethodPut, set, body)
	got := itemsOf(t, l.owner, l.ws, "")[l.conv.ID]
	if !got.Completed || got.ArchivedAt != nil || got.UpdatedAt != l.conv.UpdatedAt {
		t.Fatalf("completion changed activity or archived: %+v", got)
	}
	if itemsOf(t, l.reader, l.ws, "?shared=true")[l.conv.ID].Completed {
		t.Fatal("a viewer saw completion")
	}
	l.owner.expect(http.StatusOK, http.MethodPatch, l.one(""), map[string]any{"title": "New name"})
	if !itemsOf(t, l.owner, l.ws, "")[l.conv.ID].Completed {
		t.Fatal("a rename reopened the conversation")
	}
	l.say(l.poster, "another question")
	if itemsOf(t, l.owner, l.ws, "")[l.conv.ID].Completed {
		t.Fatal("a new message left the conversation completed")
	}
}

func TestCompletionChecksBusyWaitingUnknownAndChangedAtWrite(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	set := path(ws, fmt.Sprintf("/%d/completion", c.ID))
	body := completion(c, true)
	owner.expect(http.StatusBadRequest, http.MethodPut, set, map[string]any{"completed": true})
	e.rt.busy = map[int64]bool{e.agentID(c.ID): true}
	owner.expectCode(http.StatusConflict, "conversation_busy", http.MethodPut, set, body)
	e.rt.busy = nil
	e.svc.SetCLIQuestions(&askedQuestions{waits: map[int64]int{c.ID: 1}})
	owner.expectCode(http.StatusConflict, "conversation_busy", http.MethodPut, set, body)
	e.svc.SetCLIQuestions(nil)
	e.rt.busyErr = errors.New("no status")
	owner.expect(http.StatusServiceUnavailable, http.MethodPut, set, body)
	e.rt.busyErr = nil
	e.rt.busyHook = func() {
		if _, err := e.db.Exec("UPDATE conversations SET updated_at='2026-01-01T00:00:00.000Z' WHERE id=?", c.ID); err != nil {
			t.Error(err)
		}
	}
	owner.expectCode(http.StatusConflict, "conversation_moved", http.MethodPut, set, body)
	e.rt.busyHook = nil
	if itemsOf(t, owner, ws, "")[c.ID].Completed {
		t.Fatal("a refused change was applied")
	}
}

func TestCompletionCanBeUndoneAndArchiveStillRefusesReplies(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	base := path(ws, fmt.Sprintf("/%d", c.ID))
	owner.expect(http.StatusNoContent, http.MethodPut, base+"/completion", completion(c, true))
	owner.expect(http.StatusNoContent, http.MethodPut, base+"/completion", completion(c, false))
	if itemsOf(t, owner, ws, "")[c.ID].Completed {
		t.Fatal("reopen left completion set")
	}
	owner.expect(http.StatusNoContent, http.MethodPut, base+"/completion", completion(c, true))
	owner.expect(http.StatusAccepted, http.MethodPost, base+"/messages", map[string]any{"content": "continue"})
	if itemsOf(t, owner, ws, "")[c.ID].Completed {
		t.Fatal("owner reply left completion set")
	}
	owner.expect(http.StatusOK, http.MethodPatch, base, map[string]any{"archived": true})
	owner.expectCode(http.StatusConflict, "conversation_archived", http.MethodPut, base+"/completion", completion(c, true))
	owner.expectCode(http.StatusConflict, "conversation_archived", http.MethodPost, base+"/messages", map[string]any{"content": "refused"})
}

func TestCompletionRechecksMembershipAfterTheRuntimeRead(t *testing.T) {
	e := newEnv(t, false)
	admin, ws := e.setup()
	owner := e.invite(admin, ws, "another@example.com")
	c := owner.create(ws, nil)
	e.rt.busyHook = func() {
		if _, err := e.db.Exec("DELETE FROM memberships WHERE workspace_id=? AND user_id=?", ws, owner.id); err != nil {
			t.Error(err)
		}
	}
	owner.expect(http.StatusNotFound, http.MethodPut, path(ws, fmt.Sprintf("/%d/completion", c.ID)), completion(c, true))
	var completed bool
	if err := e.db.QueryRow("SELECT completed FROM conversations WHERE id=?", c.ID).Scan(&completed); err != nil || completed {
		t.Fatalf("after losing membership completed=%v err=%v", completed, err)
	}
}

func TestCompletionSurvivesLateSettlementAndOriginRetry(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := e.agentID(c.ID)
	if err := e.svc.recordSubmission(t.Context(), c.ID, agent, 7); err != nil {
		t.Fatal(err)
	}
	current := itemsOf(t, owner, ws, "")[c.ID].Conversation
	owner.expect(http.StatusNoContent, http.MethodPut, path(ws, fmt.Sprintf("/%d/completion", c.ID)), completion(current, true))
	if err := e.svc.touch(t.Context(), c.ID, agent, false); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.recordSubmission(t.Context(), c.ID, agent, 7); err != nil {
		t.Fatal(err)
	}
	if !itemsOf(t, owner, ws, "")[c.ID].Completed {
		t.Fatal("a late update reopened the conversation")
	}
	if err := e.svc.recordSubmission(t.Context(), c.ID, agent, 8); err != nil {
		t.Fatal(err)
	}
	if itemsOf(t, owner, ws, "")[c.ID].Completed {
		t.Fatal("a new submission left completion set")
	}
}

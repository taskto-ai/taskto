package conversations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func completion(c Conversation, value bool) map[string]any {
	return map[string]any{"created_at": c.CreatedAt, "updated_at": c.UpdatedAt, "completion_version": c.CompletionSeq, "completed": value}
}

func seenNow(t *testing.T, u *client, ws, id int64) Conversation {
	t.Helper()
	return itemsOf(t, u, ws, "")[id].Conversation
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
	owner.expect(http.StatusNoContent, http.MethodPut, base+"/completion", completion(seenNow(t, owner, ws, c.ID), false))
	if itemsOf(t, owner, ws, "")[c.ID].Completed {
		t.Fatal("reopen left completion set")
	}
	owner.expect(http.StatusNoContent, http.MethodPut, base+"/completion", completion(seenNow(t, owner, ws, c.ID), true))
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
	if err := e.svc.recordSubmission(t.Context(), c.ID, agent, 7, true); err != nil {
		t.Fatal(err)
	}
	current := itemsOf(t, owner, ws, "")[c.ID].Conversation
	owner.expect(http.StatusNoContent, http.MethodPut, path(ws, fmt.Sprintf("/%d/completion", c.ID)), completion(current, true))
	if err := e.svc.touch(t.Context(), c.ID, agent, false); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.recordSubmission(t.Context(), c.ID, agent, 7, true); err != nil {
		t.Fatal(err)
	}
	if !itemsOf(t, owner, ws, "")[c.ID].Completed {
		t.Fatal("a late update reopened the conversation")
	}
	if err := e.svc.recordSubmission(t.Context(), c.ID, agent, 8, true); err != nil {
		t.Fatal(err)
	}
	if itemsOf(t, owner, ws, "")[c.ID].Completed {
		t.Fatal("a new submission left completion set")
	}
}

func TestCompletionCannotLandWhileAStartIsSubmitting(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.svc.admitLimit = 50 * time.Millisecond
	var status int
	var code string
	e.rt.onSubmit = func() {
		var id int64
		if err := e.db.QueryRow(`SELECT id FROM conversations WHERE origin = ?`, claimedKey).Scan(&id); err != nil {
			t.Error(err)
			return
		}
		rec := owner.do(http.MethodPut, path(ws, fmt.Sprintf("/%d/completion", id)), completion(seenNow(t, owner, ws, id), true))
		status = rec.Code
		code = rec.Body.String()
	}
	started, err := e.svc.Start(context.Background(), claimedStart(owner, ws))
	if err != nil {
		t.Fatal(err)
	}
	if status != http.StatusConflict {
		t.Fatalf("completion while a turn was being submitted = %d %s, want 409", status, code)
	}
	if seenNow(t, owner, ws, started.Conversation.ID).Completed {
		t.Fatal("the conversation completed during its own start")
	}
}

func TestCompletionSurvivesRetriedSendsStartsAndNotes(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	base := path(ws, fmt.Sprintf("/%d", c.ID))
	owner.expect(http.StatusAccepted, http.MethodPost, base+"/messages", map[string]any{"content": "once", "request_id": "same"})
	e.svc.background.Wait()
	owner.expect(http.StatusAccepted, http.MethodPost, base+"/notes", map[string]any{"content": "note", "request_id": "same-note"})
	owner.expect(http.StatusNoContent, http.MethodPut, base+"/completion", completion(seenNow(t, owner, ws, c.ID), true))
	done := seenNow(t, owner, ws, c.ID)
	owner.expect(http.StatusAccepted, http.MethodPost, base+"/messages", map[string]any{"content": "once", "request_id": "same"})
	owner.expect(http.StatusAccepted, http.MethodPost, base+"/notes", map[string]any{"content": "note", "request_id": "same-note"})
	after := seenNow(t, owner, ws, c.ID)
	if !after.Completed || after.UpdatedAt != done.UpdatedAt {
		t.Fatalf("a retried send or note changed a completed conversation: %+v then %+v", done, after)
	}
	owner.expect(http.StatusAccepted, http.MethodPost, base+"/notes", map[string]any{"content": "new note", "request_id": "other-note"})
	if seenNow(t, owner, ws, c.ID).Completed {
		t.Fatal("a new note left the conversation completed")
	}

	started, err := e.svc.Start(t.Context(), claimedStart(owner, ws))
	if err != nil {
		t.Fatal(err)
	}
	id := started.Conversation.ID
	if _, err := e.db.Exec(`UPDATE conversations SET origin_submission = NULL WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the started conversation to complete", func() bool {
		return owner.do(http.MethodPut, path(ws, fmt.Sprintf("/%d/completion", id)), completion(seenNow(t, owner, ws, id), true)).Code == http.StatusNoContent
	})
	done = seenNow(t, owner, ws, id)
	if _, err := e.svc.Start(t.Context(), claimedStart(owner, ws)); err != nil {
		t.Fatal(err)
	}
	if after = seenNow(t, owner, ws, id); !after.Completed || after.UpdatedAt != done.UpdatedAt {
		t.Fatalf("a retried start after a lost answer changed a completed conversation: %+v then %+v", done, after)
	}
}

func TestACompletionMadeBeforeAReopenIsRefused(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	set := path(ws, fmt.Sprintf("/%d/completion", c.ID))
	owner.expect(http.StatusNoContent, http.MethodPut, set, completion(c, true))
	owner.expect(http.StatusNoContent, http.MethodPut, set, completion(seenNow(t, owner, ws, c.ID), false))
	owner.expectCode(http.StatusConflict, "conversation_moved", http.MethodPut, set, completion(c, true))
	if seenNow(t, owner, ws, c.ID).Completed {
		t.Fatal("a delayed completion overwrote a newer reopen")
	}
	owner.expect(http.StatusBadRequest, http.MethodPut, set, map[string]any{"completed": true, "created_at": c.CreatedAt, "updated_at": c.UpdatedAt})
}

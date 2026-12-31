package conversations

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

const accountSecret = "the mail said zanzibar"

func (e *env) turnAccountToolsOn(id int64) {
	e.t.Helper()
	if _, err := e.db.Exec(`UPDATE conversations SET account_tools = 'on' WHERE id = ?`, id); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) holdsAccountContent(id int64) bool {
	e.t.Helper()
	held, err := HoldsAccountContent(e.t.Context(), e.db, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return held
}

func (l linkEnv) inputs(c Conversation) int {
	l.t.Helper()
	l.rt.mu.Lock()
	defer l.rt.mu.Unlock()
	return len(l.rt.inputs[c.agentIDForTest(l.t, l.env)])
}

func (l linkEnv) refusedLink(c *client, current Conversation, content string) {
	l.t.Helper()
	rec := c.do(http.MethodPost, path(l.ws, fmt.Sprintf("/%d/messages", current.ID)), map[string]any{"content": content})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"conversation_account_link"`) || strings.Contains(rec.Body.String(), "zanzibar") {
		l.t.Fatalf("the link = %d %s", rec.Code, rec.Body)
	}
	if n := l.inputs(current); n != 0 {
		l.t.Fatalf("%d messages reached the agent", n)
	}
}

func TestAChatWithAccountContentCantBeLinked(t *testing.T) {
	l, owner := newLinkEnv(t)
	mail := l.withTranscript(owner, "Mail", accountSecret)
	plain := l.withTranscript(owner, "Plain", "the plan")
	l.turnAccountToolsOn(mail.ID)
	if !l.markAccountContent(mail, owner.id) {
		t.Fatal("not marked")
	}
	current := owner.create(l.ws, nil)
	l.refusedLink(owner, current, "see "+l.link(mail.ID))
	l.refusedLink(owner, current, fmt.Sprintf("see %s and %s", l.link(plain.ID), l.link(mail.ID)))
	l.turnAccountToolsOn(current.ID)
	l.markAccountContent(current, owner.id)
	l.refusedLink(owner, current, "from one to the other: "+l.link(mail.ID))
	l.send(owner, current, "see "+l.link(plain.ID))
	if in := l.lastInput(current); !strings.Contains(in.Content, "the plan") {
		t.Fatalf("a chat with no mail in it: %q", in.Content)
	}
}

func TestALinkToAnotherPersonsMailChatSaysNothingOfIt(t *testing.T) {
	l, owner := newLinkEnv(t)
	other := l.invite(owner, l.ws, "other@example.com")
	theirs := l.withTranscript(other, "Theirs", accountSecret)
	l.turnAccountToolsOn(theirs.ID)
	l.markAccountContent(theirs, other.id)
	reply := l.send(owner, owner.create(l.ws, nil), "see "+l.link(theirs.ID))
	if fmt.Sprint(reply.Skipped) != fmt.Sprint([]LinkSkip{{theirs.ID, skipUnavailable}}) {
		t.Fatalf("skipped = %+v", reply.Skipped)
	}
}

func TestAFirstMailResultWhileALinkIsReadRefusesTheLink(t *testing.T) {
	l, owner := newLinkEnv(t)
	mail := l.withTranscript(owner, "Mail", accountSecret)
	l.turnAccountToolsOn(mail.ID)
	current := owner.create(l.ws, nil)
	agent := mail.agentIDForTest(t, l.env)
	l.rt.mu.Lock()
	l.rt.onMessages = func(conv int64) {
		if conv != agent {
			return
		}
		done := make(chan error)
		go func() {
			_, err := MarkAccountContent(context.Background(), l.db, Principal{Conversation: mail.ID, Workspace: l.ws, User: owner.id}, allowRelease)
			done <- err
		}()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	l.rt.mu.Unlock()
	l.refusedLink(owner, current, "see "+l.link(mail.ID))
	if !l.holdsAccountContent(mail.ID) {
		t.Fatal("not marked while the link was read")
	}
}

func (f *childEnv) markParent() {
	f.t.Helper()
	f.turnAccountToolsOn(f.p.Conversation)
	if marked, err := MarkAccountContent(f.t.Context(), f.db, f.p, allowRelease); err != nil || !marked {
		f.t.Fatal(marked, err)
	}
}

func (f *childEnv) conversationOf(agent int64) Conversation {
	f.t.Helper()
	var id int64
	if err := f.db.QueryRow(`SELECT id FROM conversations WHERE agent_id = ?`, agent).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return Conversation{ID: id, WorkspaceID: f.p.Workspace}
}

func (f *childEnv) isHeldLikeItsParent(c Conversation) {
	f.t.Helper()
	var ownerOnly bool
	var permissions string
	if err := f.db.QueryRow(`SELECT owner_only_content, cli_permissions FROM conversations WHERE id = ?`, c.ID).Scan(&ownerOnly, &permissions); err != nil {
		f.t.Fatal(err)
	}
	if !f.holdsAccountContent(c.ID) || !ownerOnly || permissions != "ask" {
		f.t.Fatalf("the child: held %v, owner only %v, %s", f.holdsAccountContent(c.ID), ownerOnly, permissions)
	}
	if _, err := f.svc.OwnTranscript(f.t.Context(), f.p.Workspace, f.p.User, c.ID); err == nil {
		f.t.Fatal("a token reads the child")
	}
}

func TestAChildOfAChatWithAccountContentIsHeldLikeItsParent(t *testing.T) {
	f := newChildEnv(t)
	f.markParent()
	f.delegate()
	id := f.open("one")
	f.tick()
	agent := f.expect(id, "running")
	child := f.conversationOf(agent)
	f.isHeldLikeItsParent(child)
	f.finish(agent)
	f.tick()
	if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "adopt", ChildAction{ID: id, Round: 1}); err != nil {
		t.Fatal(err)
	}
	f.isHeldLikeItsParent(child)
	f.owner.expect(http.StatusConflict, http.MethodPatch, path(f.p.Workspace, fmt.Sprintf("/%d", child.ID)), map[string]any{"cli_permissions": "allow_all"})
	current := f.owner.create(f.p.Workspace, nil)
	linkEnv{f.env, f.p.Workspace}.refusedLink(f.owner, current, fmt.Sprintf("see /w/%d/conversations/%d", f.p.Workspace, child.ID))
}

func TestTextTheAgentSendsAnOpenChildCarriesTheMark(t *testing.T) {
	for _, op := range []string{"send", "rename"} {
		t.Run(op, func(t *testing.T) {
			f := newChildEnv(t)
			f.delegate()
			id := f.open("one")
			f.tick()
			agent := f.expect(id, "running")
			child := f.conversationOf(agent)
			f.finish(agent)
			f.tick()
			if f.holdsAccountContent(child.ID) {
				t.Fatal("held before any mail was read")
			}
			f.markParent()
			if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, op, ChildAction{ID: id, Round: 1, Text: accountSecret}); err != nil {
				t.Fatal(err)
			}
			f.isHeldLikeItsParent(child)
		})
	}
}

func TestAnAnswerFromTheAgentCarriesTheMark(t *testing.T) {
	f := newChildEnv(t)
	id, agent := f.askedQuestion()
	child := f.conversationOf(agent)
	f.markParent()
	if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "answer", ChildAction{ID: id, Round: 1, Text: accountSecret}); err != nil {
		t.Fatal(err)
	}
	f.isHeldLikeItsParent(child)
}

func TestContinuingAChatKeepsItsAccountContent(t *testing.T) {
	a := newAttemptEnv(t)
	a.turnAccountToolsOn(a.c.ID)
	a.markAccountContent(a.c, a.owner.id)
	if rec := a.continueOnBackup(); rec.code != http.StatusAccepted {
		t.Fatalf("continue = %d %s", rec.code, rec.body)
	}
	if !a.holdsAccountContent(a.c.ID) || a.count(`SELECT count(*) FROM conversations WHERE owner_id = ?`, a.owner.id) != 1 {
		t.Fatal("the mark was lost, or the text went to another chat")
	}
}

func TestAChatWithAccountContentIsNeitherSharedNorCopied(t *testing.T) {
	l, owner := newLinkEnv(t)
	other := l.invite(owner, l.ws, "other@example.com")
	mail := l.withTranscript(owner, "Mail", accountSecret)
	l.turnAccountToolsOn(mail.ID)
	l.markAccountContent(mail, owner.id)
	for who, c := range map[string]*client{"the owner": owner, "another person": other} {
		rec := c.do(http.MethodPost, path(l.ws, fmt.Sprintf("/%d/copy", mail.ID)), map[string]any{})
		if rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
			t.Errorf("a copy for %s = %d %s", who, rec.Code, rec.Body)
		}
	}
	if n := l.count(`SELECT count(*) FROM conversations`); n != 1 {
		t.Fatalf("%d conversations", n)
	}
}

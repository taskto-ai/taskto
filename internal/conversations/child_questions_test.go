package conversations

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/notifications"
)

func (f *childEnv) childQuestions() []notifications.Notice {
	f.t.Helper()
	asked, err := f.svc.ChildQuestions(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	return asked
}

func (f *childEnv) questionWaits(user int64, ref notifications.Ref) bool {
	f.t.Helper()
	waits, err := f.svc.ChildQuestionWaits(f.t.Context(), f.db, user, ref)
	if err != nil {
		f.t.Fatal(err)
	}
	return waits
}

func (f *childEnv) parentOf(user, chat int64) int64 {
	f.t.Helper()
	parent, err := f.svc.ParentOf(f.t.Context(), f.db, user, chat)
	if err != nil {
		f.t.Fatal(err)
	}
	return parent
}

func TestTheOwnersListSaysThatACodingChildWaitsForPermissionAndOnWhichAccount(t *testing.T) {
	f := newCodingEnv(t)
	id := f.runningCodingChild(f.choose())
	chat := f.childChat(id).ID
	asked := &askedQuestions{waits: map[int64]int{chat: 1}}
	f.svc.SetCLIQuestions(asked)
	f.rt.busy = map[int64]bool{f.expect(id, "running"): true}

	if c := f.family().Children[0]; c.State != childAsksToAct || c.Question != nil || c.CLI != "claude" || c.Account != f.handle(f.owner.id) {
		t.Fatalf("the owner's list has %+v", c)
	}
	if items := itemsOf(t, f.owner, f.p.Workspace, ""); items[f.p.Conversation].PendingQuestions != 1 || items[chat].PendingQuestions != 1 {
		t.Fatalf("the conversations' list has %+v", items)
	}

	forAgent, err := f.svc.Children(t.Context(), f.p, []int64{id})
	if err != nil {
		t.Fatal(err)
	}
	if c := forAgent.Children[0]; c.Account != "" || c.State != "running" {
		t.Fatalf("the parent agent got %+v", c)
	}
	asked.hang = true
	soon, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if f.svc.MarkPermissionWaits(soon, f.p, forAgent); forAgent.Children[0].State != "running" {
		t.Fatalf("a worker that doesn't answer made it %s", forAgent.Children[0].State)
	}
	asked.hang = false
	if f.svc.MarkPermissionWaits(t.Context(), f.p, forAgent); forAgent.Children[0].State != childAsksToAct {
		t.Fatalf("the parent agent isn't told: %s", forAgent.Children[0].State)
	}

	asked.waits[chat] = 0
	if c := f.family().Children[0]; c.State != "running" {
		t.Fatalf("an answered request still waits: %+v", c)
	}
}

func TestAChildsQuestionIsTheOwnersOnlyAfterTheParentsTurn(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	id := f.open("a")
	f.tick()
	agent := f.expect(id, "running")
	p, err := PrincipalOf(t.Context(), f.db, f.childChat(id).ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AskParent(t.Context(), p, ChildQuestion{Text: "Which?"}); err != nil {
		t.Fatal(err)
	}
	f.finish(agent)
	f.tick()
	if c := f.family().Children[0]; c.State != childAsksOwner {
		t.Fatalf("child %+v", c)
	}
	if asked := f.childQuestions(); len(asked) != 0 {
		t.Fatalf("told while the parent agent may still answer: %+v", asked)
	}
	f.finish(f.p.AgentConversation)
	f.tick()
	asked := f.childQuestions()
	want := notifications.Notice{Kind: notifications.KindQuestion, UserID: f.owner.id, WorkspaceID: f.p.Workspace, DedupeKey: fmt.Sprintf("child:%d:1", id),
		Ref: notifications.Ref{Conversation: f.p.Conversation, ConversationRuntime: f.p.AgentConversation, Child: id, Run: 1}}
	if len(asked) != 1 || asked[0] != want {
		t.Fatalf("asked %+v, want %+v", asked, want)
	}
}

func TestAChildsQuestionWaitsOnlyForItsOwnerAndOnlyWhileItCanBeAnswered(t *testing.T) {
	answer := func(f *childEnv, id int64) {
		f.owner.expect(204, "POST", f.endpoint("children/answer"), ChildAction{ID: id, Round: 1, Text: "Blue"})
	}
	reader := func(f *childEnv) int64 { return f.invite(f.owner, f.p.Workspace, "reader@example.com").id }
	share := func(f *childEnv, chat int64) {
		f.exec("INSERT INTO conversation_members (conversation_id,user_id,role,added_by) VALUES (?,?,'viewer',?)", chat, reader(f), f.owner.id)
	}
	for name, end := range map[string]func(f *childEnv, id int64){
		"answered": answer,
		"stopped": func(f *childEnv, id int64) {
			f.owner.expect(204, "POST", f.endpoint("children/stop"), ChildAction{ID: id, Round: 1})
		},
		"all stopped": func(f *childEnv, _ int64) { f.stop() },
		"child trashed": func(f *childEnv, id int64) {
			f.exec("UPDATE conversations SET trashed_at=1 WHERE id=?", f.childChat(id).ID)
		},
		"parent archived": func(f *childEnv, _ int64) {
			f.exec("UPDATE conversations SET archived_at=CURRENT_TIMESTAMP WHERE id=?", f.p.Conversation)
		},
		"parent shared": func(f *childEnv, _ int64) { share(f, f.p.Conversation) },
		"child shared":  func(f *childEnv, id int64) { share(f, f.childChat(id).ID) },
		"space lost":    func(f *childEnv, _ int64) { f.exec("DELETE FROM space_members WHERE space_id=?", f.space) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newChildEnv(t)
			if name == "space lost" {
				f.sharedSpace()
			}
			id, _ := f.askedQuestion()
			asked := f.childQuestions()
			if len(asked) != 1 {
				t.Fatalf("asked %+v", asked)
			}
			ref := asked[0].Ref
			next := ref
			next.Run++
			if !f.questionWaits(f.owner.id, ref) || f.questionWaits(f.owner.id+1, ref) || f.questionWaits(f.owner.id, next) {
				t.Fatal("the question doesn't wait for its owner alone")
			}
			end(f, id)
			if f.questionWaits(f.owner.id, ref) || len(f.childQuestions()) != 0 {
				t.Fatal("the question still waits")
			}
		})
	}
}

func TestAQuestionThatIsGoneSaysSoInsteadOfFailing(t *testing.T) {
	f := newChildEnv(t)
	id, _ := f.askedQuestion()
	answer := f.endpoint("children/answer")
	other := f.invite(f.owner, f.p.Workspace, "other@example.com")
	refusal := func(status int, who *client, a ChildAction) apierr.Code {
		t.Helper()
		return decode[struct {
			Code apierr.Code `json:"code"`
		}](t, who.expect(status, "POST", answer, a)).Code
	}
	refusal(http.StatusNotFound, other, ChildAction{ID: id, Round: 1, Text: "Blue"})
	other.expect(http.StatusNotFound, "GET", f.endpoint("children"), nil)
	if code := refusal(http.StatusBadRequest, f.owner, ChildAction{ID: id, Round: 1, Text: " "}); code != apierr.CodeBadRequest {
		t.Fatalf("an empty answer is %s", code)
	}
	f.owner.expect(http.StatusNoContent, "POST", answer, ChildAction{ID: id, Round: 1, Text: "Blue"})
	for name, a := range map[string]ChildAction{"answered": {ID: id, Round: 1, Text: "Red"}, "unknown": {ID: id + 100, Round: 1, Text: "Red"}} {
		if code := refusal(http.StatusConflict, f.owner, a); code != apierr.CodeChildQuestionGone {
			t.Errorf("%s: the refusal is %s", name, code)
		}
	}
}

func TestAViewerOfTheParentIsRefusedItsChildren(t *testing.T) {
	f := newChildEnv(t)
	id, _ := f.askedQuestion()
	viewer := f.invite(f.owner, f.p.Workspace, "viewer@example.com")
	f.exec("INSERT INTO conversation_members (conversation_id,user_id,role,added_by) VALUES (?,?,'viewer',?)", f.p.Conversation, viewer.id, f.owner.id)
	viewer.expect(http.StatusOK, "GET", path(f.p.Workspace, fmt.Sprintf("/%d", f.p.Conversation)), nil)
	for method, route := range map[string]string{"GET": "children", "POST": "children/answer"} {
		if rec := viewer.do(method, f.endpoint(route), ChildAction{ID: id, Round: 1, Text: "Blue"}); rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d %s", method, route, rec.Code, rec.Body)
		}
	}
}

func TestTheParentOfAChildIsFoundForItsOwnerWhileItIsManaged(t *testing.T) {
	f := newChildEnv(t)
	id, _ := f.askedQuestion()
	chat := f.childChat(id).ID
	if got := f.parentOf(f.owner.id, chat); got != f.p.Conversation {
		t.Fatalf("parent %d, want %d", got, f.p.Conversation)
	}
	if got := f.parentOf(f.owner.id+1, chat); got != 0 {
		t.Fatalf("another person got the parent %d", got)
	}
	if got := f.parentOf(f.owner.id, f.p.Conversation); got != 0 {
		t.Fatalf("the parent has the parent %d", got)
	}
	reader := f.invite(f.owner, f.p.Workspace, "reader@example.com")
	for name, change := range map[string][2]string{
		"an adopted": {"UPDATE conversation_children SET disposition='adopted'", "UPDATE conversation_children SET disposition=''"},
		"a trashed":  {fmt.Sprintf("UPDATE conversations SET trashed_at=1 WHERE id=%d", chat), "UPDATE conversations SET trashed_at=NULL"},
		"a shared": {fmt.Sprintf("INSERT INTO conversation_members (conversation_id,user_id,role,added_by) VALUES (%d,%d,'viewer',%d)", chat, reader.id, f.owner.id),
			"DELETE FROM conversation_members"},
	} {
		f.exec(change[0])
		if got := f.parentOf(f.owner.id, chat); got != 0 {
			t.Errorf("%s child still has the parent %d", name, got)
		}
		f.exec(change[1])
		if got := f.parentOf(f.owner.id, chat); got != f.p.Conversation {
			t.Fatalf("after %s child was put back its parent is %d", name, got)
		}
	}
}

func (e *turnEnv) child(provider string, waiting bool) int64 {
	e.t.Helper()
	e.exec("INSERT INTO conversation_delegations (parent_id, recorded) VALUES (?, 1)", e.c.ID)
	e.exec(`INSERT INTO conversation_children (parent_id, owner_id, workspace_id, parent_agent, request_key, fingerprint, space_id, generation, folder, title, prompt, provider, model, effort, state, delegation, waiting, question)
		SELECT ?, ?, ?, ?, 'k', x'00', 1, 1, '', 'Child', '', ?, 'm', '', 'running', max(id), ?, iif(?, '{"text":"Which?"}', '') FROM conversation_delegations`,
		e.c.ID, e.owner.id, e.ws, e.agent, provider, waiting, waiting)
	var chat int64
	if err := e.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, origin, origin_kind)
		SELECT ?, ?, 9001, 'Child', 'child:' || max(id), 'child' FROM conversation_children RETURNING id`, e.ws, e.owner.id).Scan(&chat); err != nil {
		e.t.Fatal(err)
	}
	return chat
}

func TestALongTurnThatEndsWhileAChildWaitsForTheOwnerIsNotToldTwice(t *testing.T) {
	for name, c := range map[string]struct {
		provider string
		waiting  bool
		requests int
		handOver bool
		want     []string
	}{
		"a child asks for information": {provider: "script", waiting: true},
		"a coding child asks to act":   {provider: "cli-claude", requests: 1},
		"a coding child just works":    {provider: "cli-claude", want: []string{"conversation_finished finished"}},
		"a child just works":           {provider: "script", want: []string{"conversation_finished finished"}},
		"the browser is handed over":   {provider: "script", waiting: true, handOver: true, want: []string{"conversation_browser"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			sub := e.send(e.owner)
			chat := e.child(c.provider, c.waiting)
			e.svc.SetCLIQuestions(&askedQuestions{waits: map[int64]int{chat: c.requests}})
			if c.handOver {
				e.handOver()
			}
			e.end(turnDone, 5*time.Minute, sub)
			e.look()
			e.want(c.want...)
		})
	}
}

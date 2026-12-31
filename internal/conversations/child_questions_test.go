package conversations

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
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
		if rec := viewer.do(method, f.endpoint(route), ChildAction{ID: id, Round: 1, Text: "Blue"}); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s = %d %s", method, route, rec.Code, rec.Body)
		}
	}
}

func TestTheParentOfAChildIsFoundForItsOwnerOnlyWhileItsCodingRoundRuns(t *testing.T) {
	f := newCodingEnv(t)
	id := f.runningCodingChild(f.choose())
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
		"a finished":     {"UPDATE conversation_children SET state='done'", "UPDATE conversation_children SET state='running'"},
		"a stopping":     {"UPDATE conversation_children SET state='stopping'", "UPDATE conversation_children SET state='running'"},
		"a server model": {"UPDATE conversation_children SET provider='script'", "UPDATE conversation_children SET provider='cli-claude'"},
		"an adopted":     {"UPDATE conversation_children SET disposition='adopted'", "UPDATE conversation_children SET disposition=''"},
		"a trashed":      {fmt.Sprintf("UPDATE conversations SET trashed_at=1 WHERE id=%d", chat), "UPDATE conversations SET trashed_at=NULL"},
		"a shared": {fmt.Sprintf("INSERT INTO conversation_members (conversation_id,user_id,role,added_by) VALUES (%d,%d,'viewer',%d)", chat, reader.id, f.owner.id),
			"DELETE FROM conversation_members"},
	} {
		f.exec(change[0])
		if got := f.parentOf(f.owner.id, chat); got != 0 {
			t.Errorf("%s child still has the parent %d", name, got)
		}
		f.exec(change[1])
		f.exec("UPDATE conversation_children SET state='running'")
		if got := f.parentOf(f.owner.id, chat); got != f.p.Conversation {
			t.Fatalf("after %s child was put back its parent is %d", name, got)
		}
	}
}

func TestASlowChildDoesNotHideWhatAnotherAsks(t *testing.T) {
	const slow, asks = 1, 40
	e := newEnv(t, false)
	var now, most atomic.Int64
	asked := &askedQuestions{slow: map[int64]bool{slow: true}, waits: map[int64]int{asks: 1}, onAsk: func() {
		most.Store(max(most.Load(), now.Add(1)))
		time.Sleep(time.Millisecond)
		now.Add(-1)
	}}
	e.svc.SetCLIQuestions(asked)
	family := Family{}
	for chat := int64(slow); chat <= asks; chat++ {
		family.Children = append(family.Children, ChildStatus{Conversation: chat, CLI: "claude", State: "running"})
	}
	soon, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	e.svc.MarkPermissionWaits(soon, Principal{User: 1}, family)
	for _, c := range family.Children {
		want := "running"
		if c.Conversation == asks {
			want = childAsksToAct
		}
		if c.State != want {
			t.Errorf("child %d is %s, want %s", c.Conversation, c.State, want)
		}
	}
	if most.Load() > listLiveWorkers {
		t.Errorf("%d children were asked about at once", most.Load())
	}
}

type turnChild struct {
	provider, request, question string
	waiting                     bool
}

func (e *turnEnv) child(c turnChild) int64 {
	e.t.Helper()
	e.exec("INSERT INTO conversation_delegations (parent_id, request_id, recorded) VALUES (?, ?, 1)", e.c.ID, c.request)
	e.exec(`INSERT INTO conversation_children (parent_id, owner_id, workspace_id, parent_agent, request_key, fingerprint, space_id, generation, folder, title, prompt, provider, model, effort, state, delegation, waiting, question)
		SELECT ?, ?, ?, ?, ?, x'00', 1, 1, '', 'Child', '', ?, 'm', '', 'running', max(id), ?, ? FROM conversation_delegations`,
		e.c.ID, e.owner.id, e.ws, e.agent, c.request, c.provider, c.waiting, c.question)
	var chat int64
	if err := e.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, origin, origin_kind)
		SELECT ?, ?, 9000 + max(id), 'Child', 'child:' || max(id), 'child' FROM conversation_children RETURNING id`, e.ws, e.owner.id).Scan(&chat); err != nil {
		e.t.Fatal(err)
	}
	return chat
}

func (e *turnEnv) sendDelegated(request string) int64 {
	e.t.Helper()
	sub := e.send(e.owner)
	e.turns.lock.Lock()
	defer e.turns.lock.Unlock()
	for i := range e.turns.messages {
		if e.turns.messages[i].ID == e.turns.members[sub] {
			e.turns.messages[i].RequestID = delegateRequestPrefix + request
		}
	}
	return sub
}

func TestALongTurnThatEndsWhileAChildOfItWaitsForTheOwnerIsNotToldTwice(t *testing.T) {
	const which = `{"text":"Which?"}`
	finished := []string{"conversation_finished finished"}
	for name, c := range map[string]struct {
		child    turnChild
		requests int
		handOver bool
		want     []string
	}{
		"a child asks for information":            {child: turnChild{provider: "script", request: "now", question: which, waiting: true}},
		"a question is recorded, not settled yet": {child: turnChild{provider: "script", request: "now", question: which}},
		"a coding child asks to act":              {child: turnChild{provider: "cli-claude", request: "now"}, requests: 1},
		"a coding child just works":               {child: turnChild{provider: "cli-claude", request: "now"}, want: finished},
		"a child just works":                      {child: turnChild{provider: "script", request: "now"}, want: finished},
		"a child of an earlier turn asks":         {child: turnChild{provider: "script", request: "before", question: which, waiting: true}, want: finished},
		"a coding child of an earlier turn asks":  {child: turnChild{provider: "cli-claude", request: "before"}, requests: 1, want: finished},
		"the browser is handed over": {child: turnChild{provider: "script", request: "now", question: which, waiting: true}, handOver: true,
			want: []string{"conversation_browser"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			sub := e.sendDelegated("now")
			chat := e.child(c.child)
			asked := &askedQuestions{waits: map[int64]int{chat: c.requests}, onAsk: func() {
				soon, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				if _, err := e.db.ExecContext(soon, "SELECT 1"); err != nil {
					t.Errorf("the worker was asked while the only database connection was held: %v", err)
				}
			}}
			e.svc.SetCLIQuestions(asked)
			if c.handOver {
				e.handOver()
			}
			e.end(turnDone, 5*time.Minute, sub)
			e.db.SetMaxOpenConns(1)
			e.look()
			e.want(c.want...)
		})
	}
}

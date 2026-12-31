package conversations

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
)

func (f *childEnv) endpoint(s string) string {
	return path(f.p.Workspace, fmt.Sprintf("/%d/%s", f.p.Conversation, s))
}
func (f *childEnv) delegate() int64 {
	f.sends++
	f.sub = decode[SendReply](f.t, f.owner.expect(202, "POST", f.endpoint("messages"), map[string]any{"content": "Open conversations", "delegate": true, "request_id": fmt.Sprintf("d%d", f.sends)})).SubmissionID
	return f.sub
}
func (f *childEnv) open(name string) int64 {
	f.t.Helper()
	id, err := f.svc.OpenChild(f.t.Context(), f.p, f.sub, f.request(name))
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}
func (f *childEnv) family() Family {
	return decode[Family](f.t, f.owner.expect(200, "GET", f.endpoint("children"), nil))
}

func TestDelegationNeedsLiveOwnerRequest(t *testing.T) {
	f := newChildEnv(t)
	refused := func() {
		if _, err := f.svc.OpenChild(t.Context(), f.p, f.sub, f.request("bad")); !errors.Is(err, ErrInactive) {
			t.Fatal(err)
		}
	}
	f.sub = decode[SendReply](t, f.owner.expect(202, "POST", f.endpoint("messages"), map[string]any{"content": "delegate"})).SubmissionID
	refused()
	f.delegate()
	f.open("yes")
	f.stop()
	refused()
	f.tick()
	if f.family().Children[0].State != "stopped" {
		t.Fatal("stop lost")
	}
}

func TestDelegationJoinsOnceAfterQuestion(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	a, b, c := f.open("a"), f.open("b"), f.open("c")
	f.tick()
	agent := f.expect(a, "running")
	var child int64
	if err := f.db.QueryRow("SELECT id FROM conversations WHERE agent_id=?", agent).Scan(&child); err != nil {
		t.Fatal(err)
	}
	p, err := PrincipalOf(t.Context(), f.db, child)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AskParent(t.Context(), p, ChildQuestion{Text: "Which?", Options: []string{"Blue", "Red"}}); err != nil {
		t.Fatal(err)
	}
	f.finish(agent)
	f.finish(f.expect(b, "running"))
	f.finish(f.expect(c, "running"))
	f.finish(f.p.AgentConversation)
	f.tick()
	status := f.family().Children[0]
	if status.State != "needs_you" || status.Question.Text != "Which?" || status.Joined {
		t.Fatal(status)
	}
	f.owner.expect(409, "POST", path(f.p.Workspace, fmt.Sprintf("/%d/messages", child)), map[string]any{"content": "bypass"})
	answer := ChildAction{ID: a, Round: 1, Text: "Blue"}
	f.owner.expect(204, "POST", f.endpoint("children/answer"), answer)
	f.owner.expect(409, "POST", f.endpoint("children/answer"), answer)
	f.enable()
	f.tick()
	f.expect(a, "running")
	inputs := f.rt.inputs[agent]
	if len(inputs) != 2 || inputs[1].Entry == nil || inputs[1].Content != "Blue" || inputs[0].RequestID == inputs[1].RequestID {
		t.Fatal(inputs)
	}
	f.tick()
	f.enable()
	f.tick()
	if f.count("SELECT count(*) FROM conversation_delegations WHERE joined=1") != 1 {
		t.Fatal("expected one join")
	}
	for _, c := range f.family().Children {
		if !c.Joined || c.AnswerEntry != 11 || c.Reply != "finished" || c.State != "done" {
			t.Fatal(c)
		}
	}
}

func TestDelegationPrivateFamily(t *testing.T) {
	f := newChildEnv(t)
	f.sharedSpace()
	f.delegate()
	id := f.open("a")
	f.tick()
	other := f.invite(f.owner, f.p.Workspace, "other@example.com")
	other.expect(404, "GET", f.endpoint("children"), nil)
	p := f.p
	p.Workspace++
	if _, err := f.svc.Children(t.Context(), p, []int64{id}); err == nil {
		t.Fatal("other workspace")
	}
	f.exec("DELETE FROM space_members WHERE space_id=?", f.space)
	if len(f.family().Children) != 0 {
		t.Fatal("lost space was returned")
	}
	if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "rename", ChildAction{ID: id, Round: 1, Text: "test"}); err == nil {
		t.Fatal("renamed after access loss")
	}
}

func TestDelegationActionsStayInParent(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	id := f.open("one")
	f.tick()
	agent := f.expect(id, "running")
	other := f.owner.create(f.p.Workspace, nil)
	p, err := PrincipalOf(t.Context(), f.db, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	a := ChildAction{ID: id, Round: 1, Text: "new"}
	for _, op := range []string{"send", "stop", "answer", "adopt", "conclude", "rename"} {
		if err := f.svc.ActOnChild(t.Context(), p, f.sub, op, a); err == nil {
			t.Fatal(op)
		}
	}
	f.finish(agent)
	f.tick()
	for _, op := range []string{"rename", "send"} {
		if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, op, a); err != nil {
			t.Fatal(err)
		}
	}
	if c := f.family().Children[0]; c.Reply != "" || c.State != "queued" {
		t.Fatal("the earlier round's reply stayed on the resumed job", c)
	}
	f.tick()
	if in := f.rt.inputs[agent][1]; in.Entry != nil || in.Content == a.Text {
		t.Fatal("agent message impersonated owner")
	}
	f.tick()
	a.Round++
	if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "adopt", a); err != nil {
		t.Fatal(err)
	}
	if c := f.family().Children[0]; c.Disposition != "adopted" || c.Title != "new" {
		t.Fatal(c)
	}
}

func (f *childEnv) delegationRows() int {
	return f.count("SELECT count(*) FROM conversation_delegations WHERE parent_id=?", f.p.Conversation)
}

func TestDelegationRequestIDsAreTheirOwnNamespace(t *testing.T) {
	f := newChildEnv(t)
	message := func(status int, id string, extra map[string]any) {
		body := map[string]any{"content": "go", "request_id": id}
		for k, v := range extra {
			body[k] = v
		}
		f.owner.expect(status, "POST", f.endpoint("messages"), body)
	}
	message(202, "R", nil)
	message(202, "R", map[string]any{"delegate": true})
	inputs := f.rt.inputs[f.p.AgentConversation]
	if len(inputs) != 2 || inputs[0].RequestID != "R" || inputs[1].RequestID != "delegate:R" {
		t.Fatal(inputs)
	}
	if f.delegationRows() != 1 {
		t.Fatal("the delegated send was not recorded")
	}
	f.rt.busy = map[int64]bool{f.p.AgentConversation: true}
	message(202, "R", map[string]any{"delegate": true})
	if f.delegationRows() != 1 || len(f.rt.inputs[f.p.AgentConversation]) != 2 {
		t.Fatal("a retry of the delegated send opened another request")
	}
	message(400, "delegate:R", nil)
	message(400, "", map[string]any{"delegate": true})
	f.owner.expect(400, "POST", f.endpoint("notes"), map[string]any{"content": "x", "request_id": "delegate:R"})
}

func TestDelegationCallsBindToTheirOwnRequest(t *testing.T) {
	f := newChildEnv(t)
	first := f.delegate()
	a := f.open("a")
	second := f.delegate()
	b := f.open("b")
	delegation := func(id int64) int64 {
		var d int64
		if err := f.db.QueryRow("SELECT delegation FROM conversation_children WHERE id=?", id).Scan(&d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	if delegation(a) == delegation(b) {
		t.Fatal("the second request's child joined the first request")
	}
	late, err := f.svc.OpenChild(t.Context(), f.p, first, f.request("late"))
	if err != nil || delegation(late) != delegation(a) {
		t.Fatal("a delayed call from the first request did not stay in it", err)
	}
	f.tick()
	f.finish(f.expect(a, "running"))
	f.tick()
	f.expect(a, "done")
	action := ChildAction{ID: a, Round: 1, Text: "more"}
	if err := f.svc.ActOnChild(t.Context(), f.p, second, "send", action); err == nil {
		t.Fatal("the second request acted on the first request's child")
	}
	if err := f.svc.ActOnChild(t.Context(), f.p, first, "send", action); err != nil {
		t.Fatal(err)
	}
}

func TestDelegationRetainsAFixedNumberOfRequests(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	f.open("held")
	for range 40 {
		f.delegate()
	}
	if got := f.delegationRows(); got != retainedDelegations+1 {
		t.Fatal(got)
	}
	if f.count("SELECT count(*) FROM conversation_children WHERE delegation IS NOT NULL") != 1 {
		t.Fatal("a pending job was pruned")
	}
}

func TestDelegationWaitingChildrenFreeTheirSlot(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	a, b, c := f.open("a"), f.open("b"), f.open("c")
	f.tick()
	agent := f.expect(a, "running")
	f.expect(b, "running")
	f.expect(c, "running")
	var child int64
	if err := f.db.QueryRow("SELECT id FROM conversations WHERE agent_id=?", agent).Scan(&child); err != nil {
		t.Fatal(err)
	}
	p, err := PrincipalOf(t.Context(), f.db, child)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AskParent(t.Context(), p, ChildQuestion{Text: "Which?"}); err != nil {
		t.Fatal(err)
	}
	f.finish(agent)
	d := f.open("d")
	f.tick()
	f.tick()
	if f.count("SELECT count(*) FROM conversation_children WHERE waiting=1 AND state='running'") != 1 {
		t.Fatal("the question was lost")
	}
	f.expect(d, "running")
}

func TestDelegationAnswerRefusesOtherMembers(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	a := f.open("a")
	f.tick()
	agent := f.expect(a, "running")
	var child int64
	if err := f.db.QueryRow("SELECT id FROM conversations WHERE agent_id=?", agent).Scan(&child); err != nil {
		t.Fatal(err)
	}
	p, err := PrincipalOf(t.Context(), f.db, child)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AskParent(t.Context(), p, ChildQuestion{Text: "Which?"}); err != nil {
		t.Fatal(err)
	}
	f.finish(agent)
	f.tick()
	other := f.invite(f.owner, f.p.Workspace, "member@example.com")
	other.expect(404, "POST", f.endpoint("children/answer"), ChildAction{ID: a, Round: 1, Text: "Blue"})
	if got := f.family().Children[0]; got.State != "needs_you" || got.Question == nil {
		t.Fatal(got)
	}
	if f.count("SELECT count(*) FROM conversation_children WHERE waiting=1 AND round=1") != 1 {
		t.Fatal("the question did not stay pending")
	}
}

func TestDelegationAbortsTheResumedRoundWhenTheReplyIsLost(t *testing.T) {
	f := newChildEnv(t)
	f.admissionEndsAfterTheRuntimeReturns()
	f.delegate()
	id := f.open("a")
	f.tick()
	agent := f.expect(id, "running")
	f.finish(agent)
	f.tick()
	f.expect(id, "done")
	if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "send", ChildAction{ID: id, Round: 1, Text: "again"}); err != nil {
		t.Fatal(err)
	}
	f.runtime.loseReply = true
	f.tick()
	f.runtime.loseReply = false
	if len(f.rt.inputs[agent]) != 2 || f.count("SELECT count(*) FROM conversations WHERE agent_id=? AND origin_submission IS NULL", agent) != 1 {
		t.Fatal("the resumed round was not accepted without a recorded submission")
	}
	f.stop()
	f.tick()
	f.tick()
	f.expect(id, "stopped")
	want := fmt.Sprintf("origin:child:%d:2", id)
	targets := f.rt.targeted[agent]
	if len(targets) == 0 || targets[len(targets)-1] != (agentrt.SubmissionTarget{RequestID: want}) {
		t.Fatal(want, targets)
	}
}

func (f *childEnv) delegateRequest(status int, id string) {
	f.t.Helper()
	f.owner.expect(status, "POST", f.endpoint("messages"), map[string]any{"content": "new prompt", "delegate": true, "request_id": id})
}

func TestDelegationRefusesAMessageSentBeforeTheUpgrade(t *testing.T) {
	f := newChildEnv(t)
	agent := f.p.AgentConversation
	f.rt.inputs[agent] = []agentrt.Input{{Content: "old prompt", RequestID: delegateRequestPrefix + "R"}}
	f.delegateRequest(409, "R")
	if f.delegationRows() != 0 || len(f.rt.inputs[agent]) != 1 {
		t.Fatal("an ordinary message with the delegated id was taken as the delegation")
	}
	if _, err := f.svc.OpenChild(t.Context(), f.p, 1001, f.request("late")); !errors.Is(err, ErrInactive) {
		t.Fatal(err)
	}
}

func TestDelegationRetryOfAPrunedRequestOpensNothing(t *testing.T) {
	f := newChildEnv(t)
	for range retainedDelegations + 2 {
		f.delegate()
	}
	kept := func() string {
		var ids string
		if err := f.db.QueryRow("SELECT group_concat(request_id) FROM (SELECT request_id FROM conversation_delegations ORDER BY id)").Scan(&ids); err != nil {
			t.Fatal(err)
		}
		return ids
	}
	before := kept()
	if f.delegationRows() != retainedDelegations {
		t.Fatal(f.delegationRows())
	}
	f.delegateRequest(409, "d1")
	if kept() != before {
		t.Fatal("a retry of a pruned request changed the retained results")
	}
	f.delegateRequest(202, "d34")
	if kept() != before {
		t.Fatal("a retry of a kept request changed the retained results")
	}
}

func TestDelegationIsRefusedWhenATurnStartsBeforeTheSubmit(t *testing.T) {
	f := newChildEnv(t)
	agent := f.p.AgentConversation
	f.rt.onSubmit = func() { f.rt.busy = map[int64]bool{agent: true} }
	f.delegateRequest(409, "X")
	if f.delegationRows() != 0 || len(f.rt.inputs[agent]) != 0 {
		t.Fatal("the delegated message was queued behind a turn that started first")
	}
}

func TestDelegationRefusesAJobPastItsLimit(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	first := f.open("first")
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?)
INSERT INTO conversation_children (parent_id,owner_id,workspace_id,parent_agent,request_key,fingerprint,space_id,generation,folder,title,prompt,provider,model,effort,delegation,target,state)
SELECT parent_id,owner_id,workspace_id,parent_agent,'copy'||n.i,fingerprint,space_id,generation,'',title,prompt,provider,model,effort,delegation,target,'done' FROM conversation_children, n WHERE id=?`, delegationJobs-1, first)
	count := func() int {
		return f.count("SELECT count(*) FROM conversation_children WHERE delegation IS NOT NULL")
	}
	if count() != delegationJobs {
		t.Fatal(count())
	}
	if _, err := f.svc.OpenChild(t.Context(), f.p, f.sub, f.request("one more")); !errors.Is(err, ErrChildLimit) {
		t.Fatal(err)
	}
	if count() != delegationJobs {
		t.Fatal("a job was added past the limit")
	}
}

func TestDelegationFailedResumedRoundDoesNotShowTheEarlierReply(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	id := f.open("a")
	f.tick()
	agent := f.expect(id, "running")
	f.finish(agent)
	f.tick()
	f.expect(id, "done")
	if f.family().Children[0].Reply != "finished" {
		t.Fatal("the first round's reply was not kept")
	}
	if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "send", ChildAction{ID: id, Round: 1, Text: "again"}); err != nil {
		t.Fatal(err)
	}
	f.runtime.status[agent] = "placed"
	f.tick()
	f.expect(id, "running")
	f.runtime.status[agent] = "unanswered"
	f.tick()
	f.expect(id, "failed")
	if c := f.family().Children[0]; c.Reply != "" || c.State != "failed" {
		t.Fatal("the failed round showed the earlier round's reply", c)
	}
}

func TestDelegationDeletedChildStopsItsLaterRoundByThatRoundsRequest(t *testing.T) {
	f := newChildEnv(t)
	f.admissionEndsAfterTheRuntimeReturns()
	f.delegate()
	id := f.open("a")
	f.tick()
	agent := f.expect(id, "running")
	f.finish(agent)
	f.tick()
	f.expect(id, "done")
	if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "send", ChildAction{ID: id, Round: 1, Text: "again"}); err != nil {
		t.Fatal(err)
	}
	f.runtime.loseReply = true
	f.tick()
	f.runtime.loseReply = false
	f.exec("DELETE FROM conversations WHERE agent_id=?", agent)
	want := fmt.Sprintf("origin:child:%d:2", id)
	if f.count("SELECT count(*) FROM conversation_child_aborts WHERE request_id=?", want) != 1 {
		t.Fatal("the deleted child's abort does not name its second round")
	}
	f.tick()
	targets := f.rt.targeted[agent]
	if len(targets) == 0 || targets[len(targets)-1] != (agentrt.SubmissionTarget{RequestID: want}) {
		t.Fatal(want, targets)
	}
}

func TestDelegationJobIDThroughAnotherConversationIsRefused(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	a := f.open("a")
	f.tick()
	agent := f.expect(a, "running")
	var child int64
	if err := f.db.QueryRow("SELECT id FROM conversations WHERE agent_id=?", agent).Scan(&child); err != nil {
		t.Fatal(err)
	}
	p, err := PrincipalOf(t.Context(), f.db, child)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AskParent(t.Context(), p, ChildQuestion{Text: "Which?"}); err != nil {
		t.Fatal(err)
	}
	f.finish(agent)
	f.tick()
	member := f.invite(f.owner, f.p.Workspace, "member@example.com")
	own := f.owner.create(f.p.Workspace, nil)
	theirs := member.create(f.p.Workspace, nil)
	answer := ChildAction{ID: a, Round: 1, Text: "Blue"}
	f.owner.expect(409, "POST", path(f.p.Workspace, fmt.Sprintf("/%d/children/answer", own.ID)), answer)
	member.expect(409, "POST", path(f.p.Workspace, fmt.Sprintf("/%d/children/answer", theirs.ID)), answer)
	if got := f.family().Children[0]; got.State != "needs_you" || got.Question == nil {
		t.Fatal(got)
	}
}

func TestCallingSubmissionIsTheCallsOwnTurn(t *testing.T) {
	f := newChildEnv(t)
	if _, err := f.svc.CallingSubmission(t.Context(), f.p, nil); !errors.Is(err, ErrInactive) {
		t.Fatal("a call with no run has a calling submission", err)
	}
	ordinary := decode[SendReply](t, f.owner.expect(202, "POST", f.endpoint("messages"), map[string]any{"content": "plain"})).SubmissionID
	if _, err := f.svc.CallingSubmission(t.Context(), f.p, []int64{ordinary}); !errors.Is(err, ErrInactive) {
		t.Fatal("an ordinary turn has a calling submission", err)
	}
	first := f.delegate()
	got, err := f.svc.CallingSubmission(t.Context(), f.p, []int64{first})
	if err != nil || got != first {
		t.Fatal("the delegated turn's submission was not found", got, err)
	}
	f.open("a")
	second := f.delegate()
	if got, err = f.svc.CallingSubmission(t.Context(), f.p, []int64{second}); err != nil || got != second {
		t.Fatal("the second turn's own submission was not found", got, err)
	}
	if got, err = f.svc.CallingSubmission(t.Context(), f.p, []int64{first}); err != nil || got != first {
		t.Fatal("the first turn's own submission was not kept", got, err)
	}
}

func TestLateCallOfAnAbortedTurnChangesNothingUnderTheNextOne(t *testing.T) {
	f := newChildEnv(t)
	first := f.delegate()
	a := f.open("a")
	f.runtime.settled = map[int64]string{first: "aborted"}
	second := f.delegate()
	b := f.open("b")
	children := f.count("SELECT count(*) FROM conversation_children")
	if _, err := f.svc.CallingSubmission(t.Context(), f.p, []int64{first}); !errors.Is(err, ErrInactive) {
		t.Fatal("the aborted turn's call was bound to a turn", err)
	}
	if _, err := f.svc.OpenChild(t.Context(), f.p, first, f.request("late")); !errors.Is(err, ErrInactive) {
		t.Fatal("the aborted turn opened a child", err)
	}
	for _, id := range []int64{a, b} {
		if err := f.svc.ActOnChild(t.Context(), f.p, first, "send", ChildAction{ID: id, Round: 1, Text: "late"}); err == nil {
			t.Fatal("the aborted turn changed a child", id)
		}
	}
	if f.count("SELECT count(*) FROM conversation_children") != children {
		t.Fatal("the aborted turn left a child behind")
	}
	if got, err := f.svc.CallingSubmission(t.Context(), f.p, []int64{second}); err != nil || got != second {
		t.Fatal("the next turn lost its own binding", got, err)
	}
}

func TestFirstCallOfADelegatedTurnBindsBeforeTheSendReturns(t *testing.T) {
	f := newChildEnv(t)
	var calling int64
	var callErr error
	f.runtime.afterSend = func(id int64) {
		calling, callErr = f.svc.CallingSubmission(t.Context(), f.p, []int64{id})
	}
	sub := f.delegate()
	if callErr != nil || calling != sub {
		t.Fatal("the turn's first call arrived before the send returned and was refused", calling, sub, callErr)
	}
	f.open("a")
	if f.count("SELECT count(*) FROM conversation_delegations WHERE submission=?", sub) != 1 {
		t.Fatal("the delegation was not bound once")
	}
}

func TestRefusedDelegatedSendLeavesNoReservation(t *testing.T) {
	f := newChildEnv(t)
	f.rt.inputs[f.p.AgentConversation] = []agentrt.Input{{Content: "old prompt", RequestID: delegateRequestPrefix + "R"}}
	f.delegateRequest(409, "R")
	if f.delegationRows() != 0 {
		t.Fatal("a refused send left a reservation")
	}
}

func TestOrdinaryTurnWithTheDelegatedRequestIDCannotBindAReservation(t *testing.T) {
	f := newChildEnv(t)
	agent := f.p.AgentConversation
	old := agent + 1000
	f.rt.inputs[agent] = []agentrt.Input{{Content: "old prompt", RequestID: delegateRequestPrefix + "R"}}
	f.runtime.requests = map[int64]string{old: delegateRequestPrefix + "R"}
	var callErr error
	boundDuringSend := -1
	f.rt.onSubmit = func() {
		_, callErr = f.svc.CallingSubmission(t.Context(), f.p, []int64{old})
		boundDuringSend = f.count("SELECT count(*) FROM conversation_delegations WHERE submission<>0")
	}
	f.delegateRequest(409, "R")
	if !errors.Is(callErr, ErrInactive) || boundDuringSend != 0 {
		t.Fatal("the ordinary turn's call took the reservation", callErr, boundDuringSend)
	}
	if _, err := f.svc.OpenChild(t.Context(), f.p, old, f.request("late")); !errors.Is(err, ErrInactive) {
		t.Fatal("the ordinary turn opened a child", err)
	}
	if f.delegationRows() != 0 || f.count("SELECT count(*) FROM conversation_children") != 0 || len(f.rt.inputs[agent]) != 1 {
		t.Fatal("the delegation was used by an ordinary turn")
	}
}

func TestRetriedDelegatedSendAfterALostReplyMarksTheConversationUpdated(t *testing.T) {
	f := newChildEnv(t)
	f.admissionEndsAfterTheRuntimeReturns()
	completed := func() int {
		return f.count("SELECT completed FROM conversations WHERE id=?", f.p.Conversation)
	}
	f.exec("UPDATE conversations SET completed=1 WHERE id=?", f.p.Conversation)
	f.runtime.loseReply = true
	f.delegateRequest(503, "R")
	f.runtime.loseReply = false
	if completed() != 1 || f.delegationRows() != 1 {
		t.Fatal("the lost first send changed the conversation or left no reservation", completed(), f.delegationRows())
	}
	f.delegateRequest(202, "R")
	if completed() != 0 {
		t.Fatal("the retry that bound the admitted submission left the conversation complete")
	}
	f.exec("UPDATE conversations SET completed=1 WHERE id=?", f.p.Conversation)
	f.delegateRequest(202, "R")
	if completed() != 1 {
		t.Fatal("a replay that was already recorded changed the conversation")
	}
}

func (f *childEnv) askedQuestion() (a, agent int64) {
	f.t.Helper()
	f.delegate()
	a, b := f.open("a"), f.open("b")
	f.tick()
	agent = f.expect(a, "running")
	var child int64
	if err := f.db.QueryRow("SELECT id FROM conversations WHERE agent_id=?", agent).Scan(&child); err != nil {
		f.t.Fatal(err)
	}
	p, err := PrincipalOf(f.t.Context(), f.db, child)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.svc.AskParent(f.t.Context(), p, ChildQuestion{Text: "Which?", Options: []string{"Blue", "Red"}}); err != nil {
		f.t.Fatal(err)
	}
	f.finish(agent)
	f.finish(f.expect(b, "running"))
	f.finish(f.p.AgentConversation)
	f.tick()
	if status := f.family().Children[0]; status.State != "needs_you" || status.Joined {
		f.t.Fatal(status)
	}
	return a, agent
}

func TestDelegationAnswerRunsWithoutWaitingForTheNextCycle(t *testing.T) {
	f := newChildEnv(t)
	a, agent := f.askedQuestion()
	f.owner.expect(204, "POST", f.endpoint("children/answer"), ChildAction{ID: a, Round: 1, Text: "Blue"})
	f.svc.sched.RunDue(t.Context())
	f.expect(a, "running")
	if inputs := f.rt.inputs[agent]; len(inputs) != 2 || inputs[1].Content != "Blue" {
		t.Fatal(inputs)
	}
}

func TestDelegationJoinsInOnePassOnceTheAnswerIsSent(t *testing.T) {
	f := newChildEnv(t)
	a, _ := f.askedQuestion()
	f.svc.childSettle, f.svc.childLook = 5*time.Second, time.Millisecond
	f.owner.expect(204, "POST", f.endpoint("children/answer"), ChildAction{ID: a, Round: 1, Text: "Blue"})
	f.svc.sched.RunDue(t.Context())
	if f.count("SELECT count(*) FROM conversation_delegations WHERE joined=1") != 1 {
		t.Fatal(f.family().Children)
	}
	for _, c := range f.family().Children {
		if !c.Joined || c.State != "done" {
			t.Fatal(c)
		}
	}
}

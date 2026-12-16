package conversations

import (
	"errors"
	"fmt"
	"testing"
)

func (f *childEnv) endpoint(s string) string {
	return path(f.p.Workspace, fmt.Sprintf("/%d/%s", f.p.Conversation, s))
}
func (f *childEnv) delegate() {
	f.owner.expect(202, "POST", f.endpoint("messages"), map[string]any{"content": "Open conversations", "delegate": true})
}
func (f *childEnv) open(name string) int64 {
	f.t.Helper()
	id, err := f.svc.OpenChild(f.t.Context(), f.p, f.request(name))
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
		if _, err := f.svc.OpenChild(t.Context(), f.p, f.request("bad")); !errors.Is(err, ErrInactive) {
			t.Fatal(err)
		}
	}
	f.owner.expect(202, "POST", f.endpoint("messages"), map[string]any{"content": "delegate"})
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
	if err := f.svc.ActOnChild(t.Context(), f.p, "rename", ChildAction{ID: id, Round: 1, Text: "test"}); err == nil {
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
		if err := f.svc.ActOnChild(t.Context(), p, op, a); err == nil {
			t.Fatal(op)
		}
	}
	f.finish(agent)
	f.tick()
	for _, op := range []string{"rename", "send"} {
		if err := f.svc.ActOnChild(t.Context(), f.p, op, a); err != nil {
			t.Fatal(err)
		}
	}
	f.tick()
	if in := f.rt.inputs[agent][1]; in.Entry != nil || in.Content == a.Text {
		t.Fatal("agent message impersonated owner")
	}
	f.tick()
	a.Round++
	if err := f.svc.ActOnChild(t.Context(), f.p, "adopt", a); err != nil {
		t.Fatal(err)
	}
	if c := f.family().Children[0]; c.Disposition != "adopted" || c.Title != "new" {
		t.Fatal(c)
	}
}

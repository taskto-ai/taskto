package conversations

import (
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
)

func TestDelegationModelAnswerIsNeverAnApproval(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	id := f.open("one")
	f.tick()
	agent := f.expect(id, "running")
	child := f.family().Children[0].Conversation
	q := &fakeQuestions{user: f.p.User, conv: child, q: cliworker.PermissionRequest{ID: "pending"}}
	f.svc.SetCLIQuestions(q)
	p, err := PrincipalOf(t.Context(), f.db, child)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AskParent(t.Context(), p, ChildQuestion{Text: "Which folder?"}); err != nil {
		t.Fatal(err)
	}
	f.finish(agent)
	f.tick()
	if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "answer", ChildAction{ID: id, Round: 1, Text: "Allow pending"}); err != nil {
		t.Fatal(err)
	}
	f.tick()
	if in := f.rt.inputs[agent][1]; in.Entry != nil || !strings.Contains(in.Content, "parent agent") || q.answered != nil {
		t.Fatal("agent text became an owner action")
	}
}

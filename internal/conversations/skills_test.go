package conversations

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
)

type indexCalls struct {
	mu    sync.Mutex
	asked [][2]int64
	text  map[int64]string
}

func (c *indexCalls) index(_ context.Context, workspace, user, conversation int64) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, [2]int64{workspace, user})
	return c.text[user]
}

func (e *env) lastInput(t *testing.T, c Conversation) string {
	t.Helper()
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	inputs := e.rt.inputs[c.agentIDForTest(t, e)]
	return inputs[len(inputs)-1].Skills
}

func TestSendCarriesTheOwnersSkillsAndNoOnesElse(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com")
	calls := &indexCalls{text: map[int64]string{owner.id: "- owner-skill (yours): T. D.\n", member.id: "- member-skill (yours): T. D.\n"}}
	e.svc.SetCapabilities(func(id, agentID int64) string { return fmt.Sprintf("cap-%d-%d", id, agentID) })
	e.svc.SetSkillIndex(calls.index)
	ownersConv, membersConv := owner.create(ws, nil), member.create(ws, nil)

	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", ownersConv.ID)), map[string]any{"content": "hi"})
	member.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", membersConv.ID)), map[string]any{"content": "hi"})

	if got := e.lastInput(t, ownersConv); got != calls.text[owner.id] {
		t.Errorf("the owner's turn carries %q", got)
	}
	if got := e.lastInput(t, membersConv); got != calls.text[member.id] {
		t.Errorf("the member's turn carries %q", got)
	}
	want := [][2]int64{{ws, owner.id}, {ws, member.id}}
	if fmt.Sprint(calls.asked) != fmt.Sprint(want) {
		t.Errorf("the index was asked for %v, want %v", calls.asked, want)
	}
}

func TestEachMessageReadsTheSkillsAgain(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	calls := &indexCalls{text: map[int64]string{owner.id: "first\n"}}
	e.svc.SetCapabilities(func(id, agentID int64) string { return "cap" })
	e.svc.SetSkillIndex(calls.index)
	c := owner.create(ws, nil)
	msgs := path(ws, fmt.Sprintf("/%d/messages", c.ID))

	owner.expect(http.StatusAccepted, http.MethodPost, msgs, map[string]any{"content": "one"})
	calls.mu.Lock()
	calls.text[owner.id] = ""
	calls.mu.Unlock()
	owner.expect(http.StatusAccepted, http.MethodPost, msgs, map[string]any{"content": "two"})

	e.rt.mu.Lock()
	inputs := e.rt.inputs[c.agentIDForTest(t, e)]
	e.rt.mu.Unlock()
	if len(inputs) != 2 || inputs[0].Skills != "first\n" || inputs[1].Skills != "" {
		t.Fatalf("skills of the turns = %q, %q", inputs[0].Skills, inputs[1].Skills)
	}
}

func TestATurnWithoutToolsCarriesNoSkillsItCouldNotRead(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	calls := &indexCalls{text: map[int64]string{owner.id: "listed\n"}}
	e.svc.SetSkillIndex(calls.index)
	c := owner.create(ws, nil)
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hi"})
	if got := e.lastInput(t, c); got != "" || len(calls.asked) != 0 {
		t.Fatalf("no capability: skills %q, asked %v", got, calls.asked)
	}
}

func TestAServerStartedTurnCarriesTheStartingUsersSkillsOnlyWithTools(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	calls := &indexCalls{text: map[int64]string{owner.id: "listed\n"}}
	e.svc.SetCapabilities(func(id, agentID int64) string { return "cap" })
	e.svc.SetSkillIndex(calls.index)
	st := Start{Workspace: workspace, User: owner.id, Origin: Origin{Kind: "app", Key: "skills-1"}, Title: "T", Prompt: "Go.", Tools: true}
	started, err := e.svc.Start(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.lastInput(t, started.Conversation); got != "listed\n" {
		t.Errorf("with tools: %q", got)
	}
	st.Origin.Key, st.Tools = "skills-2", false
	plain, err := e.svc.Start(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.lastInput(t, plain.Conversation); got != "" {
		t.Errorf("without tools: %q", got)
	}
}

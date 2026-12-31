package conversations

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/guidance/guidancetest"
	"taskto.ai/taskto/internal/skills"
)

func TestRealAgentStartWithSalesGuidanceAndNoSkills(t *testing.T) {
	e, a, st := realServerStart(t, "routine-run:330")
	st.AgentProfileID = guidancetest.SaveSales(t, e.db, st.Workspace, st.User)
	st.Prompt = "system"
	st.Tools = true
	store := skills.New(e.db, access.New(e.db, nil))
	store.SetConversationSelection(e.svc.SelectedSkills)
	e.svc.SetSkillIndex(store.Index)
	e.svc.SetCapabilities(func(int64, int64) string { return "cap" })
	started, err := e.svc.Start(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	a.mustHoldOneConversationWithOneTurn(t, started.Submission)
	msgs, err := a.client.Messages(t.Context(), started.Conversation.agentID)
	if err != nil || len(msgs) < 2 {
		t.Fatalf("messages = %v, %v", msgs, err)
	}
	system := msgs[len(msgs)-1].Text
	if !strings.Contains(system, guidancetest.Sales) || !strings.Contains(system, "direct requests take priority") || strings.Contains(system, "read_skill") {
		t.Fatalf("starter without tools = %q", system)
	}
}

func TestStartAndSendUseTheSnapshotWithoutChangingToolAccess(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	guest := e.invite(owner, ws, "guest@example.com")
	profile := guidancetest.SaveSales(t, e.db, ws, owner.id)
	e.svc.SetCapabilities(func(int64, int64) string { return "cap" })
	calls := &indexCalls{text: map[int64]string{owner.id: "- quote (yours): Quote. Prices.\n"}}
	e.svc.SetSkillIndex(calls.index)
	st := Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: "app", Key: "sales"}, AgentProfileID: profile, PromptSpace: 3, Prompt: "Quote ten seats. Use a formal voice."}
	started, err := e.svc.Start(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	l := liveEnv{env: e, owner: owner, ws: ws, conv: started.Conversation}
	first := l.inputs()[0]
	if first.Capability != "" || first.Skills != "" || first.Content != st.Prompt || !strings.Contains(first.Agent, guidancetest.Sales) {
		t.Fatal("guidance changed the request or granted tools")
	}
	if _, err := e.db.Exec("DELETE FROM agent_profiles WHERE id=?", profile); err != nil {
		t.Fatal(err)
	}
	l.say(owner, "Now quote twenty seats.")
	next := l.inputs()[1]
	if next.Agent != first.Agent || next.Capability != "cap" || next.Skills != calls.text[owner.id] {
		t.Fatal("follow-up lost its snapshot or the existing capability")
	}
	l.grant(guest, RoleViewer)
	st.Tools = true
	st.round = 2
	if _, err := e.svc.start(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	if shared := l.inputs()[2]; shared.Agent != "" || shared.Skills != "" {
		t.Fatal("server start disclosed guidance to a reader")
	}
	owner.expect(http.StatusNoContent, http.MethodDelete, l.one(fmt.Sprintf("/members/%d", guest.id)), nil)
	st.round++
	if _, err := e.svc.start(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	if restored := l.inputs()[3]; restored.Agent != first.Agent || restored.Skills != next.Skills {
		t.Fatal("server start lost private guidance after sharing ended")
	}
}

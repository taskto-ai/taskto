package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentrt"
)

func TestStartIsIdempotentAndKeepsOriginPrivate(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	e.svc.capability = func(conversation, agentConversation int64) string {
		return fmt.Sprintf("cap:%d:%d", conversation, agentConversation)
	}
	e.svc.userLanguage = func(context.Context, int64) string { return "pt-BR" }
	e.svc.userToday = func(context.Context, int64) string { return "2027-01-01" }
	st := Start{
		Workspace: workspace,
		User:      owner.id,
		Origin:    Origin{Kind: "app", Key: "app-effect:12", SpaceID: 3, AppID: 5},
		Title:     "Generated report",
		Prompt:    "Summarize this record.",
	}
	first, err := e.svc.Start(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.svc.Start(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	if first.Conversation.ID != second.Conversation.ID || first.Submission != second.Submission {
		t.Fatalf("retry returned %+v, first was %+v", second, first)
	}
	if first.Conversation.Origin == nil || first.Conversation.Origin.Kind != "app" ||
		first.Conversation.Origin.SpaceID != 3 || first.Conversation.Origin.AppID != 5 {
		t.Fatalf("origin = %+v", first.Conversation.Origin)
	}
	if e.rt.created[0] != (agentrt.ModelRef{Provider: "script", ModelID: "script-1"}) || len(e.rt.created) != 1 || len(e.rt.inputs[101]) != 1 {
		t.Fatalf("created=%v inputs=%v", e.rt.created, e.rt.inputs)
	}
	input := e.rt.inputs[first.Conversation.agentID][0]
	if input.RequestID != "origin:app-effect:12" || input.Capability != "" || input.Language != "pt-BR" || input.Today != "2027-01-01" {
		t.Fatalf("input = %+v", input)
	}
	st.Tools = true
	third, err := e.svc.Start(context.Background(), st)
	if err != nil || third.Conversation.ID != first.Conversation.ID {
		t.Fatalf("tools retry = %+v, %v", third, err)
	}
	other := st
	other.Origin.Key = "app-effect:13"
	if _, err := e.svc.Start(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	if len(e.rt.created) != 2 {
		t.Fatalf("created %d runtime conversations, want 2", len(e.rt.created))
	}
	listed := owner.expect(http.StatusOK, http.MethodGet, path(workspace, ""), nil)
	if got := listed.Body.String(); strings.Contains(got, "app-effect:12") {
		t.Fatalf("the private origin key was returned: %s", got)
	}
}

func TestStartSubmitsCapabilityOnlyWhenRequested(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	e.svc.capability = func(conversation, agentConversation int64) string { return "taskto-capability" }
	base := Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "routine", Key: "routine-run:1", RoutineID: 2}}
	started, err := e.svc.Start(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.rt.inputs[101][0].Capability; got != "" {
		t.Fatalf("capability without tools = %q", got)
	}
	base.Origin.Key = "routine-run:2"
	base.Tools = true
	started, err = e.svc.Start(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.rt.inputs[102][0].Capability; got != "taskto-capability" {
		t.Fatalf("capability with tools = %q", got)
	}
	if err := e.svc.Stop(context.Background(), refOf(owner, workspace, base.Origin.Key, started.Conversation)); err != nil {
		t.Fatal(err)
	}
	if e.rt.aborts[102] != 1 {
		t.Fatalf("aborts = %v", e.rt.aborts)
	}
}

func TestStartRequiresActiveMembershipAndUsableModel(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	other := e.workspace()
	base := Start{Workspace: other, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "app", Key: "app-effect:18"}}
	if _, err := e.svc.Start(context.Background(), base); !errors.Is(err, ErrNotMember) {
		t.Fatalf("non-member error = %v", err)
	}
	member := e.invite(owner, workspace, "member@example.com")
	base.Workspace = workspace
	base.Model.Provider = fmt.Sprintf("u%d-personal", member.id)
	base.Model.ModelID = "private-model"
	if _, err := e.svc.Start(context.Background(), base); !errors.Is(err, ErrModelUnknown) {
		t.Fatalf("another user's model error = %v", err)
	}
	base.Model = agentrt.ModelRef{}
	if _, err := e.db.Exec("UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?", owner.id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Start(context.Background(), base); !errors.Is(err, access.ErrDisabled) || errors.Is(err, ErrNotMember) {
		t.Fatalf("disabled user error = %v", err)
	}
	if _, err := e.db.Exec("UPDATE users SET disabled_at = NULL WHERE id = ?", owner.id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec("DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?", workspace, member.id); err != nil {
		t.Fatal(err)
	}
	base.User = member.id
	if _, err := e.svc.Start(context.Background(), base); !errors.Is(err, ErrNotMember) || errors.Is(err, access.ErrDisabled) {
		t.Fatalf("removed member error = %v", err)
	}
}

func TestStartFailsWhenAgentRuntimeIsOff(t *testing.T) {
	e := newEnv(t, true)
	owner, workspace := e.setup()
	_, err := e.svc.Start(context.Background(), Start{
		Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "app", Key: "app-effect:19"},
	})
	if !errors.Is(err, ErrRuntimeOff) || !errors.Is(err, ErrRuntimeDown) {
		t.Fatalf("runtime-off error = %v", err)
	}
}

func TestStartWithTheRuntimeOffKeepsARunWhoseTurnWasAlreadySubmittedRecoverable(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	st := Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "routine", Key: "routine-run:41"}}
	started, err := e.svc.Start(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.agent = nil
	_, err = e.svc.Start(context.Background(), st)
	if !errors.Is(err, ErrRuntimeDown) || errors.Is(err, ErrRuntimeOff) {
		t.Fatalf("a submitted turn with the runtime off: error = %v", err)
	}
	fresh := st
	fresh.Origin.Key = "routine-run:42"
	if _, err := e.svc.Start(context.Background(), fresh); !errors.Is(err, ErrRuntimeOff) {
		t.Fatalf("a fresh run with the runtime off: error = %v", err)
	}
	e.svc.agent = func(context.Context) (Runtime, error) { return e.rt, nil }
	again, err := e.svc.Start(context.Background(), st)
	if err != nil || again.Conversation.ID != started.Conversation.ID || again.Submission != started.Submission {
		t.Fatalf("after the runtime came back: %+v, %v (first %+v)", again, err, started)
	}
}

func TestStartWithTheRuntimeOffKeepsARunWhoseConversationExistsBeforeTheSubmissionWasSaved(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	st := Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "routine", Key: "routine-run:51"}}
	started, err := e.svc.Start(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE conversations SET origin_submission = NULL WHERE id = ?`, started.Conversation.ID); err != nil {
		t.Fatal(err)
	}
	e.svc.agent = nil
	if _, err := e.svc.Start(context.Background(), st); !errors.Is(err, ErrRuntimeDown) || errors.Is(err, ErrRuntimeOff) {
		t.Fatalf("a turn sent before its submission was saved, with the runtime off: error = %v", err)
	}
}

func TestOutcomeWaitsAndReturnsLastAssistantReply(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	started, err := e.svc.Start(context.Background(), Start{
		Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "routine", Key: "routine-run:3"},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.settle = make(chan struct{})
	e.rt.replies[started.Conversation.agentID] = []agentrt.Message{{Role: "assistant", Text: "first"}, {Role: "assistant", Text: "last"}}
	e.rt.mu.Unlock()
	out, err := e.svc.Outcome(context.Background(), refOf(owner, workspace, "routine-run:3", started.Conversation), started.Submission, 5*time.Millisecond)
	if err != nil || out.Settled {
		t.Fatalf("pending outcome = %+v, %v", out, err)
	}
	e.rt.mu.Lock()
	close(e.rt.settle)
	e.rt.settle = nil
	e.rt.mu.Unlock()
	out, err = e.svc.Outcome(context.Background(), refOf(owner, workspace, "routine-run:3", started.Conversation), started.Submission, time.Second)
	if err != nil || !out.Settled || out.Status != "done" || out.Reply != "last" {
		t.Fatalf("settled outcome = %+v, %v", out, err)
	}
}

type pollingRuntime struct {
	Runtime
	status     agentrt.SubmissionStatus
	entriesErr error
}

func (r *pollingRuntime) SubmissionStatus(context.Context, int64) (agentrt.SubmissionStatus, error) {
	return r.status, nil
}

func (r *pollingRuntime) Entries(ctx context.Context, conversation, before int64, limit int) (json.RawMessage, error) {
	if r.entriesErr != nil {
		return nil, r.entriesErr
	}
	return r.Runtime.Entries(ctx, conversation, before, limit)
}

func TestOutcomePollReadsOnlyTheSubmissionsAnswer(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	ctx := t.Context()
	const origin = "app-effect:78"
	st, err := e.svc.Start(ctx, Start{
		Workspace: workspace, User: owner.id, Prompt: "Write a field", Origin: Origin{Kind: "app", Key: origin},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt := &pollingRuntime{Runtime: e.rt, status: agentrt.SubmissionStatus{ConversationID: st.Conversation.agentID, Status: "placed"}}
	e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
	ref := refOf(owner, workspace, origin, st.Conversation)
	if out, err := e.svc.Outcome(ctx, ref, st.Submission, 0); err != nil || out.Settled {
		t.Fatalf("pending outcome = %+v, %v", out, err)
	}
	e.rt.mu.Lock()
	e.rt.rawEntries = map[int64][]json.RawMessage{
		st.Conversation.agentID: {
			json.RawMessage(`{"id": 12, "model": [{"role": "assistant", "content": [{"type": "text", "text": "original reply"}]}]}`),
			json.RawMessage(`{"id": 15, "model": [{"role": "assistant", "content": [{"type": "text", "text": "later reply"}]}]}`),
		},
	}
	e.rt.mu.Unlock()
	rt.status = agentrt.SubmissionStatus{ConversationID: st.Conversation.agentID, Status: "done", Answer: 12}
	rt.entriesErr = errors.New("export unavailable")
	if out, err := e.svc.Outcome(ctx, ref, st.Submission, 0); !errors.Is(err, ErrRuntimeDown) || out.Settled {
		t.Fatalf("failed export outcome = %+v, %v", out, err)
	}
	rt.entriesErr = nil
	if out, err := e.svc.Outcome(ctx, ref, st.Submission, 0); err != nil || !out.Settled || out.Reply != "original reply" {
		t.Fatalf("settled outcome = %+v, %v", out, err)
	}
}

func TestStartedConversationRemainsPrivateToItsOwner(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	member := e.invite(owner, workspace, "member@example.com")
	started, err := e.svc.Start(context.Background(), Start{
		Workspace: workspace, User: owner.id, Prompt: "Private prompt", Origin: Origin{Kind: "app", Key: "app-effect:21"},
	})
	if err != nil {
		t.Fatal(err)
	}
	list := decode[struct{ Conversations []Conversation }](t, member.expect(http.StatusOK, http.MethodGet, path(workspace, ""), nil))
	for _, conversation := range list.Conversations {
		if conversation.ID == started.Conversation.ID {
			t.Fatal("another member can list a server-started conversation")
		}
	}
	member.expect(http.StatusNotFound, http.MethodGet, path(workspace, fmt.Sprintf("/%d", started.Conversation.ID)), nil)
}

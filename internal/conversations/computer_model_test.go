package conversations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/providers"
)

func onComputerOf(user int64) agentrt.ModelRef {
	return agentrt.ModelRef{Provider: providers.ComputerProvider(user, 9), ModelID: "qwen:8b"}
}

func moveTo(m agentrt.ModelRef, accepted bool) map[string]any {
	body := map[string]any{"provider": m.Provider, "model_id": m.ModelID}
	if accepted {
		body["accept_computer"] = true
	}
	return body
}

func (e *env) keepASpaceOffDevices(ws int64) {
	e.t.Helper()
	e.exec(`INSERT INTO spaces (workspace_id, kind, name, offline_downloads) VALUES (?, 'shared', 'Kept', 0)`, ws)
}

func TestMovingAChatToAComputerIsWarnedOnlyWhenItMayHoldKeptText(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	mine := onComputerOf(owner.id)
	put := func(c Conversation) string { return path(ws, fmt.Sprintf("/%d/model", c.ID)) }

	started := owner.create(ws, nil)
	owner.expect(http.StatusOK, http.MethodPut, put(started), moveTo(mine, false))
	owner.expect(http.StatusOK, http.MethodPut, put(started), moveTo(defaultModel, false))

	e.keepASpaceOffDevices(e.workspace(owner))
	owner.expect(http.StatusOK, http.MethodPut, put(started), moveTo(mine, false))
	owner.expect(http.StatusOK, http.MethodPut, put(started), moveTo(defaultModel, false))

	e.keepASpaceOffDevices(ws)
	owner.expect(http.StatusOK, http.MethodPut, put(owner.createBare(ws, nil)), moveTo(mine, false))
	owner.expectCode(http.StatusConflict, "computer_model_kept_text", http.MethodPut, put(started), moveTo(mine, false))
	mention := map[string]any{"content": fmt.Sprintf("@[Q](agent:%s/%s) hi", mine.Provider, "qwen:8b")}
	owner.expectCode(http.StatusConflict, "computer_model_kept_text", http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", started.ID)), mention)
	if got := e.modelOf(started); got != defaultModel || len(e.rt.inputs[started.agentIDForTest(t, e)]) != 0 {
		t.Fatalf("a refused move left the model %+v", got)
	}
	owner.expect(http.StatusOK, http.MethodPut, put(started), moveTo(mine, true))
	if got := e.modelOf(started); got != mine {
		t.Fatalf("an accepted move left the model %+v", got)
	}
	owner.expect(http.StatusOK, http.MethodPut, put(started), moveTo(mine, false))
}

func TestAnotherPersonsComputerIsNoModelOfTheirs(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com")
	c := owner.create(ws, nil)
	owner.expectCode(http.StatusBadRequest, "model_unknown", http.MethodPut, path(ws, fmt.Sprintf("/%d/model", c.ID)), moveTo(onComputerOf(member.id), true))
}

func TestOnlyTheOwnersChatsAndRoutinesStartOnAComputersModel(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	mine := onComputerOf(owner.id)
	start := func(kind string) (Started, error) {
		return e.svc.Start(t.Context(), Start{Workspace: ws, User: owner.id, Prompt: "go", Origin: Origin{Kind: kind, Key: kind + ":1"}, Model: mine})
	}
	if _, err := start("app"); !errors.Is(err, ErrModelUnknown) {
		t.Errorf("an app: %v", err)
	}
	if got, err := start("routine"); err != nil || e.modelOf(got.Conversation) != mine {
		t.Errorf("a routine: %v", err)
	}
	made, err := e.svc.Start(t.Context(), Start{Workspace: ws, User: owner.id, Prompt: "go", Origin: Origin{Kind: "app", Key: "app:2"}})
	if err != nil {
		t.Fatal(err)
	}
	one := path(ws, fmt.Sprintf("/%d", made.Conversation.ID))
	owner.expectCode(http.StatusConflict, "computer_model_not_here", http.MethodPut, one+"/model", moveTo(mine, true))
	if err := e.svc.assistantModel(t.Context(), owner.id, ws, mine.Provider, mine.ModelID); !errors.Is(err, ErrAssistantRequest) {
		t.Errorf("a connected assistant: %v", err)
	}
}

func TestADelegatedChildNeverRunsOnAComputersModel(t *testing.T) {
	f := newChildEnv(t)
	req := f.request("notes")
	req.Model = onComputerOf(f.p.User)
	if _, err := f.svc.QueueChild(t.Context(), f.p, req); !errors.Is(err, ErrModelUnknown) {
		t.Fatal(err)
	}
}

func TestAComputersModelIsNeverADefault(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	mine := onComputerOf(owner.id)
	e.runnable = append(e.runnable, providers.Choice{Provider: mine.Provider, Name: "laptop", Scope: providers.ScopeComputer, Models: []providers.ModelChoice{{ID: mine.ModelID}}})
	owner.expectCode(http.StatusConflict, "model_unavailable", http.MethodPut, prefsPath(ws), map[string]any{"model": moveTo(mine, false)})
	e.exec(`INSERT INTO chat_preferences (workspace_id, user_id, provider, model_id) VALUES (?, ?, ?, ?)`, ws, owner.id, mine.Provider, mine.ModelID)
	if c := owner.create(ws, allDefaults); e.modelOf(c) != defaultModel || !slices.Equal(c.StartNotes, []string{"model_unavailable"}) {
		t.Fatalf("started %+v on %+v", c, e.modelOf(c))
	}
}

func TestAChatOnAComputersModelAndParticipantsExcludeEachOther(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	poster := e.invite(owner, ws, "poster@example.com")
	mine := onComputerOf(owner.id)
	alone, shared := owner.create(ws, nil), owner.create(ws, nil)
	member := func(c Conversation) string { return path(ws, fmt.Sprintf("/%d/members/%d", c.ID, poster.id)) }

	owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/model", alone.ID)), moveTo(mine, false))
	owner.expectCode(http.StatusConflict, "conversation_shared_cli", http.MethodPut, member(alone), map[string]any{"role": "participant"})

	owner.expect(http.StatusOK, http.MethodPut, member(shared), map[string]any{"role": "participant"})
	owner.expectCode(http.StatusConflict, "conversation_shared_cli", http.MethodPut, path(ws, fmt.Sprintf("/%d/model", shared.ID)), moveTo(mine, true))
	if e.count(`SELECT count(*) FROM conversation_members WHERE role = 'participant' AND conversation_id = ?`, alone.ID) != 0 || e.modelOf(shared) != defaultModel {
		t.Fatal("a refused change was made")
	}
}

type fakeLoads struct {
	mu     sync.Mutex
	events []string
}

func (f *fakeLoads) add(event string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, fmt.Sprintf(event, args...))
}

func (f *fakeLoads) taken() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	events := f.events
	f.events = nil
	return events
}

func (f *fakeLoads) ModelChosen(_ context.Context, conversation, user int64, provider, model string) {
	f.add("chosen %d %d %s/%s", conversation, user, provider, model)
}

func (f *fakeLoads) AwaitModel(_ context.Context, conversation int64) {
	f.add("await %d", conversation)
}

func TestChoosingAModelAsksForItsLoadAndAMessageWaitsForIt(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	loads := &fakeLoads{}
	e.svc.SetComputerLoads(loads)
	mine := onComputerOf(owner.id)
	wants := func(what string, want ...string) {
		t.Helper()
		if got := loads.taken(); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	chosen := func(c Conversation, m agentrt.ModelRef) string {
		return fmt.Sprintf("chosen %d %d %s/%s", c.ID, owner.id, m.Provider, m.ModelID)
	}
	c := owner.create(ws, map[string]any{"model": moveTo(mine, false)})
	wants("a chat started on it", chosen(c, mine))
	put := path(ws, fmt.Sprintf("/%d/model", c.ID))
	owner.expect(http.StatusOK, http.MethodPut, put, moveTo(defaultModel, false))
	wants("a move away", chosen(c, defaultModel))
	owner.expect(http.StatusOK, http.MethodPut, put, moveTo(mine, true))
	wants("a move to it", chosen(c, mine))
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hi"})
	wants("a message", fmt.Sprintf("await %d", c.ID))

	e.keepASpaceOffDevices(ws)
	other := owner.create(ws, nil)
	loads.taken()
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", other.ID)), map[string]any{"content": "hi"})
	loads.taken()
	owner.expectCode(http.StatusConflict, "computer_model_kept_text", http.MethodPut, path(ws, fmt.Sprintf("/%d/model", other.ID)), moveTo(mine, false))
	owner.expectCode(http.StatusBadRequest, "model_unknown", http.MethodPut, path(ws, fmt.Sprintf("/%d/model", other.ID)), moveTo(onComputerOf(owner.id+1), true))
	wants("a refused move")
}

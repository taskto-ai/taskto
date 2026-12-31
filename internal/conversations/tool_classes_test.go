package conversations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
)

type unreadableClasses struct{ agentpolicy.Gate }

func (unreadableClasses) DeniedToolClasses(context.Context, int64) ([]string, error) {
	return nil, errors.New("the denied classes can't be read")
}

func (e *env) denyClasses(workspace, admin int64, classes ...string) {
	e.t.Helper()
	e.setPolicy(workspace, admin, agentpolicy.Update{DeniedClasses: &classes})
}

func (e *env) lastSent(agentID int64) agentrt.Input {
	e.t.Helper()
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	inputs := e.rt.inputs[agentID]
	if len(inputs) == 0 {
		e.t.Fatal("no input was sent")
	}
	return inputs[len(inputs)-1]
}

func TestSendCarriesTheDeniedToolClassesWithTheCapability(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.svc.SetCapabilities(func(id, agentID int64) string { return fmt.Sprintf("cap-%d-%d", id, agentID) })
	c := owner.create(ws, nil)
	msgs := path(ws, fmt.Sprintf("/%d/messages", c.ID))

	owner.expect(http.StatusAccepted, http.MethodPost, msgs, map[string]any{"content": "no policy"})
	if got := e.lastSent(c.agentIDForTest(t, e)).DeniedClasses; got == nil || len(got) != 0 {
		t.Fatalf("with no denied class, DeniedClasses = %#v, want an empty list", got)
	}

	e.denyClasses(ws, owner.id, "external", "browser")
	owner.expect(http.StatusAccepted, http.MethodPost, msgs, map[string]any{"content": "denied"})
	got := slices.Clone(e.lastSent(c.agentIDForTest(t, e)).DeniedClasses)
	slices.Sort(got)
	if want := []string{"browser", "external"}; !slices.Equal(got, want) {
		t.Fatalf("DeniedClasses = %v, want %v", got, want)
	}

	e.denyClasses(ws, owner.id)
	owner.expect(http.StatusAccepted, http.MethodPost, msgs, map[string]any{"content": "lifted"})
	if got := e.lastSent(c.agentIDForTest(t, e)).DeniedClasses; got == nil || len(got) != 0 {
		t.Fatalf("after the policy lifted them, DeniedClasses = %#v, want an empty list", got)
	}
}

func TestSendWithoutACapabilityCarriesNoDeniedClasses(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.denyClasses(ws, owner.id, "external")
	c := owner.create(ws, nil)

	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hi"})
	if in := e.lastSent(c.agentIDForTest(t, e)); in.Capability != "" || in.DeniedClasses != nil {
		t.Fatalf("input = %+v, want neither a capability nor denied classes", in)
	}
}

func TestDeniedToolClassesOfOneWorkspaceNeverReachAnothers(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	other := e.workspace(owner)
	e.svc.SetCapabilities(func(id, agentID int64) string { return fmt.Sprintf("cap-%d-%d", id, agentID) })
	e.denyClasses(ws, owner.id, "external", "browser")
	inDenied := owner.create(ws, nil)
	inOther := owner.create(other, nil)

	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", inDenied.ID)), map[string]any{"content": "hi"})
	owner.expect(http.StatusAccepted, http.MethodPost, path(other, fmt.Sprintf("/%d/messages", inOther.ID)), map[string]any{"content": "hi"})
	if got := e.lastSent(inDenied.agentIDForTest(t, e)).DeniedClasses; len(got) != 2 {
		t.Fatalf("the denying workspace sent %v", got)
	}
	if got := e.lastSent(inOther.agentIDForTest(t, e)).DeniedClasses; got == nil || len(got) != 0 {
		t.Fatalf("the other workspace sent %#v, want an empty list", got)
	}
}

func TestStartAlwaysCarriesTheDeniedToolClasses(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.svc.capability = func(conversation, agentConversation int64) string { return "taskto-capability" }
	e.denyClasses(ws, owner.id, "external")
	base := Start{Workspace: ws, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "routine", Key: "routine-run:1", RoutineID: 2}}

	if _, err := e.svc.Start(context.Background(), base); err != nil {
		t.Fatal(err)
	}
	if got := e.rt.inputs[101][0].DeniedClasses; !slices.Equal(got, []string{"external"}) {
		t.Fatalf("without tools, DeniedClasses = %v, want [external]", got)
	}
	base.Origin.Key = "routine-run:2"
	base.Tools = true
	if _, err := e.svc.Start(context.Background(), base); err != nil {
		t.Fatal(err)
	}
	if got := e.rt.inputs[102][0].DeniedClasses; !slices.Equal(got, []string{"external"}) {
		t.Fatalf("with tools, DeniedClasses = %v, want [external]", got)
	}
}

func TestDeniedToolClassesThatCannotBeReadRefuseTheTurn(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.svc.SetCapabilities(func(id, agentID int64) string { return "cap" })
	c := owner.create(ws, nil)
	before := len(e.rt.inputs[c.agentIDForTest(t, e)])
	e.svc.SetPolicy(unreadableClasses{Gate: agentpolicy.New(e.db)})

	owner.expect(http.StatusInternalServerError, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hi"})
	if len(e.rt.inputs[c.agentIDForTest(t, e)]) != before {
		t.Fatal("a message was sent with a policy that could not be read")
	}

	e.svc.capability = func(conversation, agentConversation int64) string { return "cap" }
	_, err := e.svc.Start(context.Background(), Start{Workspace: ws, User: owner.id, Tools: true, Prompt: "go", Origin: Origin{Kind: "routine", Key: "routine-run:9", RoutineID: 3}})
	if err == nil {
		t.Fatal("a start with an unreadable policy was accepted")
	}
	for _, in := range e.rt.inputs {
		for _, sent := range in {
			if sent.Content == "go" {
				t.Fatal("the start's prompt was sent with a policy that could not be read")
			}
		}
	}
}

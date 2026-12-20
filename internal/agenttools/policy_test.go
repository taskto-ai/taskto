package agenttools

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/schedule"
)

func TestAModelDenialReachesAToolCallerWithItsCodeAndReason(t *testing.T) {
	var invalid errInvalid
	err := policyRefusal(&agentpolicy.DeniedError{Reason: agentpolicy.ReasonPersonalProvider})
	if !errors.As(err, &invalid) {
		t.Fatalf("%T is not a refusal the caller is told", err)
	}
	for _, want := range []string{string(apierr.CodeAgentPolicyModelDenied), string(agentpolicy.ReasonPersonalProvider)} {
		if !strings.Contains(string(invalid), want) {
			t.Fatalf("%q lacks %q", invalid, want)
		}
	}
}

func (w *world) policy() *agentpolicy.Service {
	w.t.Helper()
	svc := policytest.Recording(w.db)
	w.tools.o.Policy = svc
	return svc
}

func refusedCoded(t *testing.T, err error, status int, code apierr.Code) {
	t.Helper()
	var refused *Refusal
	if !errors.As(err, &refused) || refused.Status != status || refused.Code != code {
		t.Fatalf("err = %v, want a refusal %d %s", err, status, code)
	}
}

func TestADeniedClassIsRefusedAndRunsNothing(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	policytest.Put(t, svc, w.one, w.alice, []string{"write"}, "owner_may")
	before := w.insert(`SELECT count(*) FROM boards`)
	code, out := w.call(w.aliceConv, "create_board", map[string]any{"space_id": w.shared, "name": "Denied"})
	if code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentToolDenied) {
		t.Fatalf("create_board under a denied write class = %d %v", code, out)
	}
	if got := w.insert(`SELECT count(*) FROM boards`); got != before {
		t.Fatalf("a refused call made %d boards", got-before)
	}
	if code, out := w.call(w.aliceConv, "list_spaces", map[string]any{}); code != http.StatusOK {
		t.Fatalf("a read tool with only write denied = %d %v", code, out)
	}
	if got := policytest.Denials(t, w.db, w.alice, agentpolicy.ReasonToolClass); got != 1 {
		t.Fatalf("one refusal and one allowed call recorded %d denials, want 1", got)
	}
}

func TestEveryRegisteredToolIsRefusedWhenAllItsClassesAreDenied(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	policytest.Put(t, svc, w.one, w.alice, agentpolicy.Classes(), "owner_may")
	caller := Caller{Workspace: w.one, User: w.alice, Conversation: w.aliceConv}
	for name := range w.tools.tools {
		_, err := w.tools.CallContent(context.Background(), caller, name, []byte(`{}`))
		refusedCoded(t, err, http.StatusForbidden, apierr.CodeAgentToolDenied)
	}
}

func TestAToolWithNoClassIsRefusedWhenAPolicyIsOn(t *testing.T) {
	w := newWorld(t)
	w.policy()
	w.tools.tools["unclassified_probe"] = w.tools.tools["list_spaces"]
	_, err := w.tools.CallContent(context.Background(), Caller{Workspace: w.one, User: w.alice, Conversation: w.aliceConv}, "unclassified_probe", []byte(`{}`))
	refusedCoded(t, err, http.StatusNotFound, "")
}

func TestThePolicyOfOneWorkspaceNeverReachesAnother(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	policytest.Put(t, svc, w.one, w.alice, agentpolicy.Classes(), "never")
	if code, out := w.call(w.aliceConv, "list_spaces", map[string]any{}); code != http.StatusForbidden {
		t.Fatalf("the policy's own workspace = %d %v", code, out)
	}
	if code, out := w.call(w.aliceConv2, "list_spaces", map[string]any{}); code != http.StatusOK {
		t.Fatalf("another workspace under the policy of this one = %d %v", code, out)
	}
	denied, err := w.tools.DeniedClasses(context.Background(), w.two)
	if err != nil || len(denied) != 0 {
		t.Fatalf("the other workspace's denied classes = %v, %v", denied, err)
	}
}

func TestThePolicyIsReadAtEachCall(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	if code, out := w.call(w.aliceConv, "list_spaces", map[string]any{}); code != http.StatusOK {
		t.Fatalf("no policy = %d %v", code, out)
	}
	policytest.Put(t, svc, w.one, w.alice, []string{"read"}, "owner_may")
	if code, out := w.call(w.aliceConv, "list_spaces", map[string]any{}); code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentToolDenied) {
		t.Fatalf("after the policy = %d %v", code, out)
	}
	policytest.Put(t, svc, w.one, w.alice, nil, "owner_may")
	if code, out := w.call(w.aliceConv, "list_spaces", map[string]any{}); code != http.StatusOK {
		t.Fatalf("after the policy was lifted = %d %v", code, out)
	}
}

func TestAnUnreadablePolicyRefusesTheCallAndTheListing(t *testing.T) {
	w := newWorld(t)
	w.tools.o.Policy = policytest.Failing{}
	code, out := w.call(w.aliceConv, "list_spaces", map[string]any{})
	if code != http.StatusInternalServerError {
		t.Fatalf("a call with an unreadable policy = %d %v", code, out)
	}
	if _, err := w.tools.DeniedClasses(context.Background(), w.one); err == nil {
		t.Fatal("an unreadable policy listed no error")
	}
}

func TestAdmitClassAsksThePolicyOfThatWorkspaceOnly(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	policytest.Put(t, svc, w.one, w.alice, []string{"external"}, "owner_may")
	refusedCoded(t, w.tools.AdmitClass(context.Background(), w.one, w.alice, ClassExternal), http.StatusForbidden, apierr.CodeAgentToolDenied)
	if err := w.tools.AdmitClass(context.Background(), w.one, w.alice, ClassRead); err != nil {
		t.Fatal(err)
	}
	if err := w.tools.AdmitClass(context.Background(), w.two, w.alice, ClassExternal); err != nil {
		t.Fatal(err)
	}
	denied, err := w.tools.DeniedClasses(context.Background(), w.one)
	if err != nil || !slices.Equal(denied, []Class{ClassExternal}) {
		t.Fatalf("denied = %v, %v", denied, err)
	}
}

func (w *world) childToken() string {
	w.t.Helper()
	svc := conversations.New(w.db, nil)
	w.tools.SetConversations(svc)
	if err := svc.EnableChildren(w.t.Context(), schedule.New(w.db, w.tools.o.Access, schedule.Options{}), w.tools.o.Access); err != nil {
		w.t.Fatal(err)
	}
	group := w.insert("INSERT INTO conversation_delegations(parent_id,submission) VALUES (?,123) RETURNING id", w.aliceConv)
	child := w.insert(`INSERT INTO conversation_children(parent_id,owner_id,workspace_id,parent_agent,request_key,fingerprint,space_id,generation,folder,target,title,prompt,provider,model,effort,state,delegation)
 SELECT c.id,c.owner_id,c.workspace_id,c.agent_id,'one',x'00',s.id,s.generation,'drafts','Drafts','Test','','script','script-1','','running',?
 FROM conversations c JOIN spaces s ON s.id=? WHERE c.id=? RETURNING id`, group, w.shared, w.aliceConv)
	conversation := w.insert(`INSERT INTO conversations(workspace_id,owner_id,agent_id,origin_kind,origin,origin_space_id) VALUES (?,?,90001,'child','child:'||?,?) RETURNING id`, w.one, w.alice, child, w.shared)
	return "Bearer " + w.tools.ChildCapability(conversation, 90001, 1)
}

func TestADelegatedChildIsHeldToTheWorkspacesPolicyToo(t *testing.T) {
	w := newWorld(t)
	token := w.childToken()
	write := map[string]any{"space_id": w.shared, "path": "Drafts/a.md", "content": "Draft"}
	if code, out := w.callWith(token, "write_doc", write); code != http.StatusOK {
		t.Fatalf("before the policy: %d %v", code, out)
	}
	policytest.Put(t, w.policy(), w.one, w.alice, []string{"write"}, "owner_may")
	for name, args := range map[string]map[string]any{"write_doc": write, "ask_question": {"text": "What next?"}} {
		if code, out := w.callWith(token, name, args); code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentToolDenied) {
			t.Fatalf("%s under a denied write class: %d %v", name, code, out)
		}
	}
}

func TestAServiceWithNoPolicyRefusesEveryToolAndAdvertisesNone(t *testing.T) {
	w := newWorld(t)
	w.tools.o.Policy = nil
	if code, out := w.call(w.aliceConv, "list_spaces", map[string]any{}); code != http.StatusInternalServerError {
		t.Fatalf("a call with no policy = %d %v, want a refusal", code, out)
	}
	if err := w.tools.AdmitClass(context.Background(), w.one, w.alice, ClassExternal); !errors.Is(err, agentpolicy.ErrNoPolicy) {
		t.Fatalf("AdmitClass with no policy = %v", err)
	}
	if _, err := w.tools.DeniedClasses(context.Background(), w.one); !errors.Is(err, agentpolicy.ErrNoPolicy) {
		t.Fatalf("DeniedClasses with no policy = %v", err)
	}
}

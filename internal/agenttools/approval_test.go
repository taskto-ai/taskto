package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/toolapproval"
)

func approvalSurfaces(w *world) map[string]Caller {
	base := Caller{Workspace: w.one, User: w.alice}
	sidecar, mcpToken, cli, computer, assistant := base, base, base, base, base
	sidecar.Conversation = w.aliceConv
	mcpToken.Token = "token"
	cli.Token, cli.CLI = "token", true
	computer.OnComputer, computer.Computer = true, 1
	assistant.Assistant = &Assistant{AssistantClient: auth.AssistantClient{User: w.alice}}
	return map[string]Caller{
		"a conversation the server did not identify as a chat": sidecar,
		"/mcp with an access token":                            mcpToken,
		"/mcp with an assistant":                               assistant,
		"/mcp with an access token a CLI sends":                cli,
		"a paired computer":                                    computer,
	}
}

func toolNames(w *world) []string {
	names := []string{}
	for name := range w.tools.tools {
		names = append(names, name)
	}
	for name := range AssistantToolClasses() {
		names = append(names, name)
	}
	for name := range ConversationReadClasses() {
		names = append(names, name)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func armProbes(w *world) *[]string {
	ran := []string{}
	for _, name := range toolNames(w) {
		w.tools.tools[name] = func(context.Context, *call, json.RawMessage) (any, error) {
			ran = append(ran, name)
			return map[string]any{}, nil
		}
	}
	return &ran
}

func approvalUnavailableOf(err error) (apierr.Params, bool) {
	var refused *Refusal
	if errors.As(err, &refused) && refused.Code == apierr.CodeAgentApprovalUnavailable && refused.Status == http.StatusForbidden {
		return refused.Params, true
	}
	return nil, false
}

func TestEveryToolOfAnApprovalClassIsRefusedOnEverySurfaceThatCannotAsk(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	ran := armProbes(w)
	surfaces := approvalSurfaces(w)
	checked := 0
	for _, class := range agentpolicy.ApprovableClasses() {
		policytest.PutApprovals(t, svc, w.one, w.alice, nil, []string{class}, "owner_may")
		for surface, caller := range surfaces {
			for _, name := range toolNames(w) {
				toolClass, ok := ClassOf(surfaceOf(caller), name)
				if !ok {
					continue
				}
				before := len(*ran)
				_, err := w.tools.CallContent(context.Background(), caller, name, []byte(`{}`))
				params, refused := approvalUnavailableOf(err)
				switch {
				case string(toolClass) == class && !noApproval(name):
					checked++
					if !refused || params["class"] != class {
						t.Fatalf("%s through %s under %s approval: %v", name, surface, class, err)
					}
					if len(*ran) != before {
						t.Fatalf("%s through %s ran under %s approval", name, surface, class)
					}
				case refused:
					t.Fatalf("%s (%s, exempt %v) through %s was refused for approval of %s", name, toolClass, noApproval(name), surface, class)
				}
			}
		}
	}
	if checked < 100 {
		t.Fatalf("only %d calls were checked", checked)
	}
}

func TestReadToolsAndTheExemptToolsAreNeverRefusedForApproval(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	armProbes(w)
	policytest.PutApprovals(t, svc, w.one, w.alice, nil, agentpolicy.ApprovableClasses(), "owner_may")
	for surface, caller := range approvalSurfaces(w) {
		for _, name := range toolNames(w) {
			class, _ := ClassOf(surfaceOf(caller), name)
			if class != ClassRead && !noApproval(name) {
				continue
			}
			if _, err := w.tools.CallContent(context.Background(), caller, name, []byte(`{}`)); err != nil {
				if _, refused := approvalUnavailableOf(err); refused {
					t.Fatalf("%s through %s was refused for approval", name, surface)
				}
			}
		}
	}
}

func TestOnlyTheToolsThatPutAQuestionToTheOwnerAreExemptFromApproval(t *testing.T) {
	var exempt []string
	for _, d := range Definitions() {
		if d.NoApproval {
			exempt = append(exempt, d.Name)
		}
	}
	slices.Sort(exempt)
	if !slices.Equal(exempt, []string{"ask_question", "propose_memory", "request_secret"}) {
		t.Fatalf("tools exempt from approval: %v", exempt)
	}
}

func TestACallThroughTheToolsSocketUnderAnApprovalClassAsksAndWritesOnlyTheQuestion(t *testing.T) {
	w := newWorld(t)
	policytest.PutApprovals(t, w.policy(), w.one, w.alice, nil, []string{"write"}, "owner_may")
	before := w.insert(`SELECT count(*) FROM boards`)
	code, out := w.call(w.aliceConv, "create_board", map[string]any{"space_id": w.shared, "name": "Asks"})
	params, _ := out["params"].(map[string]any)
	if code != http.StatusConflict || out["code"] != string(apierr.CodeAgentToolApproval) || params["class"] != "write" || toolapproval.IsID(params["id"].(string)) == false {
		t.Fatalf("create_board under write approval = %d %v", code, out)
	}
	if got := w.insert(`SELECT count(*) FROM boards`); got != before {
		t.Fatalf("a refused call made %d boards", got-before)
	}
	if got := w.insert(`SELECT count(*) FROM agent_tool_approvals`); got != 1 {
		t.Fatalf("%d approval rows, want the one question", got)
	}
	if code, out := w.call(w.aliceConv, "list_spaces", map[string]any{}); code != http.StatusOK {
		t.Fatalf("a read tool under write approval = %d %v", code, out)
	}
	if code, out := w.call(w.aliceConv2, "create_board", map[string]any{"space_id": w.shared, "name": "Elsewhere"}); out["code"] == string(apierr.CodeAgentToolApproval) || out["code"] == string(apierr.CodeAgentApprovalUnavailable) {
		t.Fatalf("another workspace was asked for this workspace's approval: %d %v", code, out)
	}
	policytest.PutApprovals(t, w.policy(), w.one, w.alice, nil, nil, "owner_may")
	if code, out := w.call(w.aliceConv, "create_board", map[string]any{"space_id": w.shared, "name": "Lifted"}); code != http.StatusOK {
		t.Fatalf("after the requirement was lifted = %d %v", code, out)
	}
}

func TestAnApprovalNeverGrantsWhatThePolicyDeniesAtTheTools(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	policytest.PutApprovals(t, svc, w.one, w.alice, []string{"write"}, []string{"write"}, "owner_may")
	before := w.insert(`SELECT count(*) FROM boards`)
	code, out := w.call(w.aliceConv, "create_board", map[string]any{"space_id": w.shared, "name": "Both"})
	if code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentToolDenied) {
		t.Fatalf("a class both denied and needing approval = %d %v", code, out)
	}
	if got := w.insert(`SELECT count(*) FROM boards`); got != before {
		t.Fatalf("a refused call made %d boards", got-before)
	}
	if got := policytest.Denials(t, w.db, w.alice, agentpolicy.ReasonToolClass); got != 1 {
		t.Fatalf("recorded %d denials, want 1", got)
	}
}

func TestAnUnreadablePolicyRefusesAndNoPolicyRefuses(t *testing.T) {
	w := newWorld(t)
	ran := armProbes(w)
	caller := approvalSurfaces(w)["the sidecar's tools socket"]
	w.tools.o.Policy = policytest.Failing{}
	if _, err := w.tools.CallContent(context.Background(), caller, "create_board", []byte(`{}`)); err == nil {
		t.Fatal("a call with an unreadable policy ran")
	} else if _, refused := approvalUnavailableOf(err); refused {
		t.Fatalf("an unreadable policy was taken for a policy: %v", err)
	}
	w.tools.o.Policy = nil
	if _, err := w.tools.CallContent(context.Background(), caller, "create_board", []byte(`{}`)); err == nil {
		t.Fatal("a call with no policy ran")
	} else if _, refused := approvalUnavailableOf(err); refused {
		t.Fatalf("no policy was taken for a policy: %v", err)
	}
	if got := len(*ran); got != 0 {
		t.Fatalf("%d tools ran", got)
	}
}

func TestADelegatedChildsWriteDocIsRefusedForApprovalButItsQuestionIsNot(t *testing.T) {
	w := newWorld(t)
	svc := conversations.New(w.db, nil)
	w.tools.SetConversations(svc)
	if err := svc.EnableChildren(t.Context(), schedule.New(w.db, w.tools.o.Access, schedule.Options{}), w.tools.o.Access); err != nil {
		t.Fatal(err)
	}
	group := w.insert("INSERT INTO conversation_delegations(parent_id,submission) VALUES (?,123) RETURNING id", w.aliceConv)
	child := w.insert(`INSERT INTO conversation_children(parent_id,owner_id,workspace_id,parent_agent,request_key,fingerprint,space_id,generation,folder,target,title,prompt,provider,model,effort,state,delegation)
 SELECT c.id,c.owner_id,c.workspace_id,c.agent_id,'one',x'00',s.id,s.generation,'drafts','Drafts','Test','','script','script-1','','running',?
 FROM conversations c JOIN spaces s ON s.id=? WHERE c.id=? RETURNING id`, group, w.shared, w.aliceConv)
	conversation := w.insert(`INSERT INTO conversations(workspace_id,owner_id,agent_id,origin_kind,origin,origin_space_id) VALUES (?,?,90001,'child','child:'||?,?) RETURNING id`, w.one, w.alice, child, w.shared)
	token := "Bearer " + w.tools.ChildCapability(conversation, 90001, 1)
	write := map[string]any{"space_id": w.shared, "path": "Drafts/a.md", "content": "Draft"}
	policytest.PutApprovals(t, w.policy(), w.one, w.alice, nil, []string{"write"}, "owner_may")
	if code, out := w.callWith(token, "write_doc", write); code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentApprovalUnavailable) {
		t.Fatalf("write_doc under write approval: %d %v", code, out)
	}
	if got := w.insert(`SELECT count(*) FROM conversation_child_files`); got != 0 {
		t.Fatalf("a refused write_doc recorded %d files", got)
	}
	if code, out := w.callWith(token, "ask_question", map[string]any{"text": "What next?"}); code != http.StatusOK {
		t.Fatalf("ask_question under write approval: %d %v", code, out)
	}
}

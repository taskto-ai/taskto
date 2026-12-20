package agenttools

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentactivity"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

func (w *world) routineRun(workspace, user int64) (conversation, run int64) {
	w.t.Helper()
	routine := w.insert(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify) VALUES (?, ?, 'Nightly', 'prompt', '{}', 'agent') RETURNING id`, workspace, user)
	run = w.insert(`INSERT INTO routine_runs (routine_id, occurrence, state) VALUES (?, ?, 'running') RETURNING id`, routine, fmt.Sprint("run-", routine))
	agentIDs++
	conversation = w.insert(`INSERT INTO conversations (workspace_id, owner_id, agent_id, origin_kind, origin, origin_routine_id)
		VALUES (?, ?, ?, 'routine', 'routine-run:' || ?, ?) RETURNING id`, workspace, user, agentIDs, run, routine)
	w.exec(`UPDATE routine_runs SET conversation_id = ? WHERE id = ?`, conversation, run)
	return conversation, run
}

func (w *world) refusedClass(run int64) string {
	w.t.Helper()
	var class string
	if err := w.db.QueryRow(`SELECT refused_class FROM routine_runs WHERE id = ?`, run).Scan(&class); err != nil {
		w.t.Fatal(err)
	}
	return class
}

func (w *world) unavailable(c Caller, name string) {
	w.t.Helper()
	refused := refusalOf(w.t, w.invoke(c, name, w.boardArgs("Nobody asked")))
	if refused.Status != http.StatusForbidden || refused.Code != apierr.CodeAgentApprovalUnavailable || refused.Params["class"] != "write" || len(refused.Params) != 1 {
		w.t.Fatalf("%s = %d %s %v, want 403 %s with the class only", name, refused.Status, refused.Code, refused.Params, apierr.CodeAgentApprovalUnavailable)
	}
}

func TestRoutineApprovalNeverBecomesAllow(t *testing.T) {
	w := newWorld(t)
	w.tools.activity = agentactivity.New(w.db)
	w.require("write")
	ran := w.counting("create_board")
	boards := w.insert(`SELECT count(*) FROM boards`)
	conversation, run := w.routineRun(w.one, w.alice)
	caller := w.chatOf(w.alice, conversation)

	w.unavailable(caller, "create_board")
	if ran.Load() != 0 || w.insert(`SELECT count(*) FROM boards`) != boards || w.rows("") != 0 {
		t.Fatalf("a routine's refused call ran %d times, made boards or wrote %d approval rows", ran.Load(), w.rows(""))
	}
	if got := w.counter(w.alice, "approval_unavailable"); got != 1 {
		t.Fatalf("%d refusals counted, want 1", got)
	}
	if got := w.refusedClass(run); got != "write" {
		t.Fatalf("the run recorded the class %q, want write", got)
	}

	w.unavailable(caller, "create_board")
	w.exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, conversation)
	w.unavailable(caller, "create_board")
	nowConversation, nowRun := w.routineRun(w.one, w.alice)
	w.unavailable(w.chatOf(w.alice, nowConversation), "create_board")
	if ran.Load() != 0 || w.rows("") != 0 {
		t.Fatalf("a repeat, allow_all or Run now ran %d calls and wrote %d rows", ran.Load(), w.rows(""))
	}
	if got := w.counter(w.alice, "approval_unavailable"); got != 4 {
		t.Fatalf("%d refusals counted for 4 refused calls", got)
	}
	if w.refusedClass(nowRun) != "write" {
		t.Fatal("the second run did not record its refusal")
	}

	if err := w.invoke(caller, "list_spaces", []byte(`{}`)); err != nil {
		t.Fatalf("a read tool in the routine: %v", err)
	}
	if got := w.counter(w.alice, "approval_unavailable"); got != 4 {
		t.Fatalf("a read call was counted: %d", got)
	}
}

func TestARoutinesRefusalsAreCountedAndShownOnlyForItsOwnerAndWorkspace(t *testing.T) {
	w := newWorld(t)
	w.tools.activity = agentactivity.New(w.db)
	w.require("write")
	ran := w.counting("create_board")
	aliceConversation, aliceRun := w.routineRun(w.one, w.alice)
	bobConversation, bobRun := w.routineRun(w.one, w.bob)
	elsewhere, elsewhereRun := w.routineRun(w.two, w.alice)

	w.unavailable(w.chatOf(w.alice, aliceConversation), "create_board")
	if got := w.counter(w.bob, "approval_unavailable"); got != 0 {
		t.Fatalf("Bob was counted %d refusals of Alice's routine", got)
	}
	if w.refusedClass(bobRun) != "" || w.refusedClass(elsewhereRun) != "" {
		t.Fatal("Alice's refusal was recorded on another run")
	}
	w.unavailable(w.chatOf(w.bob, bobConversation), "create_board")
	if w.counter(w.bob, "approval_unavailable") != 1 || w.counter(w.alice, "approval_unavailable") != 1 || w.refusedClass(bobRun) != "write" {
		t.Fatal("each routine's refusal counts for its own owner only")
	}

	if err := w.invoke(Caller{Workspace: w.two, User: w.alice, Conversation: elsewhere, Chat: true}, "create_board", w.boardArgs("Elsewhere")); err != nil {
		t.Fatalf("a routine of a workspace that never required approval: %v", err)
	}
	if ran.Load() != 1 || w.refusedClass(elsewhereRun) != "" || w.counter(w.alice, "approval_unavailable") != 1 {
		t.Fatalf("workspace one's policy reached workspace two: ran %d", ran.Load())
	}

	w.unavailable(Caller{Workspace: w.one, User: w.bob, Conversation: aliceConversation, Chat: true}, "create_board")
	if w.refusedClass(aliceRun) != "write" || w.counter(w.bob, "approval_unavailable") != 2 {
		t.Fatal("a caller who is not the run's owner changed its record")
	}
}

func TestChildWriteDocIsRefusedWhenItsClassNeedsApproval(t *testing.T) {
	w := newWorld(t)
	w.tools.activity = agentactivity.New(w.db)
	token := w.childToken()
	write := map[string]any{"space_id": w.shared, "path": "Drafts/a.md", "content": "Draft"}

	policytest.PutApprovals(t, w.policy(), w.one, w.alice, nil, []string{"write"}, "owner_may")
	if code, out := w.callWith(token, "write_doc", write); code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentApprovalUnavailable) {
		t.Fatalf("write_doc under write approval: %d %v", code, out)
	}
	if got := w.insert(`SELECT count(*) FROM conversation_child_files`); got != 0 {
		t.Fatalf("a refused write_doc recorded %d files", got)
	}
	if w.rows("") != 0 || w.counter(w.alice, "approval_unavailable") != 1 {
		t.Fatalf("a refused child call wrote %d rows and counted %d refusals", w.rows(""), w.counter(w.alice, "approval_unavailable"))
	}

	policytest.PutApprovals(t, w.policy(), w.one, w.alice, nil, []string{"destructive"}, "owner_may")
	if code, out := w.callWith(token, "write_doc", write); code != http.StatusOK {
		t.Fatalf("write_doc with write not in the list: %d %v", code, out)
	}
	if got := w.insert(`SELECT count(*) FROM conversation_child_files`); got != 1 {
		t.Fatalf("the allowed write_doc recorded %d files", got)
	}
	if w.counter(w.alice, "approval_unavailable") != 1 {
		t.Fatal("an allowed write_doc was counted as refused")
	}
}

func TestMCPCallOfAnApprovalClassIsRefusedNotRun(t *testing.T) {
	w := newWorld(t)
	w.tools.activity = agentactivity.New(w.db).Coalescing()
	w.require("write")
	ran := w.counting("create_board")
	boards := w.insert(`SELECT count(*) FROM boards`)
	callers := map[string]Caller{
		"an access token": {Workspace: w.one, User: w.alice, Token: "token"},
		"an assistant":    {Workspace: w.one, User: w.alice, Assistant: &Assistant{AssistantClient: auth.AssistantClient{User: w.alice}}},
	}
	audits := w.insert(`SELECT count(*) FROM audit_events`)
	calls := int64(0)
	for name, caller := range callers {
		for range 2 {
			refused := refusalOf(t, w.invoke(caller, "create_board", w.boardArgs("Nobody")))
			calls++
			if refused.Status != http.StatusForbidden || refused.Code != apierr.CodeAgentApprovalUnavailable {
				t.Fatalf("%s = %d %s", name, refused.Status, refused.Code)
			}
		}
	}
	if ran.Load() != 0 || w.insert(`SELECT count(*) FROM boards`) != boards || w.rows("") != 0 {
		t.Fatalf("an MCP call ran %d times or left %d approval rows to answer", ran.Load(), w.rows(""))
	}
	if w.insert(`SELECT count(*) FROM agent_activity_daily WHERE kind = 'approval_unavailable'`) != 0 {
		t.Fatal("a refusal wrote to the database before the counters were flushed")
	}
	if err := w.tools.activity.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.counter(w.alice, "approval_unavailable"); got != calls {
		t.Fatalf("%d refusals counted for %d refused calls", got, calls)
	}
	if got := w.counter(w.bob, "approval_unavailable"); got != 0 {
		t.Fatalf("another member was counted %d refusals", got)
	}
	if w.insert(`SELECT count(*) FROM audit_events`) != audits {
		t.Fatal("a refusal wrote an audit event")
	}
	policytest.PutApprovals(t, w.policy(), w.two, w.alice, nil, nil, "owner_may")
	if err := w.invoke(Caller{Workspace: w.two, User: w.alice, Token: "token"}, "create_board", w.boardArgs("Two")); err != nil {
		t.Fatalf("a token of a workspace that never required approval: %v", err)
	}
	if ran.Load() != 1 {
		t.Fatalf("%d calls ran", ran.Load())
	}
}

func TestNoPathWithNobodyToAskRunsAnApprovalClassCall(t *testing.T) {
	w := newWorld(t)
	ran := armProbes(w)
	routine, _ := w.routineRun(w.one, w.alice)
	w.childToken()
	child := w.insert(`SELECT id FROM conversations WHERE origin_kind = 'child'`)
	agentIDs++
	app := w.insert(`INSERT INTO conversations (workspace_id, owner_id, agent_id, origin_kind, origin, origin_space_id) VALUES (?, ?, ?, 'app', 'app-turn:1', ?) RETURNING id`, w.one, w.alice, agentIDs, w.shared)
	paths := approvalSurfaces(w)
	delete(paths, "a paired computer")
	paths["a routine"] = w.chatOf(w.alice, routine)
	paths["a delegated child"] = w.chatOf(w.alice, child)
	paths["an app's agent turn"] = w.chatOf(w.alice, app)
	checked := 0
	for _, class := range agentpolicy.ApprovableClasses() {
		policytest.PutApprovals(t, w.policy(), w.one, w.alice, nil, []string{class}, "owner_may")
		for path, caller := range paths {
			for _, name := range toolNames(w) {
				toolClass, ok := ClassOf(surfaceOf(caller), name)
				if !ok || string(toolClass) != class || noApproval(name) {
					continue
				}
				checked++
				before := len(*ran)
				params, refused := approvalUnavailableOf(w.invoke(caller, name, []byte(`{}`)))
				if !refused || params["class"] != class || len(*ran) != before {
					t.Fatalf("%s through %s under %s approval: refused %v, ran %d", name, path, class, refused, len(*ran)-before)
				}
			}
		}
	}
	if checked < 100 || w.rows("") != 0 {
		t.Fatalf("%d calls checked, %d approval rows", checked, w.rows(""))
	}
}

func TestAConversationAnAssistantOpenedStaysToollessWithApprovalsOn(t *testing.T) {
	w := newWorld(t)
	policytest.PutApprovals(t, w.policy(), w.one, w.alice, nil, agentpolicy.ApprovableClasses(), "owner_may")
	agentIDs++
	held := w.insert(`INSERT INTO conversations(workspace_id, owner_id, agent_id, title, usage_mark, tools_held) VALUES (?, ?, ?, 'Opened', 0, 1) RETURNING id`, w.one, w.alice, agentIDs)
	checked := 0
	for name := range w.tools.tools {
		if _, ok := ClassOf(SurfaceAgent, name); !ok {
			continue
		}
		checked++
		code, out := w.call(held, name, map[string]any{})
		if code != http.StatusForbidden || out["code"] != string(apierr.CodeConversationSharedTools) {
			t.Fatalf("%s in an assistant's conversation = %d %v, want 403 %s", name, code, out, apierr.CodeConversationSharedTools)
		}
	}
	if checked < 50 || w.rows("") != 0 {
		t.Fatalf("%d tools checked, %d approval rows for a conversation with no tools", checked, w.rows(""))
	}
}

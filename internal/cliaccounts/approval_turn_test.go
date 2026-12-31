//go:build unix

package cliaccounts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/toolapproval"
)

type toolsTurn struct {
	id    string
	turn  *cliworker.Turn
	conv  int64
	user  *client
	tools *cliworker.Tools
}

var runningTurns int

func (e *turnEnv) runningTurn(c *client, conv int64, perms cliworker.Permissions) *toolsTurn {
	e.t.Helper()
	runningTurns++
	dirs := e.dirs(c.id)
	clitest.SignIn(e.t, "claude", dirs.Config(cliworker.Claude))
	clitest.WriteScenario(e.t, dirs.Config(cliworker.Claude), clitest.Scenario{SleepMS: 20000})
	id := fmt.Sprintf("c%d-running%d", conv, runningTurns)
	turn, _, err := e.worker.Start(cliworker.TurnSpec{ID: id, User: c.id, Identity: e.acct(c.id).Identity, CLI: cliworker.Claude, Conversation: conv,
		Session: fmt.Sprintf("00000000-0000-4000-8000-%012d", runningTurns), Prompt: "work", Permissions: perms})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { e.worker.Stop(id) })
	tools, err := e.svc.toolsFor(e.t.Context(), id, conversations.Principal{User: c.id, Workspace: e.ws, Conversation: conv})
	if err != nil || tools == nil {
		e.t.Fatalf("tools for the turn: %+v, %v", tools, err)
	}
	return &toolsTurn{id: id, turn: turn, conv: conv, user: c, tools: tools}
}

type toolReply struct {
	status  int
	isError bool
	text    string
}

func (r toolReply) refusedWith(code apierr.Code) bool {
	return r.isError && strings.Contains(r.text, "(code: "+string(code)+")")
}

func (r toolReply) ran() bool { return r.status == http.StatusOK && !r.isError }

func (e *turnEnv) callTool(token, name string, args any) toolReply {
	e.t.Helper()
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	if err != nil {
		e.t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodPost, e.proxy.URL+ToolsPath, bytes.NewReader(raw))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	var out struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	reply := toolReply{status: res.StatusCode, text: string(body)}
	if json.Unmarshal(body, &out) == nil && len(out.Result.Content) > 0 {
		reply.isError, reply.text = out.Result.IsError, out.Result.Content[0].Text
	} else if res.StatusCode == http.StatusOK {
		reply.isError = true
	}
	return reply
}

func (e *turnEnv) mandatory(classes ...string) {
	e.t.Helper()
	policytest.PutApprovals(e.t, agentpolicy.New(e.db), e.ws, e.owner.id, nil, classes, "owner_may")
}

func (e *turnEnv) writeArgs(c *client, path string) map[string]any {
	return map[string]any{"space_id": e.privateSpace(c), "path": path, "content": "# From a CLI turn\n"}
}

func (e *turnEnv) approvalRows(conv int64, state string) int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM agent_tool_approvals WHERE conversation_id = ? AND state = ?`, conv, state).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *turnEnv) answerLast(c *client, conv int64, allow bool) string {
	e.t.Helper()
	var id string
	if err := e.db.QueryRow(`SELECT id FROM agent_tool_approvals WHERE conversation_id = ? AND state = 'pending'`, conv).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	if err := toolapproval.NewStore(e.db, nil).Answer(context.Background(), e.ws, c.id, conv, id, allow); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *turnEnv) documentExists(c *client, path string) bool {
	e.t.Helper()
	token := e.runningTurn(c, e.conversation(c), cliworker.AllowAll).tools.Token
	return e.callTool(token, "read_doc", map[string]any{"space_id": e.privateSpace(c), "path": path}).ran()
}

func TestAllowAllDoesNotSkipAMandatoryApproval(t *testing.T) {
	t.Run("a CLI turn", func(t *testing.T) {
		e := newToolsEnv(t)
		conv := e.conversation(e.owner)
		e.mandatory("write")
		turn := e.runningTurn(e.owner, conv, cliworker.AllowAll)
		args := e.writeArgs(e.owner, "all.md")

		if reply := e.callTool(turn.tools.Token, "write_doc", args); !reply.refusedWith(apierr.CodeAgentToolApproval) {
			t.Fatalf("write_doc on an allow_all turn: %+v", reply)
		}
		if e.approvalRows(conv, "pending") != 1 || e.documentExists(e.owner, "all.md") {
			t.Fatal("the call left a document or no question")
		}

		e.mandatory()
		if reply := e.callTool(turn.tools.Token, "write_doc", args); !reply.ran() {
			t.Fatalf("a class that is not mandatory was asked on an allow_all turn: %+v", reply)
		}
		if e.approvalRows(conv, "pending") != 1 || e.approvalRows(conv, "used") != 0 {
			t.Fatal("a call that needed no approval wrote a row")
		}
	})

	t.Run("a paired computer", func(t *testing.T) {
		c := newComputerTools(t)
		policytest.PutApprovals(t, agentpolicy.New(c.db), c.ws, c.owner.id, nil, []string{"write"}, "owner_may")
		c.allowAll()
		admit := c.admit(c.token, c.n.id)
		call := c.writeCall("all.md")

		id := c.ask(admit, call)
		if c.state(id) != "pending" || ran(c.post(admit, c.readCall("all.md"))) {
			t.Fatal("allow_all ran a call of a mandatory class")
		}
		if c.runWith(admit, call, "na_"+strings.Repeat("0", 32)) || c.runWith(admit, call, id) {
			t.Fatal("a call ran on an approval nobody gave")
		}
		if err := c.answer(id, true); err != nil {
			t.Fatal(err)
		}
		if !c.runWith(admit, call, id) {
			t.Fatal("the owner's Allow did not run the call")
		}
		if c.runWith(admit, call, id) {
			t.Fatal("one Allow ran two calls")
		}
		if code, _ := structured(c.postApproved(admit, call, id)); code != string(apierr.CodeNodeToolApprovalRefused) {
			t.Fatalf("the used approval again: %q", code)
		}

		policytest.PutApprovals(t, agentpolicy.New(c.db), c.ws, c.owner.id, nil, nil, "owner_may")
		if !c.runWith(admit, c.writeCall("free.md"), "") {
			t.Fatal("a class that is not mandatory was asked under allow_all")
		}
		if c.rows(c.execution) != 1 {
			t.Fatalf("%d rows", c.rows(c.execution))
		}
	})
}

func TestAMandatoryClassOnAServerHostedTurnIsAskedByTheServerAndNotTheHook(t *testing.T) {
	e := newToolsEnv(t)
	conv := e.conversation(e.owner)
	if turn := e.runningTurn(e.owner, conv, cliworker.Ask); len(turn.tools.ServerAsks) != 0 {
		t.Fatalf("with no mandatory class the hook was told to skip %v", turn.tools.ServerAsks)
	}
	e.mandatory("write")
	turn := e.runningTurn(e.owner, conv, cliworker.Ask)
	for _, name := range []string{"write_doc", "create_board", "move_doc"} {
		if !slices.Contains(turn.tools.ServerAsks, name) {
			t.Errorf("%s is mandatory and the hook was not told to leave it to the server", name)
		}
	}
	for _, name := range []string{"read_doc", "list_spaces", "ask_question", "delete_doc", "browser_open"} {
		if slices.Contains(turn.tools.ServerAsks, name) {
			t.Errorf("%s was left to the server although its class is not mandatory", name)
		}
	}
	if !slices.Equal(turn.tools.ServerAsks, agenttools.ApprovalAsked(agenttools.ClassWrite, false)) {
		t.Errorf("the hook was told %v", turn.tools.ServerAsks)
	}

	args := e.writeArgs(e.owner, "ask.md")
	if reply := e.callTool(turn.tools.Token, "write_doc", args); !reply.refusedWith(apierr.CodeAgentToolApproval) {
		t.Fatalf("an ask-mode turn's mandatory call: %+v", reply)
	}
	if e.approvalRows(conv, "pending") != 1 {
		t.Fatal("the call did not leave its one question")
	}
	e.answerLast(e.owner, conv, true)
	if reply := e.callTool(turn.tools.Token, "write_doc", args); !reply.ran() {
		t.Fatalf("the allowed retry: %+v", reply)
	}
	if reply := e.callTool(turn.tools.Token, "write_doc", args); !reply.refusedWith(apierr.CodeAgentToolApproval) {
		t.Fatalf("a second identical call ran on one Allow: %+v", reply)
	}
	if e.approvalRows(conv, "used") != 1 {
		t.Fatal("the Allow was not used exactly once")
	}
}

func TestAMandatoryApprovalOnATurnIsNeverAnotherUsersOrAnotherConversations(t *testing.T) {
	e := newToolsEnv(t)
	e.mandatory("write")
	convA, convA2, convB := e.conversation(e.owner), e.conversation(e.owner), e.conversation(e.other)
	a, a2, b := e.runningTurn(e.owner, convA, cliworker.Ask), e.runningTurn(e.owner, convA2, cliworker.Ask), e.runningTurn(e.other, convB, cliworker.Ask)
	argsA, argsB := e.writeArgs(e.owner, "mine.md"), e.writeArgs(e.other, "mine.md")

	if reply := e.callTool(b.tools.Token, "write_doc", argsB); !reply.refusedWith(apierr.CodeAgentToolApproval) {
		t.Fatalf("B's call: %+v", reply)
	}
	idB := e.answerLast(e.other, convB, true)
	if reply := e.callTool(a.tools.Token, "write_doc", argsB); reply.ran() || e.approvalRows(convA, "pending") != 0 {
		t.Fatalf("A's token acted in B's space: %+v", reply)
	}
	if err := toolapproval.NewStore(e.db, nil).Answer(context.Background(), e.ws, e.owner.id, convB, idB, true); err == nil {
		t.Fatal("A answered B's question")
	}
	if e.approvalRows(convB, "allowed") != 1 || e.approvalRows(convB, "used") != 0 {
		t.Fatal("B's row was touched by A")
	}

	if reply := e.callTool(a.tools.Token, "write_doc", argsA); !reply.refusedWith(apierr.CodeAgentToolApproval) {
		t.Fatalf("A's call: %+v", reply)
	}
	e.answerLast(e.owner, convA, true)
	if reply := e.callTool(a2.tools.Token, "write_doc", argsA); reply.ran() || e.approvalRows(convA2, "pending") != 1 {
		t.Fatalf("another conversation's token claimed this conversation's row: %+v", reply)
	}
	if e.approvalRows(convA, "allowed") != 1 || e.approvalRows(convA, "used") != 0 {
		t.Fatal("the row of the first conversation was claimed from the second")
	}

	e.worker.Stop(a.id)
	waitOver(t, a.turn)
	if reply := e.callTool(a.tools.Token, "write_doc", argsA); reply.ran() || reply.status != http.StatusUnauthorized {
		t.Fatalf("a token whose turn ended: %+v", reply)
	}
	if e.approvalRows(convA, "allowed") != 1 || e.documentExists(e.owner, "mine.md") {
		t.Fatal("an ended turn claimed its row or wrote")
	}
}

func TestATurnCallOfADeniedClassIsDeniedWithNoQuestion(t *testing.T) {
	t.Run("a CLI turn", func(t *testing.T) {
		e := newToolsEnv(t)
		policytest.PutApprovals(t, agentpolicy.New(e.db), e.ws, e.owner.id, []string{"write"}, []string{"write"}, "owner_may")
		conv := e.conversation(e.owner)
		for _, perms := range []cliworker.Permissions{cliworker.Ask, cliworker.AllowAll} {
			turn := e.runningTurn(e.owner, conv, perms)
			if reply := e.callTool(turn.tools.Token, "write_doc", e.writeArgs(e.owner, "denied.md")); !reply.refusedWith(apierr.CodeAgentToolDenied) {
				t.Fatalf("%s: %+v", perms, reply)
			}
		}
		if n := e.approvalRows(conv, "pending") + e.approvalRows(conv, "allowed"); n != 0 {
			t.Fatalf("a denied class left %d rows", n)
		}
	})

	t.Run("a paired computer", func(t *testing.T) {
		c := newComputerTools(t)
		policytest.PutApprovals(t, agentpolicy.New(c.db), c.ws, c.owner.id, []string{"write"}, []string{"write"}, "owner_may")
		c.allowAll()
		admit := c.admit(c.token, c.n.id)
		w := c.post(admit, c.writeCall("denied.md"))
		if ran(w) || !strings.Contains(w.Body.String(), string(apierr.CodeAgentToolDenied)) || c.rows(c.execution) != 0 {
			t.Fatalf("a denied class on a computer: %d %s, %d rows", w.Code, w.Body, c.rows(c.execution))
		}
	})
}

func TestATurnCallInAConversationWithNobodyToAskIsRefusedWithNoQuestion(t *testing.T) {
	e := newToolsEnv(t)
	e.mandatory("write")
	var conv int64
	if err := e.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, origin_kind, origin) VALUES (?, ?, 777003, 'routine', 'routine-run:9') RETURNING id`, e.ws, e.owner.id).Scan(&conv); err != nil {
		t.Fatal(err)
	}
	turn := e.runningTurn(e.owner, conv, cliworker.Ask)
	if reply := e.callTool(turn.tools.Token, "write_doc", e.writeArgs(e.owner, "routine.md")); !reply.refusedWith(apierr.CodeAgentApprovalUnavailable) {
		t.Fatalf("a routine's CLI turn: %+v", reply)
	}
	if e.approvalRows(conv, "pending") != 0 {
		t.Fatal("a question was made for nobody")
	}
}

func TestAPolicyLiftedDuringATurnStillAsksWhatTheHookWasToldToLeave(t *testing.T) {
	e := newToolsEnv(t)
	e.mandatory("write")
	conv := e.conversation(e.owner)
	turn := e.runningTurn(e.owner, conv, cliworker.Ask)
	e.mandatory()
	if reply := e.callTool(turn.tools.Token, "write_doc", e.writeArgs(e.owner, "lifted.md")); !reply.refusedWith(apierr.CodeAgentToolApproval) {
		t.Fatalf("a call the hook skipped for the server: %+v", reply)
	}

	e.mandatory("write")
	allowAll := e.runningTurn(e.owner, e.conversation(e.owner), cliworker.AllowAll)
	e.mandatory()
	if reply := e.callTool(allowAll.tools.Token, "write_doc", e.writeArgs(e.owner, "free.md")); !reply.ran() {
		t.Fatalf("an allow_all turn was asked after the policy was lifted: %+v", reply)
	}
}

func TestATurnInAChatWithAccountContentLeavesEveryActionToTheOwner(t *testing.T) {
	e := newToolsEnv(t)
	conv := e.conversation(e.owner)
	if _, err := e.db.Exec(`UPDATE conversations SET owner_only_content = 1, account_content = 1 WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	turn := e.runningTurn(e.owner, conv, cliworker.Ask)
	for _, name := range []string{"write_doc", "delete_doc", "search_files"} {
		if !slices.Contains(turn.tools.ServerAsks, name) {
			t.Errorf("the hook was not told that the server asks about %s", name)
		}
	}
	if reply := e.callTool(turn.tools.Token, "write_doc", e.writeArgs(e.owner, "ask.md")); !reply.refusedWith(apierr.CodeAgentToolApproval) {
		t.Fatalf("an action in a chat with mail in it: %+v", reply)
	}
	if reply := e.callTool(turn.tools.Token, "list_spaces", map[string]any{}); !reply.ran() {
		t.Fatalf("a tool that only reads: %+v", reply)
	}
}

//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/mcpserver"
	"taskto.ai/taskto/internal/serverkey"
)

type computerTools struct {
	*turnEnv
	key       *serverkey.Key
	mcp       *mcpserver.NodeServer
	n         *realNode
	acct      row
	conv      int64
	space     int64
	row       nodeRow
	token     string
	execution string
}

func newComputerTools(t *testing.T) *computerTools {
	t.Helper()
	e, tools := newToolsEnvWith(t)
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.svc.SetNodeTools(key)
	e.svc.SetNodeSpaceGate(tools.KeptOffComputers)
	e.svc.ServeNodeApprovals()
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.disk.computer = n.id
	acct := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	c := &computerTools{turnEnv: e, key: key, mcp: mcpserver.ForNodes("test", tools), n: n, acct: acct, conv: e.conversation(e.owner), space: e.privateSpace(e.owner)}
	c.execution = fmtID(c.conv, "t1")
	c.open()
	return c
}

func (c *computerTools) open() {
	c.t.Helper()
	p := conversations.Principal{User: c.owner.id, Workspace: c.ws, Conversation: c.conv}
	row, err := c.svc.insertNodeTurn(context.Background(), p, choice{row: c.acct}, c.execution, "boot", "")
	if err != nil {
		c.t.Fatal(err)
	}
	c.row = row
	if c.token, err = c.svc.nodeToolsTokenFor(row, c.identity(c.owner.id)); err != nil || c.token == "" {
		c.t.Fatalf("token %q: %v", c.token, err)
	}
}

func (c *computerTools) allowAll() {
	c.t.Helper()
	if _, err := c.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, c.conv); err != nil {
		c.t.Fatal(err)
	}
}

func (c *computerTools) exec(query string, args ...any) {
	c.t.Helper()
	if _, err := c.db.Exec(query, args...); err != nil {
		c.t.Fatal(err)
	}
}

func (c *computerTools) post(admit NodeAdmit, body string) *httptest.ResponseRecorder {
	c.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/node/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	c.mcp.Bind(admit).ServeHTTP(w, r)
	return w
}

func (c *computerTools) admit(token string, node int64) NodeAdmit {
	c.t.Helper()
	admit, err := c.svc.NodeTools(context.Background(), node, token)
	if err != nil {
		c.t.Fatalf("the token was refused: %v", err)
	}
	return admit
}

func ran(w *httptest.ResponseRecorder) bool {
	var out struct {
		Error  json.RawMessage `json:"error"`
		Result *struct {
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	return w.Code == http.StatusOK && json.Unmarshal(w.Body.Bytes(), &out) == nil && out.Error == nil && out.Result != nil && !out.Result.IsError
}

func listSpacesCall() string {
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_spaces","arguments":{}}}`
}

func (c *computerTools) writeCall(path string) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{
		"name": "write_doc", "arguments": map[string]any{"space_id": c.space, "path": path, "content": "# From the computer\n"}}})
	return string(b)
}

func (c *computerTools) readCall(path string) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{
		"name": "read_doc", "arguments": map[string]any{"space_id": c.space, "path": path}}})
	return string(b)
}

func TestAStartCarriesAToolsTokenOnlyWhenTheServerHasAKey(t *testing.T) {
	for _, keyed := range []bool{true, false} {
		e := newTurnEnv(t)
		if keyed {
			key, err := serverkey.Load(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			e.svc.SetNodeTools(key)
		}
		n := e.realNode(e.owner.id, clitest.Scenario{})
		e.accountOnNode(n, "claude", cliworker.Claude, 1)
		conv := e.conversation(e.owner)
		e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
		var start cliworker.NodeTurnSpec
		var raw map[string]json.RawMessage
		for _, r := range n.requests() {
			if r.method == http.MethodPost && r.path == "/turns" {
				if err := json.Unmarshal(r.body, &start); err != nil || json.Unmarshal(r.body, &raw) != nil {
					t.Fatal(err)
				}
			}
		}
		if !keyed {
			if _, present := raw["tools_token"]; present {
				t.Fatal("a token was sent with no key")
			}
			continue
		}
		if len(start.ToolsToken) == 0 || len(start.ToolsToken) > 1024 || start.Check() != nil {
			t.Fatalf("the start's token is not one the computer takes: %q", start.ToolsToken)
		}
		c, ok := e.svc.readNodeToolsToken(start.ToolsToken)
		row, err := e.svc.nodeRowByExecution(context.Background(), fmtID(conv, "t1"))
		if err != nil || !ok || c.Node != n.id || c.Execution != row.execution || c.User != e.owner.id || c.Workspace != e.ws ||
			c.Conversation != conv || c.Nonce != row.nonce || c.Deadline != row.deadlineAt || c.Identity != e.identity(e.owner.id) {
			t.Fatalf("claims %+v (%v) do not match the row %+v (%v)", c, ok, row, err)
		}
	}
}

func TestATokenNeedsItsNonceAndItsOwnersIdentityToBeMade(t *testing.T) {
	e := newTurnEnv(t)
	if token, err := e.svc.nodeToolsTokenFor(nodeRow{nonce: "n"}, "i"); token != "" || err != nil {
		t.Fatalf("with no key: %q %v", token, err)
	}
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.svc.SetNodeTools(key)
	if _, err := e.svc.nodeToolsTokenFor(nodeRow{execution: "x"}, "i"); err == nil {
		t.Fatal("a token was made with no nonce")
	}
	if _, err := e.svc.nodeToolsTokenFor(nodeRow{execution: "x", nonce: "n"}, ""); err == nil {
		t.Fatal("a token was made with no identity")
	}
}

func TestEveryClaimOfATokenMustMatchTheRow(t *testing.T) {
	c := newComputerTools(t)
	if _, err := c.svc.NodeTools(context.Background(), c.n.id, c.token); err != nil {
		t.Fatal(err)
	}
	sibling := c.conversation(c.owner)
	good := nodeToolsClaims{Node: c.n.id, Execution: c.execution, User: c.owner.id, Workspace: c.ws, Conversation: c.conv,
		Identity: c.identity(c.owner.id), Nonce: c.row.nonce, Deadline: c.row.deadlineAt}
	tweaks := map[string]func(*nodeToolsClaims){
		"another node":                     func(k *nodeToolsClaims) { k.Node++ },
		"another execution":                func(k *nodeToolsClaims) { k.Execution = fmtID(c.conv, "t2") },
		"another user":                     func(k *nodeToolsClaims) { k.User = c.other.id },
		"another workspace":                func(k *nodeToolsClaims) { k.Workspace++ },
		"another conversation":             func(k *nodeToolsClaims) { k.Conversation = sibling },
		"another identity":                 func(k *nodeToolsClaims) { k.Identity = "someone-else" },
		"another person's identity":        func(k *nodeToolsClaims) { k.Identity = c.identity(c.other.id) },
		"another nonce":                    func(k *nodeToolsClaims) { k.Nonce = strings.Repeat("0", 32) },
		"a passed deadline":                func(k *nodeToolsClaims) { k.Deadline = time.Now().Add(-time.Millisecond).UnixMilli() },
		"a deadline a millisecond later":   func(k *nodeToolsClaims) { k.Deadline++ },
		"a deadline a millisecond earlier": func(k *nodeToolsClaims) { k.Deadline-- },
	}
	for name, tweak := range tweaks {
		k := good
		tweak(&k)
		token, err := sealToken(c.key, nodeToolsPrefix, nodeToolsPurpose, k)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.svc.NodeTools(context.Background(), k.Node, token); err == nil {
			t.Errorf("%s: the token was accepted", name)
		}
	}
	otherKey, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	foreign, _ := sealToken(otherKey, nodeToolsPrefix, nodeToolsPurpose, good)
	if _, err := c.svc.NodeTools(context.Background(), c.n.id, foreign); err == nil {
		t.Error("a token of another server's key was accepted")
	}
	wrongPurpose, _ := sealToken(c.key, nodeToolsPrefix, "cli-tools-token", good)
	if _, err := c.svc.NodeTools(context.Background(), c.n.id, wrongPurpose); err == nil {
		t.Error("a token sealed for another purpose was accepted")
	}
}

func TestAPermissionIsReadFromTheTurnsOwnConversation(t *testing.T) {
	first := newComputerTools(t)
	second := *first
	second.conv = first.conversation(first.owner)
	second.execution = fmtID(second.conv, "t1")
	second.open()
	first.exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, first.conv)
	if w := second.post(second.admit(second.token, second.n.id), second.writeCall("kept.md")); ran(w) {
		t.Fatalf("a change ran on another conversation's permission: %s", w.Body)
	}
	second.exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, second.conv)
	first.exec(`UPDATE conversations SET cli_permissions = 'ask' WHERE id = ?`, first.conv)
	if w := second.post(second.admit(second.token, second.n.id), second.writeCall("kept.md")); !ran(w) {
		t.Fatalf("a change did not run on its own conversation's permission: %s", w.Body)
	}
}

func TestASharedConversationIsRefusedInWordsTheAgentCanRead(t *testing.T) {
	c := newComputerTools(t)
	c.allowAll()
	admit := c.admit(c.token, c.n.id)
	c.addParticipant(c.conv)
	w := c.post(admit, listSpacesCall())
	if ran(w) || !strings.Contains(w.Body.String(), `"isError":true`) || !strings.Contains(w.Body.String(), errToolsConversation.Message) {
		t.Fatalf("a shared conversation's call: %d %s", w.Code, w.Body)
	}
}

func TestAnotherComputersCredentialCannotUseThisToken(t *testing.T) {
	c := newComputerTools(t)
	theirs := c.addNode(c.other.id, c.ws, "theirs")
	second := c.addNode(c.owner.id, c.ws, "second")
	for name, node := range map[string]int64{"another person's computer": theirs, "the same person's other computer": second, "no computer": 0} {
		if _, err := c.svc.NodeTools(context.Background(), node, c.token); err == nil {
			t.Errorf("%s: the token was accepted", name)
		}
	}
}

func TestATokenOfOneKindIsWorthNothingAsTheOther(t *testing.T) {
	c := newComputerTools(t)
	if !strings.HasPrefix(c.token, "ttn1.") {
		t.Fatalf("a computer's token reads %q", c.token[:5])
	}
	if status, body := c.listSpaces(c.token); status == http.StatusOK && strings.Contains(body, `"result"`) {
		t.Fatalf("a computer's token worked at /cli-mcp: %d %s", status, body)
	}
	serverToken, err := c.svc.mintToolsToken(toolsClaims{User: c.owner.id, Identity: c.identity(c.owner.id), Workspace: c.ws, Conversation: c.conv, Turn: c.execution})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.svc.NodeTools(context.Background(), c.n.id, serverToken); err == nil {
		t.Fatal("a server turn's token was accepted for the same id on a computer")
	}
	claims := nodeToolsClaims{Node: c.n.id, Execution: c.execution, User: c.owner.id, Workspace: c.ws, Conversation: c.conv,
		Identity: c.identity(c.owner.id), Nonce: c.row.nonce, Deadline: c.row.deadlineAt}
	wrongPrefix, err := sealToken(c.key, toolsTokenPrefix, nodeToolsPurpose, claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.svc.readNodeToolsToken(wrongPrefix); ok {
		t.Fatal("a token sealed for a computer's purpose under the server kind's prefix was read")
	}
	server := toolsClaims{Nonce: "n", User: c.owner.id, Identity: c.identity(c.owner.id), Workspace: c.ws, Conversation: c.conv, Turn: c.execution,
		Expires: time.Now().Add(time.Minute).Unix()}
	proper, err := sealToken(c.svc.shared.Key, toolsTokenPrefix, toolsTokenPurpose, server)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.svc.readToolsToken(proper); !ok {
		t.Fatal("the control server token was not read")
	}
	asNode, err := sealToken(c.svc.shared.Key, nodeToolsPrefix, toolsTokenPurpose, server)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.svc.readToolsToken(asNode); ok {
		t.Fatal("a token sealed for a server turn's purpose under a computer kind's prefix was read")
	}
	for _, junk := range []string{"", "ttn1.", "ttn1.a.b", "Bearer " + c.token, c.token + "x", strings.ToUpper(c.token)} {
		if _, err := c.svc.NodeTools(context.Background(), c.n.id, junk); err == nil {
			t.Errorf("%q accepted", junk)
		}
	}
}

func TestAFreshServiceAcceptsTheTokenUntilItsDeadlineToTheMillisecond(t *testing.T) {
	c := newComputerTools(t)
	clock := &testClock{}
	fresh := &Service{db: c.db, nodeKey: c.key, clock: clock.now, policy: agentpolicy.New(c.db)}
	for _, tc := range []struct {
		at   int64
		want bool
	}{{c.row.deadlineAt - 1, true}, {c.row.deadlineAt, false}, {c.row.deadlineAt + 1, false}} {
		clock.t = time.UnixMilli(tc.at)
		admit, err := fresh.NodeTools(context.Background(), c.n.id, c.token)
		if (err == nil) != tc.want {
			t.Fatalf("at the deadline %+dms: %v", tc.at-c.row.deadlineAt, err)
		}
		if tc.want {
			if _, err := admit(context.Background(), "list_spaces", nil); err != nil {
				t.Fatalf("a call before the deadline: %v", err)
			}
		}
	}
}

func TestACallIsAdmittedAgainAtDispatch(t *testing.T) {
	changes := map[string]func(c *computerTools){
		"the turn is stopped": func(c *computerTools) {
			c.exec(`UPDATE node_turns SET ended_at = started_at, end_kind = 'stopped' WHERE execution = ?`, c.execution)
		},
		"the computer is removed": func(c *computerTools) {
			c.exec(`UPDATE nodes SET removed_at = 1 WHERE id = ?`, c.n.id)
		},
		"the workspace is taken off the computer": func(c *computerTools) {
			c.exec(`DELETE FROM node_workspaces WHERE node_id = ?`, c.n.id)
		},
		"the owner is disabled": func(c *computerTools) {
			c.exec(`UPDATE users SET disabled_at = datetime('now') WHERE id = ?`, c.owner.id)
		},
		"the owner leaves the workspace": func(c *computerTools) {
			c.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, c.ws, c.owner.id)
		},
		"the conversation is archived": func(c *computerTools) {
			c.exec(`UPDATE conversations SET archived_at = datetime('now') WHERE id = ?`, c.conv)
		},
		"others may post in the conversation": func(c *computerTools) { c.addParticipant(c.conv) },
		"the nonce is rotated": func(c *computerTools) {
			c.exec(`UPDATE node_turns SET tools_nonce = ?, tools_seq = 2 WHERE execution = ?`, strings.Repeat("a", 32), c.execution)
		},
		"the account's placement changes": func(c *computerTools) {
			c.exec(`DROP TRIGGER node_turns_end_account_moved`)
			other := c.addNode(c.owner.id, c.ws, "elsewhere")
			c.exec(`UPDATE cli_accounts SET node_id = ? WHERE id = ?`, other, c.acct.id)
			c.exec(`UPDATE cli_accounts SET node_id = ? WHERE id = ?`, c.n.id, c.acct.id)
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			c := newComputerTools(t)
			c.allowAll()
			admit := c.admit(c.token, c.n.id)
			if !ran(c.post(admit, listSpacesCall())) {
				t.Fatal("a live turn's call did not run")
			}
			change(c)
			if w := c.post(admit, listSpacesCall()); ran(w) {
				t.Fatalf("a call after the change ran: %s", w.Body)
			}
			if _, err := c.svc.NodeTools(context.Background(), c.n.id, c.token); err == nil {
				t.Fatal("the token is still accepted at the route")
			}
		})
	}
}

func TestACallAdmittedAfterTheClockPassesTheDeadlineIsRefused(t *testing.T) {
	c := newComputerTools(t)
	clock := &testClock{t: time.Now()}
	c.svc.clock = clock.now
	admit := c.admit(c.token, c.n.id)
	clock.t = time.UnixMilli(c.row.deadlineAt - 1)
	if !ran(c.post(admit, listSpacesCall())) {
		t.Fatal("a call before the deadline did not run")
	}
	clock.t = time.UnixMilli(c.row.deadlineAt)
	if ran(c.post(admit, listSpacesCall())) {
		t.Fatal("a call at the deadline ran")
	}
}

func TestAChangeWaitsForTheOwnersApprovalAndAllowAllLetsItRun(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	if !ran(c.post(admit, listSpacesCall())) {
		t.Fatal("a read-only tool did not run under ask")
	}
	w := c.post(admit, c.writeCall("from-the-computer.md"))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), string(apierr.CodeNodeToolApproval)) || ran(w) {
		t.Fatalf("a change under ask: %d %s", w.Code, w.Body)
	}
	c.allowAll()
	if r := c.post(admit, c.readCall("from-the-computer.md")); !strings.Contains(r.Body.String(), "not found") {
		t.Fatalf("the refused change left a document: %s", r.Body)
	}
	if w := c.post(admit, c.writeCall("from-the-computer.md")); !ran(w) {
		t.Fatalf("a change under allow all: %d %s", w.Code, w.Body)
	}
	if r := c.post(admit, c.readCall("from-the-computer.md")); !ran(r) {
		t.Fatalf("the allowed change is not there: %s", r.Body)
	}
	c.exec(`UPDATE conversations SET cli_permissions = 'ask' WHERE id = ?`, c.conv)
	if w := c.post(admit, c.writeCall("later.md")); w.Code != http.StatusConflict {
		t.Fatalf("a change after allow all was switched off: %d %s", w.Code, w.Body)
	}
}

func TestAReadAlreadyAdmittedFinishesAndAChangeIsRefusedAtTheLastPoint(t *testing.T) {
	c := newComputerTools(t)
	c.allowAll()
	admit := c.admit(c.token, c.n.id)
	reset := func(ctx context.Context, name string, args json.RawMessage) (agenttools.Caller, error) {
		caller, err := admit(ctx, name, args)
		c.exec(`UPDATE conversations SET cli_permissions = 'ask' WHERE id = ?`, c.conv)
		return caller, err
	}
	if w := c.post(reset, listSpacesCall()); !ran(w) {
		t.Fatalf("a read admitted under allow all: %d %s", w.Code, w.Body)
	}
	c.allowAll()
	if w := c.post(reset, c.writeCall("admitted.md")); ran(w) || !strings.Contains(w.Body.String(), string(apierr.CodeNodeToolApprovalRefused)) {
		t.Fatalf("a change admitted under allow all and reset before it wrote: %d %s", w.Code, w.Body)
	}
	if w := c.post(c.admit(c.token, c.n.id), c.writeCall("next.md")); w.Code != http.StatusConflict || ran(w) {
		t.Fatalf("the next change after the reset: %d %s", w.Code, w.Body)
	}
	if r := c.post(c.admit(c.token, c.n.id), c.readCall("admitted.md")); !strings.Contains(r.Body.String(), "not found") {
		t.Fatalf("the refused change left a document: %s", r.Body)
	}
}

func TestACallActsAsTheTurnsOwnerInTheirOwnConversation(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	other := c.privateSpace(c.other)
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{
		"name": "read_doc", "arguments": map[string]any{"space_id": other, "path": "any.md"}}})
	w := c.post(admit, string(b))
	if ran(w) || !strings.Contains(w.Body.String(), "not found") {
		t.Fatalf("a read of another person's space: %d %s", w.Code, w.Body)
	}
	caller, err := admit(context.Background(), "list_spaces", nil)
	if err != nil || !reflect.DeepEqual(caller, agenttools.Caller{Workspace: c.ws, User: c.owner.id, Conversation: c.conv, Computer: c.n.id}) {
		t.Fatalf("caller %+v: %v", caller, err)
	}
}

func TestAComputerCannotCallWhatItIsNotOffered(t *testing.T) {
	c := newComputerTools(t)
	c.allowAll()
	admit := c.admit(c.token, c.n.id)
	for _, name := range []string{"search_conversations", "routine_notify", "browser_open", "no_such_tool"} {
		if _, err := admit(context.Background(), name, nil); err == nil {
			t.Errorf("%s was admitted", name)
		}
	}
}

func TestTheRowsDeadlineHoldsWhateverTheTokenSays(t *testing.T) {
	c := newComputerTools(t)
	long := nodeToolsClaims{Node: c.n.id, Execution: c.execution, User: c.owner.id, Workspace: c.ws, Conversation: c.conv,
		Identity: c.identity(c.owner.id), Nonce: c.row.nonce, Deadline: c.row.deadlineAt + int64(time.Hour/time.Millisecond)}
	token, err := sealToken(c.key, nodeToolsPrefix, nodeToolsPurpose, long)
	if err != nil {
		t.Fatal(err)
	}
	clock := &testClock{t: time.UnixMilli(c.row.deadlineAt)}
	c.svc.clock = clock.now
	if _, err := c.svc.NodeTools(context.Background(), c.n.id, token); err == nil {
		t.Fatal("a token that names a later deadline than its row's was accepted")
	}
}

func TestATurnWhoseTokenCannotBeMadeEndsAndSendsNothing(t *testing.T) {
	e := newTurnEnv(t)
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.svc.SetNodeTools(key)
	e.svc.mintNodeTools = func(nodeRow, string) (string, error) { return "", context.DeadlineExceeded }
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if n.count(http.MethodPost, "/turns") != 0 {
		t.Fatalf("a start left with no token: %v", n.paths())
	}
	ended, kind, _, _ := e.rowState(fmtID(conv, "t1"))
	if !ended || kind != "failed_start" {
		t.Fatalf("the row ended %v as %q", ended, kind)
	}
	var open int
	if err := e.db.QueryRow(`SELECT count(*) FROM node_turns WHERE ended_at IS NULL`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("%d rows are still open: %v", open, err)
	}
}

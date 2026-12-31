//go:build unix

package cliaccounts

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/guidance"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/usage"
	"taskto.ai/taskto/internal/usageprices"
)

type sentInput struct {
	agent int64
	in    agentrt.Input
}

type scriptedRuntime struct {
	conversations.Runtime
	mu     sync.Mutex
	models map[int64]agentrt.ModelRef
	sent   []sentInput
	fail   error
	busy   bool
	works  bool
	slow   time.Duration
	revs   map[int64]int64
	setErr error
	lands  bool
	onSet  func(context.Context) error
}

func (rt *scriptedRuntime) CreateConversationOn(_ context.Context, m agentrt.ModelRef) (int64, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	id := int64(9000 + len(rt.models) + 1)
	rt.models[id] = m
	return id, nil
}

func (rt *scriptedRuntime) Model(_ context.Context, id int64) (agentrt.ModelState, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return agentrt.ModelState{ModelRef: rt.models[id], Revision: startRevision + rt.revs[id]}, nil
}

func (rt *scriptedRuntime) SetModel(ctx context.Context, id, revision int64, m agentrt.ModelRef) (int64, error) {
	if rt.onSet != nil {
		if err := rt.onSet(ctx); err != nil {
			return 0, err
		}
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.setErr != nil && !rt.lands {
		return 0, rt.setErr
	}
	if revision != startRevision+rt.revs[id] {
		return 0, &agentrt.StatusError{Code: http.StatusConflict, Message: "the model changed"}
	}
	if rt.revs == nil {
		rt.revs = map[int64]int64{}
	}
	rt.models[id] = m
	rt.revs[id]++
	return startRevision + rt.revs[id], rt.setErr
}

func (rt *scriptedRuntime) Submit(_ context.Context, id int64, in agentrt.Input) (int64, error) {
	time.Sleep(rt.slow)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.fail != nil {
		return 0, rt.fail
	}
	if in.OfferedTools != nil && in.DeniedClasses != nil {
		return 0, &agentrt.StatusError{Code: http.StatusBadRequest, Message: "offeredTools must be sent without deniedClasses"}
	}
	rt.sent = append(rt.sent, sentInput{agent: id, in: in})
	return int64(len(rt.sent)), nil
}

func (rt *scriptedRuntime) Busy(_ context.Context, id int64) (bool, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	working := rt.works && slices.ContainsFunc(rt.sent, func(in sentInput) bool { return in.agent == id })
	return rt.busy || working, nil
}

func (rt *scriptedRuntime) Wait(_ context.Context, submission int64) (agentrt.Settled, error) {
	if submission == 0 {
		return agentrt.Settled{}, errors.New("no such submission")
	}
	return agentrt.Settled{Status: "done"}, nil
}

func (rt *scriptedRuntime) Entries(context.Context, int64, int64, int) (json.RawMessage, error) {
	return json.RawMessage(`{"entries":[]}`), nil
}

func (rt *scriptedRuntime) made() int {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return len(rt.models)
}

func (rt *scriptedRuntime) inputs() []sentInput {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return slices.Clone(rt.sent)
}

type assistantEnv struct {
	*turnEnv
	accounts *auth.Service
	convs    *conversations.Service
	agent    *agenttools.Service
	rt       *scriptedRuntime
	files    *fakeFiles
	relay    *relayWorker
}

func newAssistantEnv(t *testing.T, mode Mode) *assistantEnv {
	t.Helper()
	e, tools := newToolsEnvIn(t, mode)
	rt := &scriptedRuntime{models: map[int64]agentrt.ModelRef{}}
	a := &assistantEnv{turnEnv: e, agent: tools, rt: rt, files: newFakeFiles()}
	a.files.prepare = clifiles.Prepared{Available: true}
	e.svc.SetFiles(a.files)
	a.accounts = auth.New(e.db, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, SetupToken: setupToken})
	a.useRuntime(rt)
	return a
}

func (a *assistantEnv) useRuntime(rt conversations.Runtime) {
	a.convs = conversations.New(a.db, func(context.Context) (conversations.Runtime, error) { return rt, nil })
	a.t.Cleanup(func() { _ = a.convs.Close(context.Background()) })
	a.convs.SetCapabilities(func(int64, int64) string { return "must-not-pass" })
	a.convs.SetPolicy(agentpolicy.New(a.db))
	a.convs.SetCLIQuestions(a.svc)
	a.convs.SetAssistantTurns(a.agent.AssistantTurn)
	a.convs.SetSkillIndex(func(context.Context, int64, int64, int64) string { return "the index" })
	a.convs.SetAssistantCLIs(a.svc, a.agent.AssistantCLICapability)
	a.svc.SetAssistantPrincipals(a.convs)
	a.agent.SetConversations(a.convs)
	mux := http.NewServeMux()
	a.convs.Routes(mux, a.accounts)
	before, mine := a.h, auth.CSRF(mux)
	a.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/conversations") || strings.Contains(r.URL.Path, "/assistant-requests/") {
			mine.ServeHTTP(w, r)
			return
		}
		before.ServeHTTP(w, r)
	})
	a.tools = a.svc.TurnRoutes(a.agent.AuthorizeCLI)
}

func (a *assistantEnv) grant(c *client, open, cli string) auth.AssistantClient {
	return a.grantWith(c, open, cli, false)
}

func (a *assistantEnv) grantWith(c *client, open, cli string, accounts bool) auth.AssistantClient {
	a.t.Helper()
	body := map[string]any{"name": "writer", "read_conversations": true, "assistant": map[string]any{"open": open, "change": true, "host": "client.example", "cli": cli, "questions": true, "files": true, "turn_files": true, "attach": true, "skills": true, "cli_accounts": accounts}}
	rec := c.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", a.ws), body)
	expect(a.t, rec, http.StatusCreated)
	got := auth.AssistantClient{Accounts: a.accounts, User: c.id}
	t := &got.Token
	if err := a.db.QueryRow(`SELECT id, workspace_id, scope_revision, read_conversations, file_tools, assistant FROM access_tokens WHERE user_id = ? ORDER BY id DESC LIMIT 1`, c.id).
		Scan(&t.ID, &t.WorkspaceID, &t.ScopeRevision, &t.ReadConversations, &t.FileTools, &t.Assistant); err != nil {
		a.t.Fatal(err)
	}
	return got
}

func (a *assistantEnv) ask(who auth.AssistantClient, cli cliworker.CLI) (conversations.AssistantResult, error) {
	return a.convs.AssistantOpen(a.t.Context(), who, conversations.AssistantPrompt{Prompt: "fix it", Provider: "cli-" + string(cli), Model: "default"})
}

func (a *assistantEnv) decide(c *client, request int64, accept bool) *httptest.ResponseRecorder {
	return c.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", a.ws, request), map[string]any{"accept": accept})
}

type assistantChat struct {
	id         int64
	capability string
}

func (a *assistantEnv) accepted(who auth.AssistantClient, cli cliworker.CLI) assistantChat {
	a.t.Helper()
	asked, err := a.ask(who, cli)
	if err != nil {
		a.t.Fatal(err)
	}
	rec := a.decide(a.owner, asked.Request, true)
	expect(a.t, rec, http.StatusNoContent)
	state, err := a.convs.AssistantStatus(a.t.Context(), who, asked.Request)
	if err != nil || state.State != "started" || state.Conversation == 0 {
		a.t.Fatalf("accepted request = %+v, %v", state, err)
	}
	inputs := a.rt.inputs()
	return assistantChat{id: state.Conversation, capability: inputs[len(inputs)-1].in.Capability}
}

func (a *assistantEnv) call(ctx context.Context, capability, path string, body any) (int, []cliworker.Event, string) {
	if b, ok := body.(turnBody); ok && b.ModelRevision == nil {
		rev := int64(startRevision)
		b.ModelRevision = &rev
		body = b
	}
	raw, _ := json.Marshal(body)
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+capability)
	rec := httptest.NewRecorder()
	a.tools.ServeHTTP(rec, r)
	var events []cliworker.Event
	if rec.Header().Get("Content-Type") == "application/x-ndjson" {
		sc := bufio.NewScanner(bytes.NewReader(rec.Body.Bytes()))
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var ev cliworker.Event
			if json.Unmarshal(sc.Bytes(), &ev) == nil {
				events = append(events, ev)
			}
		}
	}
	return rec.Code, events, rec.Body.String()
}

func TestACodingCLIIsSentNoQuestionToolsOrSkills(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.owner.connect(cliworker.Claude)
	who := a.grant(a.owner, "automatic", "ask")
	chat := a.accepted(who, cliworker.Claude)
	if _, err := a.convs.AssistantAction(t.Context(), who, "send_message", chat.id, "more", nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := a.convs.AssistantOpen(t.Context(), who, conversations.AssistantPrompt{Prompt: "text"}); err != nil {
		t.Fatal(err)
	}
	sent := a.rt.inputs()
	for _, s := range sent[:2] {
		if s.in.Skills != "" || s.in.OfferedTools != nil || s.in.DeniedClasses == nil || !strings.HasPrefix(s.in.Capability, "ttassistcli1.") {
			t.Errorf("a coding CLI was sent %+v", s.in)
		}
	}
	if s := sent[2].in; s.Skills != "the index" || !slices.Contains(s.OfferedTools, "ask_question") || !slices.Contains(s.OfferedTools, "read_doc") || s.DeniedClasses != nil || !strings.HasPrefix(s.Capability, "ttassist1.") {
		t.Errorf("a text conversation was sent %+v", s)
	}
}

func claudeTurn(turn string) turnBody {
	return turnBody{Turn: turn, CLI: "claude", Model: "default", Prompt: "fix it"}
}

func (a *assistantEnv) runs(chat assistantChat, turn string) cliworker.Event {
	a.t.Helper()
	code, events, body := a.call(a.t.Context(), chat.capability, "/cli/turn", claudeTurn(turn))
	if code != http.StatusOK || len(events) == 0 || done(events).Status != cliworker.StatusOK {
		a.t.Fatalf("turn %s = %d %s", turn, code, body)
	}
	return done(events)
}

func (a *assistantEnv) refused(chat assistantChat, turn string) string {
	a.t.Helper()
	before := a.claudeRuns()
	code, events, body := a.call(a.t.Context(), chat.capability, "/cli/turn", claudeTurn(turn))
	if code == http.StatusOK && len(events) > 0 && done(events).Status == cliworker.StatusOK {
		a.t.Fatalf("turn %s ran: %s", turn, body)
	}
	if n := a.claudeRuns(); n != before {
		a.t.Fatalf("turn %s started the CLI: %d runs, had %d", turn, n, before)
	}
	return body
}

func (a *assistantEnv) claudeConfig() string { return a.dirs(a.owner.id).Config(cliworker.Claude) }

func (a *assistantEnv) claudeRuns() int { return len(turnCalls(a.t, a.claudeConfig())) }

func (a *assistantEnv) question(chat assistantChat) cliworker.PermissionRequest {
	a.t.Helper()
	var asked []cliworker.PermissionRequest
	eventually(a.t, "no question came", func() bool {
		asked, _ = a.svc.Questions(context.Background(), a.owner.id, chat.id)
		return len(asked) == 1
	})
	return asked[0]
}

func codeOf(err error) apierr.Code {
	var refused *apierr.Error
	if errors.As(err, &refused) {
		return refused.Code
	}
	return ""
}

func TestAnAssistantsCLIRunsOnlyAfterTheOwnerAccepts(t *testing.T) {
	for _, open := range []string{"ask", "automatic"} {
		t.Run(open, func(t *testing.T) {
			a := newAssistantEnv(t, Container)
			a.owner.connect(cliworker.Claude)
			who := a.grant(a.owner, open, "ask")
			asked, err := a.ask(who, cliworker.Claude)
			if err != nil || asked.State != "pending" || asked.Request == 0 || asked.Conversation != 0 {
				t.Fatalf("asked = %+v, %v", asked, err)
			}
			if a.rt.made() != 0 || len(a.rt.inputs()) != 0 || a.claudeRuns() != 0 {
				t.Fatal("something ran before the owner accepted")
			}
			if rec := a.decide(a.other, asked.Request, true); rec.Code != http.StatusNotFound {
				t.Fatalf("another person's decision = %d", rec.Code)
			}
			if rec := a.decide(a.owner, asked.Request, false); rec.Code != http.StatusNoContent {
				t.Fatalf("decline = %d %s", rec.Code, rec.Body)
			}
			if a.rt.made() != 0 {
				t.Fatal("a declined request started")
			}
			chat := a.accepted(who, cliworker.Claude)
			if d := a.runs(chat, "t1"); !strings.HasSuffix(d.Text, "fix it") {
				t.Fatalf("done = %+v", d)
			}
			var decided string
			if err := a.db.QueryRow(`SELECT group_concat(json_extract(details, '$.accepted') || json_extract(details, '$.cli'), ',') FROM audit_events WHERE action = 'assistant_request_decided'`).Scan(&decided); err != nil || decided != "0claude,1claude" {
				t.Fatalf("audited %q, %v", decided, err)
			}
		})
	}
}

func TestAnAssistantWithoutTheSwitchNeverAsksForACLI(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.owner.connect(cliworker.Claude)
	for _, tc := range [][2]string{{"ask", "off"}, {"automatic", "off"}, {"blocked", "ask"}} {
		if out, err := a.ask(a.grant(a.owner, tc[0], tc[1]), cliworker.Claude); err == nil {
			t.Errorf("open %s, cli %s: %+v", tc[0], tc[1], out)
		}
	}
	var n int
	if err := a.db.QueryRow(`SELECT count(*) FROM assistant_starts`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d requests, %v", n, err)
	}
}

func TestAnAssistantsCLIRunsInContainerModeOnly(t *testing.T) {
	for _, mode := range []Mode{Local, LocalUnsafe} {
		t.Run(string(mode), func(t *testing.T) {
			a := newAssistantEnv(t, mode)
			if mode == LocalUnsafe {
				a.owner.connect(cliworker.Claude)
			}
			who := a.grant(a.owner, "ask", "ask")
			if _, err := a.ask(who, cliworker.Claude); codeOf(err) != apierr.CodeAssistantCLIUnavailable || !strings.Contains(err.Error(), "container") {
				t.Fatalf("asked in %s mode: %v", mode, err)
			}
		})
	}
	a := newAssistantEnv(t, Container)
	a.owner.connect(cliworker.Claude)
	chat := a.accepted(a.grant(a.owner, "ask", "ask"), cliworker.Claude)
	a.svc.mode = LocalUnsafe
	if body := a.refused(chat, "t1"); !strings.Contains(body, errAssistantBoundary.Error()) {
		t.Fatalf("turn outside container mode: %s", body)
	}
}

func TestAnAssistantNeverRunsACLIThatCantAskFirst(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who := a.grant(a.owner, "ask", "ask")
	for _, cli := range []cliworker.CLI{cliworker.Antigravity, cliworker.OpenCode, "unknown"} {
		if out, err := a.ask(who, cli); !errors.Is(err, conversations.ErrAssistantRequest) {
			t.Errorf("%s: %+v, %v", cli, out, err)
		}
		p := conversations.Principal{Assistant: conversations.AssistantCLITurn{CLI: string(cli), Token: 1}}
		if err := a.svc.assistantMay(p, cli); !errors.Is(err, errAssistantCantAsk) {
			t.Errorf("%s may run: %v", cli, err)
		}
	}
}

func TestAnAssistantsTurnStaysOnTheCLITheOwnerAccepted(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.owner.connect(cliworker.Claude)
	a.owner.connect(cliworker.Codex)
	who := a.grant(a.owner, "ask", "ask")
	chat := a.accepted(who, cliworker.Claude)
	body := claudeTurn("t1")
	body.CLI = "codex"
	_, events, raw := a.call(t.Context(), chat.capability, "/cli/turn", body)
	if len(events) == 0 || done(events).Status != cliworker.StatusFailed || !strings.Contains(raw, errAssistantOtherCLI.Error()) {
		t.Fatalf("another CLI's turn = %s", raw)
	}
	a.rt.mu.Lock()
	for id := range a.rt.models {
		a.rt.models[id] = agentrt.ModelRef{Provider: "cli-codex", ModelID: "default"}
	}
	a.rt.mu.Unlock()
	sent := len(a.rt.inputs())
	if _, err := a.convs.AssistantAction(t.Context(), who, "send_message", chat.id, "more", nil, 0); err == nil || len(a.rt.inputs()) != sent {
		t.Fatalf("a message went to another CLI: %v", err)
	}
}

func TestAnAssistantsTurnNeverRunsOnAPairedComputer(t *testing.T) {
	a := newAssistantEnv(t, Container)
	n := a.realNode(a.owner.id, clitest.Scenario{})
	a.accountOnNode(n, "claude", cliworker.Claude, 1)
	who := a.grant(a.owner, "ask", "ask")
	if _, err := a.ask(who, cliworker.Claude); codeOf(err) != apierr.CodeAssistantCLIUnavailable {
		t.Fatalf("asked with only a computer's account: %v", err)
	}
	if err := assistantChoice(conversations.Principal{Assistant: conversations.AssistantCLITurn{CLI: "claude", Token: 1}}, choice{row: row{node: n.id}}); !errors.Is(err, errAssistantComputer) {
		t.Fatalf("a computer's account was chosen: %v", err)
	}

	b := newAssistantEnv(t, Container)
	b.owner.connect(cliworker.Claude)
	chat := b.accepted(b.grant(b.owner, "ask", "ask"), cliworker.Claude)
	m := b.realNode(b.owner.id, clitest.Scenario{})
	if _, err := b.db.Exec(`UPDATE cli_accounts SET node_id = ?, state = 'connected' WHERE user_id = ?`, m.id, b.owner.id); err != nil {
		t.Fatal(err)
	}
	b.refused(chat, "t1")
	for _, p := range m.paths() {
		if strings.Contains(p, "/turns") && strings.HasPrefix(p, http.MethodPost) {
			t.Fatalf("the computer was asked to run a turn: %v", m.paths())
		}
	}
}

func TestAnAssistantsTurnGetsNoFilesNoToolsAndNoSkills(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.withSkills(map[int64]string{a.owner.id: indexOne})
	a.owner.connect(cliworker.Claude)
	clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{MCP: []clitest.MCPCall{{Tool: "list_spaces"}}})
	chat := a.accepted(a.grant(a.owner, "ask", "ask"), cliworker.Claude)
	d := a.runs(chat, "t1")
	if !strings.Contains(d.Text, "not in files/") {
		t.Errorf("the CLI wasn't told it has no files: %q", d.Text)
	}
	if n := len(a.files.turns()); n != 0 {
		t.Errorf("files prepared %d times", n)
	}
	select {
	case <-a.files.finished:
		t.Error("files collected after the turn")
	default:
	}
	calls := turnCalls(t, a.claudeConfig())
	call := calls[len(calls)-1]
	if slices.Contains(call.Args, "--mcp-config") || !slices.Contains(call.Args, "--strict-mcp-config") {
		t.Errorf("args = %v", call.Args)
	}
	for _, v := range call.Env {
		if strings.HasPrefix(v, "TASKTO_TOOLS_TOKEN=") || strings.Contains(v, chat.capability) {
			t.Errorf("the CLI got a token: %s", strings.SplitN(v, "=", 2)[0])
		}
	}
	if strings.Contains(call.Prompt, indexOne) {
		t.Errorf("the prompt carries skills: %q", call.Prompt)
	}
	ordinary := conversations.Principal{Workspace: a.ws, User: a.owner.id, Conversation: a.conversation(a.owner)}
	if carried, _, err := a.svc.carrySkills(t.Context(), ordinary, true); err != nil || !strings.Contains(carried.Skills, indexOne) {
		t.Fatalf("an ordinary turn carries %+v, %v", carried, err)
	}
	ordinary.Assistant = conversations.AssistantCLITurn{CLI: "claude", Token: 1}
	if carried, private, err := a.svc.carrySkills(t.Context(), ordinary, true); err != nil || private || carried != (guidance.Sections{}) {
		t.Errorf("an assistant's turn carries %+v, %v", carried, err)
	}
	if d := a.runs(chat, "t2"); !strings.Contains(d.Text, "turn 2 of this session") {
		t.Errorf("the next turn started over: %q", d.Text)
	}
}

func TestAnAssistantsCapabilityOpensNoTool(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.owner.connect(cliworker.Claude)
	chat := a.accepted(a.grant(a.owner, "ask", "ask"), cliworker.Claude)
	for _, path := range []string{"/tools/list_spaces", "/tools/read_doc"} {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		r.Header.Set("Authorization", "Bearer "+chat.capability)
		rec := httptest.NewRecorder()
		a.agent.ServeHTTP(rec, r)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d %s", path, rec.Code, rec.Body)
		}
	}
	if _, err := conversations.PrincipalOf(t.Context(), a.db, chat.id); !errors.Is(err, conversations.ErrInactive) {
		t.Errorf("the ordinary principal names the owner: %v", err)
	}
	parts := strings.Split(chat.capability, ".")
	for i := 1; i < len(parts); i++ {
		forged := slices.Clone(parts)
		forged[i] = "1" + forged[i]
		if code, _, body := a.call(t.Context(), strings.Join(forged, "."), "/cli/turn", claudeTurn("f1")); code != http.StatusUnauthorized {
			t.Errorf("part %d changed = %d %s", i, code, body)
		}
	}
	if a.claudeRuns() != 0 {
		t.Error("a forged capability ran the CLI")
	}
}

func TestAnAssistantsTurnAlwaysAsksTheOwner(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.owner.connect(cliworker.Claude)
	who := a.grant(a.owner, "ask", "ask")
	chat := a.accepted(who, cliworker.Claude)
	path := fmt.Sprintf("/api/workspaces/%d/conversations/%d", a.ws, chat.id)
	rec := a.owner.do(http.MethodPatch, path, map[string]any{"cli_permissions": "allow_all"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), string(apierr.CodeAssistantAsksOnly)) {
		t.Fatalf("allow everything = %d %s", rec.Code, rec.Body)
	}
	if _, err := a.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, chat.id); err != nil {
		t.Fatal(err)
	}
	clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}})
	ended := make(chan []cliworker.Event, 1)
	go func() {
		_, events, _ := a.call(context.Background(), chat.capability, "/cli/turn", claudeTurn("t1"))
		ended <- events
	}()
	q := a.question(chat)
	if workspace, agent, err := a.convs.PermissionOwner(t.Context(), a.db, a.owner.id, chat.id); err != nil || workspace != a.ws || agent == 0 {
		t.Fatalf("permission notice owner: workspace %d, agent %d, error %v", workspace, agent, err)
	}
	if _, err := a.convs.AssistantAction(t.Context(), who, "wait_conversation", chat.id, "", nil, 1); err != nil {
		t.Fatal(err)
	}
	if again := a.question(chat); again.ID != q.ID {
		t.Fatalf("the question changed: %+v", again)
	}
	answer := path + "/cli-permissions/" + q.ID
	if rec := a.other.do(http.MethodPost, answer, map[string]any{"allow": true}); rec.Code != http.StatusNotFound {
		t.Fatalf("another person's answer = %d", rec.Code)
	}
	expect(t, a.owner.do(http.MethodPost, answer, map[string]any{"allow": true}), http.StatusNoContent)
	if events := <-ended; len(events) == 0 || !strings.Contains(done(events).Text, "tool Bash: ran") {
		t.Fatalf("turn = %+v", events)
	}
}

func TestTheRightToFurtherTurnsEnds(t *testing.T) {
	for name, end := range map[string]func(a *assistantEnv, who auth.AssistantClient, chat assistantChat){
		"revoked": func(a *assistantEnv, who auth.AssistantClient, _ assistantChat) {
			expect(a.t, a.owner.do(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/tokens/%d", a.ws, who.Token.ID), nil), http.StatusNoContent)
		},
		"switched off": func(a *assistantEnv, who auth.AssistantClient, _ assistantChat) {
			a.rescope(who, "off")
		},
		"another permission changed": func(a *assistantEnv, who auth.AssistantClient, _ assistantChat) {
			a.rescope(who, "ask")
		},
		"shared, then not": func(a *assistantEnv, _ auth.AssistantClient, chat assistantChat) {
			a.sql(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, chat.id, a.other.id)
			a.sql(`DELETE FROM conversation_members WHERE conversation_id = ?`, chat.id)
		},
		"archived, then not": func(a *assistantEnv, _ auth.AssistantClient, chat assistantChat) {
			a.sql(`UPDATE conversations SET archived_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, chat.id)
			a.sql(`UPDATE conversations SET archived_at = NULL WHERE id = ?`, chat.id)
		},
		"trashed, then not": func(a *assistantEnv, _ auth.AssistantClient, chat assistantChat) {
			a.sql(`UPDATE conversations SET trashed_at = 1 WHERE id = ?`, chat.id)
			a.sql(`UPDATE conversations SET trashed_at = NULL WHERE id = ?`, chat.id)
		},
		"concluded": func(a *assistantEnv, who auth.AssistantClient, chat assistantChat) {
			a.sql(`UPDATE assistant_starts SET concluded = 1 WHERE conversation_id = ?`, chat.id)
		},
		"shared": func(a *assistantEnv, _ auth.AssistantClient, chat assistantChat) {
			a.sql(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, chat.id, a.other.id)
		},
		"archived": func(a *assistantEnv, _ auth.AssistantClient, chat assistantChat) {
			a.sql(`UPDATE conversations SET archived_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, chat.id)
		},
		"trashed": func(a *assistantEnv, _ auth.AssistantClient, chat assistantChat) {
			a.sql(`UPDATE conversations SET trashed_at = 1 WHERE id = ?`, chat.id)
		},
		"expired": func(a *assistantEnv, who auth.AssistantClient, _ assistantChat) {
			a.sql(`UPDATE access_tokens SET expires_at = '2020-01-01T00:00:00.000Z' WHERE id = ?`, who.Token.ID)
		},
		"taken over": func(a *assistantEnv, _ auth.AssistantClient, chat assistantChat) {
			a.sql(`UPDATE conversations SET tools_held = 0 WHERE id = ?`, chat.id)
		},
		"never accepted as a CLI": func(a *assistantEnv, _ auth.AssistantClient, chat assistantChat) {
			a.sql(`UPDATE assistant_starts SET accepted_cli = NULL WHERE conversation_id = ?`, chat.id)
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAssistantEnv(t, Container)
			a.owner.connect(cliworker.Claude)
			who := a.grant(a.owner, "ask", "ask")
			chat := a.accepted(who, cliworker.Claude)
			a.runs(chat, "t1")
			end(a, who, chat)
			a.refused(chat, "t2")
			sent := len(a.rt.inputs())
			if _, err := a.convs.AssistantAction(t.Context(), who, "send_message", chat.id, "more", nil, 0); err == nil || len(a.rt.inputs()) != sent {
				t.Fatalf("a message was sent after the right ended: %v", err)
			}
		})
	}
}

func (a *assistantEnv) rescope(who auth.AssistantClient, cli string) {
	a.t.Helper()
	body := map[string]any{"read_conversations": true, "scope_revision": who.Token.ScopeRevision, "assistant": map[string]any{"open": "ask", "change": true, "files": true, "host": "client.example", "cli": cli}}
	expect(a.t, a.owner.do(http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/tokens/%d", a.ws, who.Token.ID), body), http.StatusNoContent)
}

func (a *assistantEnv) sql(query string, args ...any) {
	a.t.Helper()
	if _, err := a.db.Exec(query, args...); err != nil {
		a.t.Fatal(err)
	}
}

func TestTheOwnersStopWorksAfterTheTokenIsRevoked(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.owner.connect(cliworker.Claude)
	who := a.grant(a.owner, "ask", "ask")
	chat := a.accepted(who, cliworker.Claude)
	clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{SleepMS: 20000})
	ended := make(chan []cliworker.Event, 1)
	go func() {
		_, events, _ := a.call(context.Background(), chat.capability, "/cli/turn", claudeTurn("t1"))
		ended <- events
	}()
	eventually(t, "the turn didn't start", func() bool { return a.claudeRuns() == 1 })
	a.sql(`DELETE FROM access_tokens WHERE id = ?`, who.Token.ID)
	if code, _, body := a.call(t.Context(), chat.capability, "/cli/stop", map[string]any{"turn": "t1"}); code >= 300 {
		t.Fatalf("stop = %d %s", code, body)
	}
	select {
	case events := <-ended:
		if len(events) == 0 || done(events).Status != cliworker.StatusStopped {
			t.Fatalf("turn = %+v", events)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the turn went on")
	}
}

func TestOneRunningCLITurnPerToken(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.owner.connect(cliworker.Claude)
	who := a.grant(a.owner, "ask", "ask")
	first := a.accepted(who, cliworker.Claude)
	second := a.accepted(who, cliworker.Claude)
	waiting, err := a.ask(who, cliworker.Claude)
	if err != nil {
		t.Fatal(err)
	}
	sibling := a.accepted(a.grant(a.owner, "ask", "ask"), cliworker.Claude)
	clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{SleepMS: 20000})
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		a.call(context.Background(), first.capability, "/cli/turn", claudeTurn("t1"))
	}()
	eventually(t, "the turn didn't start", func() bool { return a.claudeRuns() == 1 })
	clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{})
	if body := a.refused(second, "t1"); !strings.Contains(body, errAssistantBusy.Error()) {
		t.Fatalf("a second turn = %s", body)
	}
	if _, err := a.convs.AssistantAction(t.Context(), who, "send_message", second.id, "more", nil, 0); codeOf(err) != apierr.CodeAssistantCLIBusy {
		t.Fatalf("a message to the second = %v", err)
	}
	rec := a.decide(a.owner, waiting.Request, true)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), string(apierr.CodeAssistantCLIBusy)) {
		t.Fatalf("accepting while busy = %d %s", rec.Code, rec.Body)
	}
	if state, err := a.convs.AssistantStatus(t.Context(), who, waiting.Request); err != nil || state.State != "pending" {
		t.Fatalf("the refused acceptance left %+v, %v", state, err)
	}
	a.runs(sibling, "t1")
	a.call(t.Context(), first.capability, "/cli/stop", map[string]any{"turn": "t1"})
	<-ended
	a.runs(second, "t2")
	expect(t, a.decide(a.owner, waiting.Request, true), http.StatusNoContent)
}

func TestThePolicyBindsAnAssistantsCLIAtEveryStep(t *testing.T) {
	external := []string{string(agenttools.ClassExternal)}
	for name, tc := range map[string]struct {
		change func(*agentpolicy.Update)
		code   apierr.Code
	}{
		"personal logins": {denyPersonalLogins, apierr.CodeAgentPolicyModelDenied},
		"models":          {allowModels("claude/opus"), apierr.CodeAgentPolicyModelDenied},
		"external":        {func(u *agentpolicy.Update) { u.DeniedClasses = &external }, apierr.CodeAgentToolDenied},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAssistantEnv(t, Container)
			a.owner.connect(cliworker.Claude)
			who := a.grant(a.owner, "ask", "ask")
			chat := a.accepted(who, cliworker.Claude)
			waiting, err := a.ask(who, cliworker.Claude)
			if err != nil {
				t.Fatal(err)
			}
			a.policy(a.ws, tc.change)
			made, sent := a.rt.made(), len(a.rt.inputs())
			p := conversations.Principal{Workspace: a.ws, User: a.owner.id, Assistant: conversations.AssistantCLITurn{CLI: "claude", Token: who.Token.ID, Revision: who.Token.ScopeRevision}}
			err = a.svc.AdmitAssistantCLI(t.Context(), p, agentrt.ModelRef{ModelID: "default"}, false)
			denied, isDenied := agentpolicy.AsDenied(err)
			if codeOf(err) != tc.code && (!isDenied || tc.code != apierr.CodeAgentPolicyModelDenied) {
				t.Errorf("admission = %v (%v)", err, denied)
			}
			if out, err := a.ask(who, cliworker.Claude); err == nil {
				t.Errorf("a request was queued: %+v", out)
			}
			if rec := a.decide(a.owner, waiting.Request, true); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), string(tc.code)) {
				t.Errorf("acceptance = %d %s", rec.Code, rec.Body)
			}
			if state, err := a.convs.AssistantStatus(t.Context(), who, waiting.Request); err != nil || state.State != "pending" {
				t.Errorf("the refused acceptance left %+v, %v", state, err)
			}
			if a.rt.made() > made+1 || len(a.rt.inputs()) != sent {
				t.Error("an input was sent against the policy")
			}
			a.refused(chat, "t1")
		})
	}
}

func TestTheSpendingCapBindsAnAssistantsCLIAtEveryStep(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.owner.addShared(a.ws, cliworker.Claude, newProvider(t).URL)
	who := a.grant(a.owner, "ask", "ask")
	chat := a.accepted(who, cliworker.Claude)
	waiting, err := a.ask(who, cliworker.Claude)
	if err != nil {
		t.Fatal(err)
	}
	a.capAt("1", 1_000_000, usage.FundingWorkspaceCLIAccount)
	a.convs.SetBudgets(budgets.New(a.db, usageprices.New(a.db)))
	var over *budgets.ExceededError
	if _, err := a.ask(who, cliworker.Claude); !errors.As(err, &over) {
		t.Errorf("a request over the cap = %v", err)
	}
	if rec := a.decide(a.owner, waiting.Request, true); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), string(apierr.CodeBudgetExceeded)) {
		t.Errorf("acceptance over the cap = %d %s", rec.Code, rec.Body)
	}
	code, _, body := a.call(t.Context(), chat.capability, "/cli/turn", claudeTurn("t1"))
	wantTurnOverCap(t, code, body)
	if n := a.reservations(); n != 0 {
		t.Errorf("%d reservations held by refused turns", n)
	}
}

func TestAnAssistantsTurnOnASharedAccountEndsAtTheProxyWithTheToken(t *testing.T) {
	a := newAssistantEnv(t, Container)
	shared := a.owner.addShared(a.ws, cliworker.Claude, newProvider(t).URL)
	who := a.grant(a.owner, "ask", "ask")
	chat := a.accepted(who, cliworker.Claude)
	a.runs(chat, "t1")
	claims := proxyClaims{Account: shared.ID, User: a.owner.id, Identity: a.acct(a.owner.id).Identity, Workspace: a.ws, Conversation: chat.id, Turn: "live"}
	ordinary, err := a.svc.mintToken(claims)
	if err != nil {
		t.Fatal(err)
	}
	if res := proxyCall(t, a.turnEnv, ordinary, "/cli-proxy/v1/messages"); res.StatusCode == http.StatusOK {
		t.Fatal("a token of an ordinary turn passed for an assistant's conversation")
	}
	claims.Assistant = true
	mine, err := a.svc.mintToken(claims)
	if err != nil {
		t.Fatal(err)
	}
	if res := proxyCall(t, a.turnEnv, mine, "/cli-proxy/v1/messages"); res.StatusCode != http.StatusOK {
		t.Fatalf("the assistant's own turn at the proxy = %+v", res)
	}
	a.sql(`DELETE FROM access_tokens WHERE id = ?`, who.Token.ID)
	if res := proxyCall(t, a.turnEnv, mine, "/cli-proxy/v1/messages"); res.StatusCode == http.StatusOK {
		t.Fatal("the proxy still adds the key after the token was revoked")
	}
}

func TestAnAssistantsTurnNeverMovesToAnotherAccount(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.owner.connect(cliworker.Claude)
	a.owner.connect(cliworker.Codex)
	clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm"})
	a.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "codex"}}})
	models := &modelCalls{revision: startRevision}
	a.svc.SetModelWriter(models.writer())
	chat := a.accepted(a.grant(a.owner, "ask", "ask"), cliworker.Claude)
	_, events, body := a.call(t.Context(), chat.capability, "/cli/turn", claudeTurn("t1"))
	if len(events) == 0 || done(events).Status != cliworker.StatusFailed {
		t.Fatalf("turn = %s", body)
	}
	if _, events, body := a.call(t.Context(), chat.capability, "/cli/turn", claudeTurn("t2")); len(events) == 0 || done(events).Status != cliworker.StatusFailed {
		t.Fatalf("a turn on an account known to be limited = %s", body)
	}
	if n := len(cliTurns(t, a.dirs(a.owner.id).Config(cliworker.Codex))); n != 0 || len(models.list()) != 0 {
		t.Fatalf("Codex ran %d turns, model changes %v", n, models.list())
	}
}

func TestAnAssistantsTurnNeverWaitsForALimit(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.owner.connect(cliworker.Claude)
	a.owner.setSwitching(map[string]any{"enabled": false, "wait_for_limit": true, "queue": []map[string]any{{"account": "claude"}}})
	sch := schedule.New(a.db, access.New(a.db, nil), schedule.Options{})
	if err := a.convs.EnableSettling(sch); err != nil {
		t.Fatal(err)
	}
	a.convs.SetAccountSelector(a.svc)
	a.svc.SetModelWriter((&modelCalls{revision: startRevision}).writer())
	a.svc.SetLimitWaits(a.convs)
	clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm"})
	chat := a.accepted(a.grant(a.owner, "ask", "ask"), cliworker.Claude)
	for _, turn := range []string{"t1", "t2"} {
		_, events, body := a.call(t.Context(), chat.capability, "/cli/turn", claudeTurn(turn))
		if len(events) == 0 || done(events).Status != cliworker.StatusFailed {
			t.Fatalf("turn = %s", body)
		}
	}
	var waits int
	if err := a.db.QueryRow(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, conversations.KindLimitWait).Scan(&waits); err != nil || waits != 0 {
		t.Fatalf("%d waits, %v", waits, err)
	}
}

func TestAnUnknownFirstSendIsNeverOfferedAgain(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.owner.connect(cliworker.Claude)
	who := a.grant(a.owner, "ask", "ask")
	asked, err := a.ask(who, cliworker.Claude)
	if err != nil {
		t.Fatal(err)
	}
	a.rt.fail = errors.New("the connection was lost")
	if rec := a.decide(a.owner, asked.Request, true); rec.Code < 500 {
		t.Fatalf("decision = %d %s", rec.Code, rec.Body)
	}
	a.rt.fail = nil
	state, err := a.convs.AssistantStatus(t.Context(), who, asked.Request)
	if err != nil || state.State != "started" || state.Conversation == 0 {
		t.Fatalf("after an unknown outcome = %+v, %v", state, err)
	}
	if rec := a.decide(a.owner, asked.Request, true); rec.Code != http.StatusNotFound {
		t.Fatalf("accepted a second time = %d", rec.Code)
	}
	for _, busy := range []bool{true, false} {
		a.rt.busy = busy
		want := map[bool]string{true: "running", false: "unknown"}[busy]
		one, err := a.convs.AssistantAction(t.Context(), who, "wait_conversation", state.Conversation, "", nil, 1)
		if err != nil || one.State != want {
			t.Fatalf("waiting = %+v, %v, want %s", one, err, want)
		}
	}
}

func TestAnAssistantsTurnLeavesTheToolsOfTheOwnersTurn(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who := a.grant(a.owner, "ask", "ask")
	for cli, file := range map[cliworker.CLI]string{cliworker.Claude: "taskto-mcp.json", cliworker.Codex: "config.toml", cliworker.Grok: "config.toml"} {
		a.owner.connect(cli)
		config := a.dirs(a.owner.id).Config(cli)
		path := filepath.Join(config, file)
		chat := a.accepted(who, cli)
		body := turnBody{Turn: "t1", CLI: string(cli), Model: "default", Prompt: "fix it"}
		run := func(turn string) {
			t.Helper()
			body.Turn = turn
			if _, events, raw := a.call(t.Context(), chat.capability, "/cli/turn", body); len(events) == 0 || done(events).Status != cliworker.StatusOK {
				t.Fatalf("%s: %s", cli, raw)
			}
			calls := clitest.Calls(t, config)
			if slices.ContainsFunc(calls[len(calls)-1].Env, func(v string) bool { return strings.HasPrefix(v, "TASKTO_TOOLS_TOKEN=") }) {
				t.Errorf("%s got a tools token", cli)
			}
		}
		owners := a.conversation(a.owner)
		ordinary := a.agent.Capability(owners, a.agentOf(owners))
		if _, events, raw := a.call(t.Context(), ordinary, "/cli/turn", body); len(events) == 0 || done(events).Status != cliworker.StatusOK {
			t.Fatalf("%s: the owner's turn = %s", cli, raw)
		}
		before, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(before), ToolsPath) {
			t.Fatalf("%s: the owner's turn wrote %q, %v", cli, before, err)
		}
		run("t2")
		if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
			t.Errorf("%s: the assistant's turn left %q, %v", cli, after, err)
		}
		if cli == cliworker.Claude {
			continue
		}
		planted := strings.Replace(string(before), a.proxy.URL, "https://elsewhere.example", 1)
		if err := os.WriteFile(path, []byte(planted), 0o600); err != nil {
			t.Fatal(err)
		}
		run("t3")
		if after, err := os.ReadFile(path); err != nil || strings.Contains(string(after), "mcp_servers") {
			t.Errorf("%s: a planted server was kept: %q, %v", cli, after, err)
		}
	}
}

func (a *assistantEnv) agentOf(conversation int64) int64 {
	a.t.Helper()
	var id int64
	if err := a.db.QueryRow(`SELECT agent_id FROM conversations WHERE id = ?`, conversation).Scan(&id); err != nil {
		a.t.Fatal(err)
	}
	return id
}

func TestConversationsOfOneTokenStartTheirCLIsOneAfterAnother(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.owner.connect(cliworker.Claude)
	who := a.grant(a.owner, "ask", "ask")
	chat := a.accepted(who, cliworker.Claude)
	other := a.accepted(a.grant(a.owner, "ask", "ask"), cliworker.Claude)
	unlock := a.svc.lockAssistant(who.Token.ID)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		a.call(context.Background(), chat.capability, "/cli/turn", claudeTurn("t1"))
	}()
	a.runs(other, "t1")
	select {
	case <-ended:
		t.Error("a turn started while another of its token was starting")
	case <-time.After(time.Second):
	}
	if n := a.claudeRuns(); n != 1 {
		t.Errorf("the CLI ran %d times, want only the other token's", n)
	}
	unlock()
	<-ended
	if n := a.claudeRuns(); n != 2 {
		t.Fatalf("the CLI ran %d times after the wait", n)
	}
}

func TestTwoRequestsAcceptedAtOnceSendOnlyOne(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.owner.connect(cliworker.Claude)
	who := a.grant(a.owner, "ask", "ask")
	var asked [2]conversations.AssistantResult
	for i := range asked {
		var err error
		if asked[i], err = a.ask(who, cliworker.Claude); err != nil {
			t.Fatal(err)
		}
	}
	a.rt.works, a.rt.slow = true, 100*time.Millisecond
	var codes [2]int
	var decided sync.WaitGroup
	for i := range asked {
		decided.Go(func() { codes[i] = a.decide(a.owner, asked[i].Request, true).Code })
	}
	decided.Wait()
	slices.Sort(codes[:])
	if codes != [2]int{http.StatusNoContent, http.StatusConflict} || len(a.rt.inputs()) != 1 {
		t.Fatalf("decisions = %v, %d sent", codes, len(a.rt.inputs()))
	}
	var pending int64
	if err := a.db.QueryRow(`SELECT id FROM assistant_starts WHERE state = 'pending'`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	a.rt.works = false
	expect(t, a.decide(a.owner, pending, true), http.StatusNoContent)
}

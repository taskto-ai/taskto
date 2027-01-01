//go:build unix

package cliaccounts

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/unattended"
)

type codingChild struct {
	assistantChat
	job     int64
	parent  int64
	account string
	cli     cliworker.CLI
}

func (c codingChild) turn(turn string) turnBody {
	return turnBody{Turn: turn, CLI: string(c.cli), Model: "default", Account: c.account, Prompt: "fix it", Unattended: true}
}

func (a *assistantEnv) withChildren() *schedule.Service {
	a.t.Helper()
	spaces := access.New(a.db, nil)
	sch := schedule.New(a.db, spaces, schedule.Options{})
	if err := a.convs.EnableChildren(a.t.Context(), sch, spaces); err != nil {
		a.t.Fatal(err)
	}
	a.convs.SetChildLogins(a.svc)
	a.convs.SetChildCLICapability(a.agent.ChildCLICapability)
	a.svc.SetUnattended(a.convs.ChildTurns())
	a.svc.holdEvery = 20 * time.Millisecond
	return sch
}

func (a *assistantEnv) number(query string, args ...any) int64 {
	a.t.Helper()
	var n int64
	if err := a.db.QueryRow(query, args...).Scan(&n); err != nil {
		a.t.Fatal(err)
	}
	return n
}

func (a *assistantEnv) chosenAccount(cli cliworker.CLI) conversations.ChildAccount {
	a.t.Helper()
	tx, err := a.db.BeginTx(a.t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		a.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	accounts, err := a.svc.ChildAccounts(a.t.Context(), tx, a.ws, a.owner.id)
	i := slices.IndexFunc(accounts, func(c conversations.ChildAccount) bool { return c.CLI == string(cli) })
	if err != nil || i < 0 {
		a.t.Fatalf("no %s account for a child in %+v, %v", cli, accounts, err)
	}
	return accounts[i]
}

func (a *assistantEnv) sharedSpace() int64 {
	a.t.Helper()
	id := a.number(`INSERT INTO spaces(workspace_id,kind,name) VALUES (?,'shared','Projects '||(SELECT count(*) FROM spaces)) RETURNING id`, a.ws)
	a.sql(`INSERT INTO space_members(space_id,user_id,role) VALUES (?,?,'editor')`, id, a.owner.id)
	return id
}

func (a *assistantEnv) child(cli cliworker.CLI) codingChild {
	a.t.Helper()
	acct := a.chosenAccount(cli)
	parent := a.conversation(a.owner)
	delegation := a.number(`INSERT INTO conversation_delegations (parent_id,submission,recorded,account,account_login) VALUES (?,77,1,?,?) RETURNING id`, parent, acct.Account, acct.Login)
	job := a.number(`INSERT INTO conversation_children(parent_id,owner_id,workspace_id,parent_agent,request_key,fingerprint,space_id,generation,folder,title,prompt,provider,model,effort,state,delegation)
 SELECT c.id,c.owner_id,c.workspace_id,c.agent_id,'one',x'00',s.id,s.generation,'','Fix','fix it','cli-'||?,'default','','running',?
 FROM conversations c JOIN spaces s ON s.id=? WHERE c.id=? RETURNING id`, string(cli), delegation, a.sharedSpace(), parent)
	agent := 70000 + job
	chat := a.number(`INSERT INTO conversations(workspace_id,owner_id,agent_id,origin_kind,origin,origin_space_id)
 SELECT workspace_id,owner_id,?,'child','child:'||id,space_id FROM conversation_children WHERE id=? RETURNING id`, agent, job)
	capability := a.agent.ChildCLICapability(chat, agent, 1)
	return codingChild{assistantChat: assistantChat{id: chat, capability: capability}, job: job, parent: parent, account: acct.Account, cli: cli}
}

func cliTurns(t *testing.T, config string) []clitest.Call {
	t.Helper()
	return slices.DeleteFunc(clitest.Calls(t, config), func(c clitest.Call) bool { return c.Prompt == "" })
}

func newChildTurnEnv(t *testing.T) (*assistantEnv, codingChild) {
	t.Helper()
	a := newAssistantEnv(t, Container)
	a.relay = &relayWorker{Worker: LocalWorker(a.worker)}
	a.swappable().use(a.relay)
	a.withChildren()
	a.owner.connect(cliworker.Claude)
	return a, a.child(cliworker.Claude)
}

func (a *assistantEnv) childRuns(c codingChild, turn string) cliworker.Event {
	a.t.Helper()
	code, events, body := a.call(a.t.Context(), c.capability, "/cli/turn", c.turn(turn))
	if code != http.StatusOK || len(events) == 0 || done(events).Status != cliworker.StatusOK {
		a.t.Fatalf("turn %s = %d %s", turn, code, body)
	}
	return done(events)
}

func (a *assistantEnv) childRefused(c codingChild, body turnBody) (int, cliworker.Event) {
	a.t.Helper()
	config := a.dirs(a.owner.id).Config(c.cli)
	before := len(cliTurns(a.t, config))
	code, events, raw := a.call(a.t.Context(), c.capability, "/cli/turn", body)
	var last cliworker.Event
	if len(events) > 0 {
		last = done(events)
	}
	if last.Status == cliworker.StatusOK || len(cliTurns(a.t, config)) != before {
		a.t.Fatalf("the turn ran: %s", raw)
	}
	return code, last
}

func (a *assistantEnv) inBackground(c codingChild, turn string) chan []cliworker.Event {
	ended := make(chan []cliworker.Event, 1)
	go func() {
		_, events, _ := a.call(context.Background(), c.capability, "/cli/turn", c.turn(turn))
		ended <- events
	}()
	return ended
}

func TestAChildsTurnGetsNoFilesNoToolsAndNoSkills(t *testing.T) {
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex} {
		t.Run(string(cli), func(t *testing.T) {
			a := newAssistantEnv(t, Container)
			a.withChildren()
			a.withSkills(map[int64]string{a.owner.id: indexOne})
			a.owner.connect(cli)
			config := a.dirs(a.owner.id).Config(cli)
			clitest.WriteScenario(t, config, clitest.Scenario{MCP: []clitest.MCPCall{{Tool: "list_spaces"}}})
			c := a.child(cli)
			a.childRuns(c, "t1")
			if n := len(a.files.turns()); n != 0 {
				t.Errorf("files prepared %d times", n)
			}
			select {
			case <-a.files.finished:
				t.Error("files collected after the turn")
			default:
			}
			calls := cliTurns(t, config)
			call := calls[len(calls)-1]
			if slices.Contains(call.Args, "--mcp-config") || slices.ContainsFunc(call.Args, func(v string) bool { return strings.Contains(v, "mcp_servers") }) {
				t.Errorf("args = %v", call.Args)
			}
			if off := map[cliworker.CLI]string{cliworker.Claude: "WebFetch,WebSearch", cliworker.Codex: `web_search="disabled"`}[cli]; !slices.Contains(call.Args, off) {
				t.Errorf("the child keeps its web tools: %v", call.Args)
			}
			for _, v := range call.Env {
				if strings.HasPrefix(v, "TASKTO_TOOLS_TOKEN=") || strings.Contains(v, c.capability) {
					t.Errorf("the CLI got a token: %s", strings.SplitN(v, "=", 2)[0])
				}
			}
			if strings.Contains(call.Prompt, indexOne) {
				t.Errorf("the prompt carries skills: %q", call.Prompt)
			}
		})
	}
}

func TestAChildsCapabilityOpensNoTool(t *testing.T) {
	a, c := newChildTurnEnv(t)
	for _, path := range []string{"/tools/list_spaces", "/tools/read_doc", "/tools/open_conversation", "/tools/answer_question"} {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		r.Header.Set("Authorization", "Bearer "+c.capability)
		rec := httptest.NewRecorder()
		a.agent.ServeHTTP(rec, r)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d %s", path, rec.Code, rec.Body)
		}
	}
	parts := strings.Split(c.capability, ".")
	for i := 1; i < len(parts); i++ {
		forged := slices.Clone(parts)
		forged[i] = "1" + forged[i]
		other := c
		other.capability = strings.Join(forged, ".")
		if code, _ := a.childRefused(other, c.turn("f1")); code != http.StatusUnauthorized {
			t.Errorf("part %d changed = %d", i, code)
		}
	}
	document := c
	document.capability = a.agent.ChildCapability(c.id, 70000+c.job, 1)
	if code, _ := a.childRefused(document, c.turn("f2")); code == http.StatusOK {
		t.Error("a document child's capability opened a coding turn")
	}
	a.sql(`DROP TRIGGER conversations_fixed_identity`)
	a.sql(`UPDATE conversations SET agent_id = agent_id + 1 WHERE id = ?`, c.id)
	if code, _ := a.childRefused(c, c.turn("f3")); code != http.StatusForbidden {
		t.Errorf("the capability of an earlier agent conversation = %d", code)
	}
}

func TestAChildsTurnAlwaysAsksTheOwner(t *testing.T) {
	a, c := newChildTurnEnv(t)
	a.sql(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, c.id)
	clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}})
	ended := a.inBackground(c, "t1")
	q := a.question(c.assistantChat)
	answer := fmt.Sprintf("/api/workspaces/%d/conversations/%d/cli-permissions/%s", a.ws, c.id, q.ID)
	if rec := a.other.do(http.MethodPost, answer, map[string]any{"allow": true}); rec.Code != http.StatusNotFound {
		t.Fatalf("another person's answer = %d", rec.Code)
	}
	expect(t, a.owner.do(http.MethodPost, answer, map[string]any{"allow": true}), http.StatusNoContent)
	if events := <-ended; len(events) == 0 || !strings.Contains(done(events).Text, "tool Bash: ran") {
		t.Fatalf("turn = %+v", events)
	}
}

func TestAChildRunsOnlyInTheContainerOnWhatTheOwnerChose(t *testing.T) {
	a, _ := newChildTurnEnv(t)
	a.owner.connect(cliworker.Codex)
	for name, change := range map[string]func(*turnBody){
		"another CLI":     func(b *turnBody) { b.CLI = "codex" },
		"another model":   func(b *turnBody) { b.Model = "opus" },
		"no account":      func(b *turnBody) { b.Account = "" },
		"another account": func(b *turnBody) { b.Account = "claude-2.9" },
		"pinned":          func(b *turnBody) { b.Pinned = true },
		"a resumed limit": func(b *turnBody) { b.ResumeAttempt = "again" },
	} {
		c := a.child(cliworker.Claude)
		body := c.turn("t1")
		change(&body)
		if _, last := a.childRefused(c, body); last.Status != cliworker.StatusFailed || a.resultOf(c) != unattended.ReasonNotAllowed {
			t.Errorf("%s = %+v, %s", name, last, a.resultOf(c))
		}
	}
	c := a.child(cliworker.Claude)
	for _, mode := range []Mode{Local, Off} {
		a.svc.mode = mode
		if _, last := a.childRefused(c, c.turn("t1")); last.Status != cliworker.StatusFailed {
			t.Errorf("mode %s = %+v", mode, last)
		}
	}
	a.svc.mode = Container
	a.childRuns(c, "t1")
}

func (a *assistantEnv) resultOf(c codingChild) string {
	a.t.Helper()
	var result string
	if err := a.db.QueryRow(`SELECT result FROM conversation_children WHERE id=?`, c.job).Scan(&result); err != nil {
		a.t.Fatal(err)
	}
	return result
}

func TestAChildsRoundRunsOneTurnOnly(t *testing.T) {
	a, c := newChildTurnEnv(t)
	a.childRuns(c, "t1")
	if _, last := a.childRefused(c, c.turn("t2")); last.Status != cliworker.StatusFailed || !last.EffectsUnknown {
		t.Fatalf("a second turn = %+v", last)
	}
	a.relay.forget(c.name("t1"))
	replay := c.turn("t1")
	replay.Replay = true
	if _, last := a.childRefused(c, replay); last.Status != cliworker.StatusFailed || !last.EffectsUnknown {
		t.Fatalf("a turn lost in a restart = %+v", last)
	}
}

func TestAChildsTurnNeverMovesToAnotherAccountOrWaits(t *testing.T) {
	a := newAssistantEnv(t, Container)
	sch := a.withChildren()
	a.owner.connect(cliworker.Claude)
	a.owner.connect(cliworker.Codex)
	if err := a.convs.EnableSettling(sch); err != nil {
		t.Fatal(err)
	}
	a.convs.SetAccountSelector(a.svc)
	a.svc.SetLimitWaits(a.convs)
	models := &modelCalls{revision: startRevision}
	a.svc.SetModelWriter(models.writer())
	clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm"})
	for run, switching := range []bool{true, false} {
		a.owner.setSwitching(map[string]any{"enabled": switching, "wait_for_limit": true, "queue": []map[string]any{{"account": "claude"}, {"account": "codex"}}})
		c := a.child(cliworker.Claude)
		_, events, body := a.call(t.Context(), c.capability, "/cli/turn", c.turn("t1"))
		if len(events) == 0 || done(events).Status != cliworker.StatusFailed {
			t.Fatalf("turn = %s", body)
		}
		if n := a.claudeRuns(); n != 1 {
			t.Fatalf("Claude Code ran %d turns, want 1: the account's limit is known", n)
		}
		if run == 1 && a.resultOf(c) != unattended.ReasonLimited {
			t.Fatalf("result = %q", a.resultOf(c))
		}
	}
	if n := len(cliTurns(t, a.dirs(a.owner.id).Config(cliworker.Codex))); n != 0 || len(models.list()) != 0 {
		t.Fatalf("Codex ran %d turns, model changes %v", n, models.list())
	}
	if n := a.number(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, conversations.KindLimitWait); n != 0 {
		t.Fatalf("%d waits", n)
	}
}

func (a *assistantEnv) withdraw(c codingChild) *httptest.ResponseRecorder {
	path := fmt.Sprintf("/api/workspaces/%d/conversations/%d/children/withdraw-account", a.ws, c.parent)
	return a.owner.do(http.MethodPost, path, map[string]any{"delegation": a.number(`SELECT delegation FROM conversation_children WHERE id=?`, c.job)})
}

var childRightEnds = map[string]struct {
	end    func(a *assistantEnv, c codingChild)
	result string
}{
	"taken back":      {func(a *assistantEnv, c codingChild) { expect(a.t, a.withdraw(c), http.StatusNoContent) }, ""},
	"signed in again": {func(a *assistantEnv, _ codingChild) { a.sql(`UPDATE cli_accounts SET wait_login=wait_login+1`) }, "login_required"},
	"login expired":   {func(a *assistantEnv, _ codingChild) { a.sql(`UPDATE cli_accounts SET state='reconnect'`) }, "login_required"},
	"policy": {func(a *assistantEnv, _ codingChild) {
		policytest.PutApprovals(a.t, agentpolicy.New(a.db), a.ws, a.owner.id, []string{"external"}, nil, "owner_may")
	}, "not_allowed"},
	"parent shared": {func(a *assistantEnv, c codingChild) {
		a.sql(`INSERT INTO conversation_members (conversation_id,user_id,role) VALUES (?,?,'viewer')`, c.parent, a.other.id)
	}, "not_allowed"},
	"space archived": {func(a *assistantEnv, c codingChild) {
		a.sql(`UPDATE spaces SET archived_at='2026-01-01T00:00:00.000Z' WHERE id=(SELECT space_id FROM conversation_children WHERE id=?)`, c.job)
	}, "space_lost"},
	"stopped":    {func(a *assistantEnv, c codingChild) { a.sql(`UPDATE conversation_children SET state='stopping'`) }, ""},
	"next round": {func(a *assistantEnv, c codingChild) { a.sql(`UPDATE conversation_children SET round=2`) }, ""},
}

func (a *assistantEnv) over(turn string) bool {
	if err := a.svc.FollowUnattended(context.Background()); err != nil {
		return false
	}
	r, found, err := unattended.ByTurn(context.Background(), a.db, turn)
	return err == nil && found && r.State == unattended.Ended
}

func TestAChildsTurnNeverRunsAfterItsRightEnded(t *testing.T) {
	for name, c := range childRightEnds {
		for at, hook := range map[string]func(r *relayWorker) *func(){
			"before it is sent":    func(r *relayWorker) *func() { return &r.onStart },
			"before it may launch": func(r *relayWorker) *func() { return &r.onBegin },
		} {
			t.Run(name+" "+at, func(t *testing.T) {
				a, child := newChildTurnEnv(t)
				put(a.relay, hook(a.relay), func() { c.end(a, child) })
				ended := a.inBackground(child, "t1")
				eventually(t, "the end wasn't confirmed", func() bool { return a.over(child.name("t1")) })
				<-ended
				if at == "before it is sent" && a.claudeRuns() != 0 {
					t.Fatal("the CLI ran after the right to it ended")
				}
				if got := a.resultOf(child); got != c.result {
					t.Errorf("result = %q, want %q", got, c.result)
				}
				runs := a.claudeRuns()
				last := <-a.inBackground(child, "t1")
				if at == "before it is sent" && len(last) > 0 && done(last).Status == cliworker.StatusOK {
					t.Errorf("sent again = %+v", last)
				}
				if n := a.claudeRuns(); n != runs || n > 1 {
					t.Errorf("the CLI ran %d times, and %d before the turn was sent again", n, runs)
				}
			})
		}
	}
}

func TestAChildsTurnThatFinishedBeforeItsStopArrivedIsShownAgainAndNotRun(t *testing.T) {
	a, child := newChildTurnEnv(t)
	put(a.relay, &a.relay.onBegin, func() { childRightEnds["stopped"].end(a, child) })
	first := done(<-a.inBackground(child, "t1"))
	eventually(t, "the end wasn't confirmed", func() bool { return a.over(child.name("t1")) })
	again := done(<-a.inBackground(child, "t1"))
	if first.Status != cliworker.StatusOK || again.Status != first.Status || again.Text != first.Text {
		t.Errorf("first = %+v, again = %+v", first, again)
	}
	if n := a.claudeRuns(); n != 1 {
		t.Errorf("the CLI ran %d times", n)
	}
}

func (c codingChild) name(turn string) string { return fmt.Sprintf("c%d-%s", c.id, turn) }

func TestAnApprovalAfterTheRightEndedRunsNothing(t *testing.T) {
	for name, c := range childRightEnds {
		t.Run(name, func(t *testing.T) {
			a, child := newChildTurnEnv(t)
			clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}})
			ended := a.inBackground(child, "t1")
			q := a.question(child.assistantChat)
			c.end(a, child)
			answer := fmt.Sprintf("/api/workspaces/%d/conversations/%d/cli-permissions/%s", a.ws, child.id, q.ID)
			expect(t, a.owner.do(http.MethodPost, answer, map[string]any{"allow": true}), http.StatusNotFound)
			eventually(t, "the turn's end wasn't confirmed", func() bool { return a.over(q.Turn) })
			if events := <-ended; len(events) == 0 || strings.Contains(done(events).Text, "tool Bash: ran") {
				t.Fatalf("turn = %+v", events)
			}
		})
	}
}

func TestOfTwoAnswersToAChildsQuestionOnlyTheFirstCounts(t *testing.T) {
	a, c := newChildTurnEnv(t)
	clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}})
	ended := a.inBackground(c, "t1")
	q := a.question(c.assistantChat)
	answer := fmt.Sprintf("/api/workspaces/%d/conversations/%d/cli-permissions/%s", a.ws, c.id, q.ID)
	codes := make(chan [2]any, 2)
	for _, allow := range []bool{true, false} {
		go func() {
			codes <- [2]any{allow, a.owner.do(http.MethodPost, answer, map[string]any{"allow": allow}).Code}
		}()
	}
	var accepted []bool
	for range 2 {
		if got := <-codes; got[1] == http.StatusNoContent {
			accepted = append(accepted, got[0].(bool))
		}
	}
	events := <-ended
	if len(accepted) != 1 || len(events) == 0 || strings.Contains(done(events).Text, "tool Bash: ran") != accepted[0] {
		t.Fatalf("accepted %v, turn = %+v", accepted, events)
	}
}

func TestAChildsStopCountsOnlyWhenTheWorkerSaysTheTurnEnded(t *testing.T) {
	a, c := newChildTurnEnv(t)
	clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{SleepMS: 20000})
	ended := a.inBackground(c, "t1")
	eventually(t, "the turn didn't start", func() bool { return a.claudeRuns() == 1 })
	a.relay.unreachable(true)
	expect(t, a.withdraw(c), http.StatusNoContent)
	if a.over(c.name("t1")) {
		t.Fatal("a stop nobody confirmed counts")
	}
	a.relay.unreachable(false)
	eventually(t, "the end wasn't confirmed", func() bool { return a.over(c.name("t1")) })
	<-ended
}

func TestAManagedChildCannotAllowEverything(t *testing.T) {
	a, c := newChildTurnEnv(t)
	rec := a.owner.do(http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/conversations/%d", a.ws, c.id), map[string]any{"cli_permissions": "allow_all"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code"`) {
		t.Fatalf("allow everything = %d %s", rec.Code, rec.Body)
	}
}

func TestAChildsTurnLeavesTheToolsOfTheOwnersTurn(t *testing.T) {
	for cli, file := range map[cliworker.CLI]string{cliworker.Claude: "taskto-mcp.json", cliworker.Codex: "config.toml"} {
		t.Run(string(cli), func(t *testing.T) {
			a := newAssistantEnv(t, Container)
			a.withChildren()
			a.owner.connect(cli)
			path := filepath.Join(a.dirs(a.owner.id).Config(cli), file)
			owners := a.conversation(a.owner)
			body := turnBody{Turn: "t1", CLI: string(cli), Model: "default", Prompt: "fix it"}
			if _, events, raw := a.call(t.Context(), a.agent.Capability(owners, a.agentOf(owners)), "/cli/turn", body); len(events) == 0 || done(events).Status != cliworker.StatusOK {
				t.Fatalf("the owner's turn = %s", raw)
			}
			before, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(before), ToolsPath) {
				t.Fatalf("the owner's turn wrote %q, %v", before, err)
			}
			a.childRuns(a.child(cli), "t1")
			if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
				t.Errorf("the child's turn left %q, %v", after, err)
			}
		})
	}
}

func TestAnUnattendedTurnEndsAtALimitOnlyWhenTheLimitEndedIt(t *testing.T) {
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex} {
		for text, limited := range map[string]bool{"unrelated disk failure": false, "MCP tool search failed: status 429": false, "Your workspace is out of credits. Add credits to continue.": false, "You've hit your usage limit": true} {
			t.Run(string(cli)+" "+text, func(t *testing.T) {
				a := newAssistantEnv(t, Container)
				a.withChildren()
				a.owner.connect(cli)
				clitest.WriteScenario(t, a.dirs(a.owner.id).Config(cli), clitest.Scenario{RejectedWindow: "five_hour", SaidBeforeFail: "went on", Fail: text, FailWithUsage: true})
				c := a.child(cli)
				_, events, body := a.call(t.Context(), c.capability, "/cli/turn", c.turn("t1"))
				if len(events) == 0 {
					t.Fatalf("turn = %s", body)
				}
				rejected := false
				for _, e := range events {
					for _, l := range e.Limits {
						rejected = rejected || l.ReachedFor(cli, "default")
					}
				}
				if d := done(events); !rejected || d.Status != cliworker.StatusFailed || d.Limited != limited {
					t.Fatalf("rejected %v, done = %+v", rejected, d)
				}
			})
		}
	}
}

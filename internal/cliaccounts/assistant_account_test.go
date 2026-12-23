//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
)

func (a *assistantEnv) twoAccounts() (who auth.AssistantClient, second string) {
	a.t.Helper()
	a.owner.connect(cliworker.Claude)
	a.owner.connectAccount("claude-2")
	expect(a.t, a.owner.patch("claude-2", map[string]any{"label": "secret-label"}), http.StatusOK)
	a.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "claude-2"}}})
	return a.grantWith(a.owner, "ask", "ask", true), a.owner.accountByID("claude-2").Selection
}

func (a *assistantEnv) askOn(who auth.AssistantClient, cli cliworker.CLI, account string) (conversations.AssistantResult, error) {
	return a.convs.AssistantOpen(a.t.Context(), who, conversations.AssistantPrompt{Prompt: "fix it", Provider: "cli-" + string(cli), Model: "default", Account: account})
}

func (a *assistantEnv) switchTo(who auth.AssistantClient, conversation int64, cli cliworker.CLI, account string) (conversations.AssistantResult, error) {
	return a.convs.AssistantSwitch(a.t.Context(), who, conversations.AssistantSwitch{Conversation: conversation, Provider: "cli-" + string(cli), Model: "default", Account: account})
}

func (a *assistantEnv) modelOf(conversation int64) agentrt.ModelRef {
	a.t.Helper()
	m, err := a.rt.Model(a.t.Context(), a.agentOf(conversation))
	if err != nil {
		a.t.Fatal(err)
	}
	return m.ModelRef
}

func (a *assistantEnv) settings() string {
	a.t.Helper()
	var all string
	if err := a.db.QueryRow(`SELECT
 (SELECT group_concat(user_id||'/'||position||'/'||coalesce(account_id,'')||'/'||coalesce(shared_account_id,'')||'/'||coalesce(provider,'')||'/'||coalesce(model_id,''),';') FROM (SELECT * FROM cli_switch_queue ORDER BY user_id,position))
 ||'|'||(SELECT group_concat(user_id||'/'||enabled||'/'||wait_for_limit,';') FROM cli_switching)
 ||'|'||(SELECT group_concat(id||'/'||label||'/'||state||'/'||generation||'/'||coalesce(node_id,''),';') FROM (SELECT * FROM cli_accounts ORDER BY id))`).Scan(&all); err != nil {
		a.t.Fatal(err)
	}
	return all
}

func (a *assistantEnv) runsOf(slot cliworker.Slot) int {
	return len(turnCalls(a.t, a.dirsSlot(a.owner.id, cliworker.Claude, slot).ConfigOf(cliworker.Claude, slot)))
}

func TestAnAssistantListsOnlyItsOwnersAccountsAndNothingAboutThem(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who, second := a.twoAccounts()
	a.other.connect(cliworker.Codex)
	n := a.realNode(a.owner.id, clitest.Scenario{})
	a.accountOnNode(n, "grok", cliworker.Grok, 1)
	a.sql(`UPDATE cli_accounts SET limits = '[{"name":"secret-limit","used_percent":100}]', limits_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE user_id = ?`, a.owner.id)
	list := func() string {
		t.Helper()
		got, err := a.convs.AssistantAccounts(t.Context(), who)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(got)
		return string(raw)
	}
	first := a.owner.accountByID("claude").Selection
	entry := `{"account":%q,"cli":"claude","available":%t}`
	if got, want := list(), fmt.Sprintf(`{"accounts":[`+entry+`,`+entry+`]}`, first, true, second, true); got != want {
		t.Fatalf("accounts = %s, want %s", got, want)
	}
	a.policy(a.ws, allowModels("cli-claude/opus"))
	if got, want := list(), fmt.Sprintf(`{"accounts":[`+entry+`,`+entry+`]}`, first, true, second, true); got != want {
		t.Fatalf("with one model allowed = %s, want %s", got, want)
	}
	a.policy(a.ws, denyPersonalLogins)
	if got, want := list(), fmt.Sprintf(`{"accounts":[`+entry+`,`+entry+`]}`, first, false, second, false); got != want {
		t.Fatalf("with personal logins denied = %s, want %s", got, want)
	}
	a.sql(`UPDATE cli_accounts SET state = 'reconnect' WHERE user_id = ?`, a.owner.id)
	if got := list(); got != `{"accounts":[]}` {
		t.Fatalf("signed out = %s", got)
	}
	if _, err := a.convs.AssistantAccounts(t.Context(), a.grant(a.owner, "ask", "ask")); !errors.Is(err, auth.ErrTokenInvalid) {
		t.Fatalf("without the switch: %v", err)
	}
}

func TestAProposedAccountRunsTheTurnAfterAcceptance(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who, second := a.twoAccounts()
	before := a.settings()
	asked, err := a.askOn(who, cliworker.Claude, second)
	if err != nil || asked.State != "pending" || a.rt.made() != 0 {
		t.Fatalf("asked = %+v, %v", asked, err)
	}
	expect(t, a.decide(a.owner, asked.Request, true), http.StatusNoContent)
	state, err := a.convs.AssistantStatus(t.Context(), who, asked.Request)
	if err != nil || state.State != "started" {
		t.Fatalf("status = %+v, %v", state, err)
	}
	if m := a.modelOf(state.Conversation); m.Account != second {
		t.Fatalf("the conversation is on %+v", m)
	}
	body := claudeTurn("t1")
	body.Account = second
	if _, events, raw := a.call(t.Context(), a.rt.inputs()[0].in.Capability, "/cli/turn", body); len(events) == 0 || done(events).Status != cliworker.StatusOK {
		t.Fatalf("turn = %s", raw)
	}
	if a.runsOf("") != 0 || a.runsOf("2") != 1 {
		t.Fatalf("the first account ran %d turns, the proposed one %d", a.runsOf(""), a.runsOf("2"))
	}
	if after := a.settings(); after != before {
		t.Fatalf("the owner's settings changed:\n%s\n%s", before, after)
	}
	var chosen, details string
	if err := a.db.QueryRow(`SELECT json_extract(details,'$.account_chosen'), details FROM audit_events WHERE action = 'assistant_request_decided'`).Scan(&chosen, &details); err != nil || chosen != "1" || strings.Contains(details, second) || strings.Contains(details, "secret-label") {
		t.Fatalf("audited %s, %v", details, err)
	}
}

func TestAnAccountThatIsNotTheOwnersIsRefusedLikeAnUnknownOne(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who, second := a.twoAccounts()
	a.other.connect(cliworker.Codex)
	n := a.realNode(a.owner.id, clitest.Scenario{})
	a.accountOnNode(n, "grok", cliworker.Grok, 1)
	chat := a.accepted(who, cliworker.Claude)
	_, unknown := a.askOn(who, cliworker.Claude, "claude-9.1")
	if codeOf(unknown) != apierr.CodeAssistantCLIUnavailable {
		t.Fatalf("an unknown account = %v", unknown)
	}
	pending := func() (n int) {
		if err := a.db.QueryRow(`SELECT count(*) FROM assistant_starts WHERE state = 'pending'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for name, tc := range map[string]struct {
		cli     cliworker.CLI
		account string
	}{
		"another member's":    {cliworker.Codex, a.other.accountByID("codex").Selection},
		"an older login":      {cliworker.Claude, "claude-2.999"},
		"another CLI's":       {cliworker.Codex, second},
		"not a selection":     {cliworker.Claude, "claude-2"},
		"a computer's":        {cliworker.Grok, a.rowOf(a.owner.id, cliworker.Grok, 1).selection()},
		"never seen anywhere": {cliworker.Claude, "nonsense"},
	} {
		if tc.account == "" {
			t.Fatalf("%s: no selection to try", name)
		}
		_, err := a.askOn(who, tc.cli, tc.account)
		if codeOf(err) != apierr.CodeAssistantCLIUnavailable || name != "a computer's" && err.Error() != unknown.Error() {
			t.Errorf("%s: %v, want %v", name, err, unknown)
		}
		if _, err := a.switchTo(who, chat.id, tc.cli, tc.account); codeOf(err) != apierr.CodeAssistantCLIUnavailable {
			t.Errorf("a switch to %s: %v", name, err)
		}
	}
	if pending() != 0 {
		t.Fatalf("%d requests were queued", pending())
	}
	if _, err := a.askOn(a.grant(a.owner, "ask", "ask"), cliworker.Claude, second); !errors.Is(err, conversations.ErrAssistantRequest) {
		t.Errorf("without the switch: %v", err)
	}
	if _, err := a.convs.AssistantOpen(t.Context(), who, conversations.AssistantPrompt{Prompt: "text", Account: second}); !errors.Is(err, conversations.ErrAssistantRequest) {
		t.Errorf("an account for a text conversation: %v", err)
	}
}

func TestAReplacedLoginRefusesTheAcceptedSelection(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who, second := a.twoAccounts()
	asked, err := a.askOn(who, cliworker.Claude, second)
	if err != nil {
		t.Fatal(err)
	}
	later, err := a.askOn(who, cliworker.Claude, second)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, a.decide(a.owner, asked.Request, true), http.StatusNoContent)
	expect(t, a.owner.do(http.MethodDelete, base+"/claude-2", nil), http.StatusNoContent)
	a.owner.connectAccount("claude-2")
	if now := a.owner.accountByID("claude-2").Selection; now == second {
		t.Fatalf("the new login has the old selection %s", now)
	}
	body := claudeTurn("t1")
	body.Account = second
	if _, events, raw := a.call(t.Context(), a.rt.inputs()[0].in.Capability, "/cli/turn", body); len(events) == 0 || done(events).Status != cliworker.StatusFailed {
		t.Fatalf("a turn on a replaced login = %s", raw)
	}
	if rec := a.decide(a.owner, later.Request, true); rec.Code != http.StatusConflict {
		t.Fatalf("accepting it = %d %s", rec.Code, rec.Body)
	}
	if a.runsOf("") != 0 || a.runsOf("2") != 0 || len(a.rt.inputs()) != 1 {
		t.Fatalf("something ran on another login: %d, %d, %d sent", a.runsOf(""), a.runsOf("2"), len(a.rt.inputs()))
	}
}

func TestASwitchIsAppliedOnceAndOnlyAfterAcceptance(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who, second := a.twoAccounts()
	before := a.settings()
	chat := a.accepted(who, cliworker.Claude)
	a.runs(chat, "t1")
	started := a.modelOf(chat.id)
	declined, err := a.switchTo(who, chat.id, cliworker.Claude, second)
	if err != nil || declined.State != "pending" || a.modelOf(chat.id) != started {
		t.Fatalf("asked = %+v, %v", declined, err)
	}
	if _, err := a.switchTo(who, chat.id, cliworker.Claude, second); err == nil {
		t.Fatal("two switches of one conversation wait at once")
	}
	if rec := a.decide(a.other, declined.Request, true); rec.Code != http.StatusNotFound {
		t.Fatalf("another person's decision = %d", rec.Code)
	}
	expect(t, a.decide(a.owner, declined.Request, false), http.StatusNoContent)
	if a.modelOf(chat.id) != started {
		t.Fatal("a declined switch was applied")
	}
	asked, err := a.switchTo(who, chat.id, cliworker.Claude, second)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, a.decide(a.owner, asked.Request, true), http.StatusNoContent)
	want := agentrt.ModelRef{Provider: "cli-claude", ModelID: "default", Account: second}
	if a.modelOf(chat.id) != want {
		t.Fatalf("after acceptance = %+v", a.modelOf(chat.id))
	}
	if rec := a.decide(a.owner, asked.Request, true); rec.Code != http.StatusNotFound || a.rt.revs[a.agentOf(chat.id)] != 1 {
		t.Fatalf("accepted again = %d, %d changes", rec.Code, a.rt.revs[a.agentOf(chat.id)])
	}
	if _, err := a.switchTo(who, chat.id, cliworker.Claude, second); !errors.Is(err, conversations.ErrAssistantRequest) {
		t.Fatalf("a switch to where it is: %v", err)
	}
	if state, err := a.convs.AssistantStatus(t.Context(), who, asked.Request); err != nil || state.State != "started" {
		t.Fatalf("status = %+v, %v", state, err)
	}
	if after := a.settings(); after != before {
		t.Fatalf("the owner's settings changed:\n%s\n%s", before, after)
	}
	var decided string
	if err := a.db.QueryRow(`SELECT group_concat(json_extract(details,'$.accepted')||json_extract(details,'$.cli')||json_extract(details,'$.account_chosen'),',') FROM audit_events
 WHERE action = 'assistant_request_decided' AND json_extract(details,'$.action') = 'switch_cli_account'`).Scan(&decided); err != nil || decided != "0claude1,1claude1" {
		t.Fatalf("audited %q, %v", decided, err)
	}
}

func TestAChangedModelEndsAWaitingSwitch(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who, second := a.twoAccounts()
	chat := a.accepted(who, cliworker.Claude)
	stale, err := a.switchTo(who, chat.id, cliworker.Claude, second)
	if err != nil {
		t.Fatal(err)
	}
	change := func(model string) agentrt.ModelRef {
		t.Helper()
		m := agentrt.ModelRef{Provider: "cli-claude", ModelID: model}
		agent := a.agentOf(chat.id)
		if _, err := a.rt.SetModel(t.Context(), agent, startRevision+a.rt.revs[agent], m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	now := change("opus")
	if rec := a.decide(a.owner, stale.Request, true); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), string(apierr.CodeAssistantSwitchEnded)) || a.modelOf(chat.id) != now {
		t.Fatalf("a stale switch = %d, now on %+v", rec.Code, a.modelOf(chat.id))
	}
	if state, err := a.convs.AssistantStatus(t.Context(), who, stale.Request); err != nil || state.State != "failed" {
		t.Fatalf("the stale switch is %+v, %v", state, err)
	}
	if _, err := a.switchTo(who, chat.id, cliworker.Claude, second); err != nil {
		t.Fatal(err)
	}
	change("default")
	if _, err := a.switchTo(who, chat.id, cliworker.Claude, second); err != nil {
		t.Fatalf("a switch that can't apply any more keeps a new one out: %v", err)
	}
}

func TestASwitchNeedsAnIdleConversationTheTokenControls(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who, second := a.twoAccounts()
	chat := a.accepted(who, cliworker.Claude)
	text, err := a.convs.AssistantOpen(t.Context(), a.grantWith(a.owner, "automatic", "ask", true), conversations.AssistantPrompt{Prompt: "text"})
	if err != nil {
		t.Fatal(err)
	}
	other := a.grantWith(a.owner, "ask", "ask", true)
	for name, id := range map[string]int64{"another token's": chat.id, "a text one": text.Conversation, "none": 987654} {
		if _, err := a.switchTo(other, id, cliworker.Claude, second); !errors.Is(err, conversations.ErrGone) && !errors.Is(err, conversations.ErrInactive) {
			t.Errorf("%s: %v", name, err)
		}
	}
	a.rt.busy = true
	if _, err := a.switchTo(who, chat.id, cliworker.Claude, second); codeOf(err) != apierr.CodeConversationBusy {
		t.Fatalf("while it works: %v", err)
	}
	a.rt.busy = false
	asked, err := a.switchTo(who, chat.id, cliworker.Claude, second)
	if err != nil {
		t.Fatal(err)
	}
	a.rt.busy = true
	if rec := a.decide(a.owner, asked.Request, true); rec.Code != http.StatusConflict {
		t.Fatalf("accepted while it works = %d", rec.Code)
	}
	a.rt.busy = false
	started := a.modelOf(chat.id)
	a.sql(`UPDATE assistant_starts SET concluded = 1 WHERE conversation_id = ?`, chat.id)
	if rec := a.decide(a.owner, asked.Request, true); rec.Code != http.StatusNotFound || a.modelOf(chat.id) != started {
		t.Fatalf("a switch of a concluded conversation = %d", rec.Code)
	}
	a.sql(`UPDATE assistant_starts SET concluded = 0 WHERE conversation_id = ?`, chat.id)
	a.rescope(who, "ask")
	if rec := a.decide(a.owner, asked.Request, true); rec.Code != http.StatusNotFound || a.modelOf(chat.id) != started {
		t.Fatalf("a switch after the token changed = %d", rec.Code)
	}
}

func TestASwitchToAnotherCLIMovesWhatTheOwnerAccepted(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who, _ := a.twoAccounts()
	a.owner.connect(cliworker.Codex)
	chat := a.accepted(who, cliworker.Claude)
	asked, err := a.switchTo(who, chat.id, cliworker.Codex, a.owner.accountByID("codex").Selection)
	if err != nil {
		t.Fatal(err)
	}
	a.runs(chat, "t1")
	expect(t, a.decide(a.owner, asked.Request, true), http.StatusNoContent)
	a.refused(chat, "t2")
	if _, err := a.convs.AssistantAction(t.Context(), who, "send_message", chat.id, "more", nil, 0); err != nil {
		t.Fatal(err)
	}
	body := turnBody{Turn: "t3", CLI: "codex", Model: "default", Prompt: "fix it", Account: a.owner.accountByID("codex").Selection}
	if _, events, raw := a.call(t.Context(), chat.capability, "/cli/turn", body); len(events) == 0 || done(events).Status != cliworker.StatusOK {
		t.Fatalf("on Codex = %s", raw)
	}
}

func TestASwitchTheRuntimeRefusedWaitsAndAnUnknownOneIsNeverOfferedAgain(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who, second := a.twoAccounts()
	for name, tc := range map[string]struct {
		err   error
		lands bool
		state string
	}{
		"refused":           {err: &agentrt.StatusError{Code: http.StatusConflict, Message: "busy"}, state: "pending"},
		"lost, not applied": {err: errors.New("the connection was lost"), state: "failed"},
		"lost, but applied": {err: errors.New("the connection was lost"), lands: true, state: "started"},
	} {
		chat := a.accepted(who, cliworker.Claude)
		asked, err := a.switchTo(who, chat.id, cliworker.Claude, second)
		if err != nil {
			t.Fatal(err)
		}
		a.rt.setErr, a.rt.lands = tc.err, tc.lands
		rec := a.decide(a.owner, asked.Request, true)
		a.rt.setErr, a.rt.lands = nil, false
		if ok := rec.Code == http.StatusNoContent; ok != tc.lands {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		if state, err := a.convs.AssistantStatus(t.Context(), who, asked.Request); err != nil || state.State != tc.state {
			t.Errorf("%s: %+v, %v", name, state, err)
		}
		want := http.StatusNotFound
		if tc.state == "pending" {
			want = http.StatusNoContent
		}
		if rec := a.decide(a.owner, asked.Request, true); rec.Code != want {
			t.Errorf("%s, accepted again = %d, want %d", name, rec.Code, want)
		}
	}
}

func TestASwitchLeftHalfwayIsSettledByTheNextOne(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who, second := a.twoAccounts()
	a.owner.connect(cliworker.Codex)
	codex := a.owner.accountByID("codex").Selection
	for name, landed := range map[string]bool{"before the runtime had it": false, "after the runtime had it": true} {
		chat := a.accepted(who, cliworker.Claude)
		left, err := a.switchTo(who, chat.id, cliworker.Codex, codex)
		if err != nil {
			t.Fatal(err)
		}
		a.sql(`UPDATE assistant_starts SET state = 'starting' WHERE id = ?`, left.Request)
		want := "failed"
		if landed {
			want = "started"
			if _, err := a.rt.SetModel(t.Context(), a.agentOf(chat.id), startRevision, agentrt.ModelRef{Provider: "cli-codex", ModelID: "default", Account: codex}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := a.switchTo(who, chat.id, cliworker.Claude, second); err != nil {
			t.Fatalf("%s: a new switch is refused: %v", name, err)
		}
		if state, err := a.convs.AssistantStatus(t.Context(), who, left.Request); err != nil || state.State != want {
			t.Errorf("%s: %+v, %v", name, state, err)
		}
		if _, err := a.convs.AssistantAction(t.Context(), who, "send_message", chat.id, "more", nil, 0); err != nil {
			t.Errorf("%s: the conversation is stuck: %v", name, err)
		}
	}
}

func TestAnOwnerWhoLeavesDuringASwitchStillGetsItApplied(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who, second := a.twoAccounts()
	chat := a.accepted(who, cliworker.Claude)
	asked, err := a.switchTo(who, chat.id, cliworker.Claude, second)
	if err != nil {
		t.Fatal(err)
	}
	request, leave := context.WithCancel(t.Context())
	defer leave()
	limited := false
	a.rt.onSet = func(ctx context.Context) error {
		leave()
		_, limited = ctx.Deadline()
		return ctx.Err()
	}
	r := httptest.NewRequestWithContext(request, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", a.ws, asked.Request), strings.NewReader(`{"accept":true}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(a.owner.cookie)
	a.h.ServeHTTP(httptest.NewRecorder(), r)
	state, err := a.convs.AssistantStatus(t.Context(), who, asked.Request)
	if err != nil || state.State != "started" || a.modelOf(chat.id).Account != second || !limited {
		t.Fatalf("after the owner left: %+v, %v, on %+v, with a time limit %v", state, err, a.modelOf(chat.id), limited)
	}
}

func TestThePolicyBindsAProposedAccountAtEveryStep(t *testing.T) {
	a := newAssistantEnv(t, Container)
	who, second := a.twoAccounts()
	start, err := a.askOn(who, cliworker.Claude, second)
	if err != nil {
		t.Fatal(err)
	}
	chat := a.accepted(who, cliworker.Claude)
	change, err := a.switchTo(who, chat.id, cliworker.Claude, second)
	if err != nil {
		t.Fatal(err)
	}
	a.policy(a.ws, denyPersonalLogins)
	if _, err := a.askOn(who, cliworker.Claude, second); !isDenied(err) {
		t.Errorf("asking: %v", err)
	}
	if _, err := a.switchTo(who, chat.id, cliworker.Claude, second); !isDenied(err) {
		t.Errorf("asking for a switch: %v", err)
	}
	for _, id := range []int64{start.Request, change.Request} {
		if rec := a.decide(a.owner, id, true); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), string(apierr.CodeAgentPolicyModelDenied)) {
			t.Errorf("accepting %d = %d %s", id, rec.Code, rec.Body)
		}
	}
	body := claudeTurn("t1")
	body.Account = second
	if _, _, raw := a.call(t.Context(), chat.capability, "/cli/turn", body); a.runsOf("2") != 0 {
		t.Errorf("a turn ran: %s", raw)
	}
}

func isDenied(err error) bool {
	_, ok := agentpolicy.AsDenied(err)
	return ok
}

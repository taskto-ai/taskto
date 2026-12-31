package conversations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/providers"
)

type storedLogins struct{}

func (storedLogins) ChildAccounts(ctx context.Context, tx *sql.Tx, _, user int64) ([]ChildAccount, error) {
	rows, err := tx.QueryContext(ctx, `SELECT cli||'.'||generation,cli,label,wait_login FROM cli_accounts
 WHERE user_id=? AND state='connected' AND node_id IS NULL AND shared_account_id IS NULL`, user)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ChildAccount
	for rows.Next() {
		a := ChildAccount{Number: 1, Models: []string{"default", "opus"}}
		if err := rows.Scan(&a.Account, &a.CLI, &a.Label, &a.Login); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

var claudeOpus = agentrt.ModelRef{Provider: "cli-claude", ModelID: "opus"}

func newCodingEnv(t *testing.T) *childEnv {
	f := newChildEnv(t)
	f.svc.SetChildLogins(storedLogins{})
	f.login(f.owner.id)
	return f
}

func (f *childEnv) login(user int64) string {
	f.t.Helper()
	f.exec("INSERT INTO cli_accounts (user_id,cli,slot,state,auth_method) VALUES (?,'claude',1,'connected','claude.ai')", user)
	return f.handle(user)
}

func (f *childEnv) handle(user int64) string {
	f.t.Helper()
	var account string
	if err := f.db.QueryRow("SELECT cli||'.'||generation FROM cli_accounts WHERE user_id=?", user).Scan(&account); err != nil {
		f.t.Fatal(err)
	}
	return account
}

func (f *childEnv) sendChoice(status int, id, account string, delegate bool) {
	f.t.Helper()
	body := map[string]any{"content": "Open conversations", "request_id": id, "coding_account": account}
	if delegate {
		body["delegate"] = true
	}
	rec := f.owner.expect(status, "POST", f.endpoint("messages"), body)
	if status == http.StatusAccepted {
		f.sub = decode[SendReply](f.t, rec).SubmissionID
	}
}

func (f *childEnv) choose() int64 {
	f.t.Helper()
	f.sendChoice(202, "chosen", f.handle(f.owner.id), true)
	allowed := f.family().Accounts
	if len(allowed) != 1 || allowed[0].Account != f.handle(f.owner.id) {
		f.t.Fatalf("allowed accounts = %+v", allowed)
	}
	return allowed[0].Delegation
}

func (f *childEnv) openCoding(want error) {
	f.t.Helper()
	r := f.request("coding")
	r.Model = claudeOpus
	if _, err := f.svc.OpenChild(f.t.Context(), f.p, f.sub, r); !errors.Is(err, want) {
		f.t.Fatalf("coding child = %v, want %v", err, want)
	}
	if n := f.count("SELECT count(*) FROM conversation_children WHERE provider LIKE 'cli-%' AND request_key LIKE '%/coding'"); n != 0 {
		f.t.Fatalf("%d coding children were queued", n)
	}
}

func (f *childEnv) runningCodingChild(delegation int64) int64 {
	f.t.Helper()
	id := f.open("server")
	f.tick()
	f.expect(id, "running")
	f.exec("UPDATE conversation_children SET provider='cli-claude',model='opus' WHERE id=? AND delegation=?", id, delegation)
	f.tick()
	f.expect(id, "running")
	return id
}

func (f *childEnv) audited(action string) int {
	return f.count("SELECT count(*) FROM audit_events WHERE action='" + action + "'")
}

func (f *childEnv) withdraw(status int, delegation int64) {
	f.t.Helper()
	f.owner.expect(status, "POST", f.endpoint("children/withdraw-account"), map[string]any{"delegation": delegation})
}

func TestDelegatingDoesNotChooseACodingAccount(t *testing.T) {
	f := newCodingEnv(t)
	f.delegate()
	f.openCoding(ErrChildAccount)
	f.open("server")
	if len(f.family().Accounts) != 0 || f.audited("child_account_chosen") != 0 {
		t.Fatal("delegating chose an account")
	}
}

func TestChoosingACodingAccountDoesNotDelegate(t *testing.T) {
	f := newCodingEnv(t)
	f.sendChoice(400, "alone", f.handle(f.owner.id), false)
	if f.delegationRows() != 0 || f.audited("child_account_chosen") != 0 || len(f.rt.inputs[f.p.AgentConversation]) != 0 {
		t.Fatal("an account alone delegated or sent the message")
	}
}

func TestAChosenAccountCountsForItsDelegationOnlyAndStartsNothing(t *testing.T) {
	f := newCodingEnv(t)
	f.choose()
	if f.audited("child_account_chosen") != 1 {
		t.Fatal("the choice wasn't audited once")
	}
	f.openCoding(ErrChildCoding)
	f.sendChoice(202, "chosen", f.handle(f.owner.id), true)
	if f.audited("child_account_chosen") != 1 {
		t.Fatal("a retried send recorded the choice again")
	}
	f.sendChoice(409, "chosen", "", true)
	f.finish(f.p.AgentConversation)
	f.tick()
	if len(f.family().Accounts) != 0 {
		t.Fatal("the choice outlived its delegation")
	}
	delete(f.runtime.status, f.p.AgentConversation)
	f.delegate()
	f.openCoding(ErrChildAccount)
}

func TestAStoredCodingChildIsNeverStarted(t *testing.T) {
	f := newCodingEnv(t)
	f.svc.SetContinueModels(func(context.Context, Principal, func(providers.Choice) bool) ([]providers.Choice, error) {
		return []providers.Choice{{Provider: claudeOpus.Provider, Models: []providers.ModelChoice{{ID: claudeOpus.ModelID}}}}, nil
	})
	f.choose()
	id := f.open("server")
	f.exec("UPDATE conversation_children SET provider='cli-claude',model='opus' WHERE id=?", id)
	f.tick()
	if f.expect(id, "failed") != 0 {
		t.Fatal("a coding child got a conversation")
	}
}

func TestTakingBackTheAccountStopsWhatRunsOnIt(t *testing.T) {
	f := newCodingEnv(t)
	d := f.choose()
	coding := f.runningCodingChild(d)
	server := f.open("other")
	f.tick()
	f.expect(server, "running")
	f.withdraw(204, d)
	f.expect(coding, "stopping")
	f.tick()
	agent := f.expect(coding, "stopped")
	if !f.abortedOnce(agent) {
		t.Fatal("the running turn wasn't aborted")
	}
	f.expect(server, "running")
	f.openCoding(ErrChildAccount)
	f.withdraw(409, d)
	if f.audited("child_account_withdrawn") != 1 {
		t.Fatal("taking back wasn't audited once")
	}
	f.sendChoice(202, "chosen", f.handle(f.owner.id), true)
	f.openCoding(ErrChildAccount)
	if f.audited("child_account_chosen") != 1 {
		t.Fatal("a retried send gave the account back")
	}
}

func TestACodingAccountChoiceEndsWithWhatItWasMadeOn(t *testing.T) {
	for name, change := range map[string]func(f *childEnv){
		"signed in again, the trigger missing": func(f *childEnv) {
			f.exec("DROP TRIGGER delegation_account_replaced")
			f.exec("UPDATE cli_accounts SET wait_login=wait_login+1")
		},
		"signed in again": func(f *childEnv) { f.exec("UPDATE cli_accounts SET wait_login=wait_login+1") },
		"replaced":        func(f *childEnv) { f.exec("DELETE FROM cli_accounts"); f.login(f.owner.id) },
		"signed out":      func(f *childEnv) { f.exec("UPDATE cli_accounts SET state='reconnect'") },
		"parent shared": func(f *childEnv) {
			reader := f.invite(f.owner, f.p.Workspace, "reader@example.com")
			f.exec("INSERT INTO conversation_members (conversation_id,user_id,role) VALUES (?,?,'viewer')", f.p.Conversation, reader.id)
			f.exec("DELETE FROM conversation_members")
		},
		"owner disabled": func(f *childEnv) {
			f.exec("UPDATE users SET disabled_at='2026-01-01T00:00:00.000Z' WHERE id=?", f.owner.id)
			f.exec("UPDATE users SET disabled_at=NULL WHERE id=?", f.owner.id)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			id := f.runningCodingChild(f.choose())
			change(f)
			missing := strings.HasSuffix(name, "missing")
			if !missing {
				f.expect(id, "stopping")
			}
			f.tick()
			f.expect(id, "stopped")
			if !missing && f.count("SELECT count(*) FROM conversation_delegations WHERE account<>'' AND account_ended=''") != 0 {
				t.Fatal("the choice is still live")
			}
			if name != "parent shared" {
				f.openCoding(ErrChildAccount)
			} else {
				f.openCoding(ErrInactive)
			}
			if f.audited("child_account_withdrawn") != 0 {
				t.Fatal("an end the owner didn't ask for was recorded as theirs")
			}
		})
	}
}

func TestThePolicyIsAskedAtTheChoiceAndWhileAChildRuns(t *testing.T) {
	denials := map[string]agentpolicy.Update{
		"model":    {AllowedModels: &[]string{"script/script-1"}},
		"external": {DeniedClasses: &[]string{"external"}},
	}
	for name, denial := range denials {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			f.setPolicy(f.p.Workspace, f.owner.id, denial)
			f.sendChoice(403, "denied", f.handle(f.owner.id), true)
			if f.delegationRows() != 0 || f.audited("child_account_chosen") != 0 {
				t.Fatal("a refused choice left something behind")
			}
			offered := decode[ChildAccountList](t, f.owner.expect(200, "GET", path(f.p.Workspace, "/child-accounts"), nil))
			if len(offered.Accounts) != 0 {
				t.Fatal("a denied account was offered")
			}
		})
		t.Run(name+" later", func(t *testing.T) {
			f := newCodingEnv(t)
			id := f.runningCodingChild(f.choose())
			f.setPolicy(f.p.Workspace, f.owner.id, denial)
			r := f.request("coding")
			r.Model = claudeOpus
			if _, err := f.svc.OpenChild(t.Context(), f.p, f.sub, r); !isPolicyDenied(err) {
				t.Fatalf("open under a denial = %v", err)
			}
			f.tick()
			f.expect(id, "stopped")
		})
	}
}

func (f *childEnv) withToken(h http.Handler, path, body string) int {
	f.t.Helper()
	if f.token == "" {
		f.token = decode[struct {
			Secret string `json:"token"`
		}](f.t, f.owner.expect(http.StatusCreated, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", f.p.Workspace), map[string]any{"name": "agent"})).Secret
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.AddCookie(f.owner.cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestOnlyTheOwnerInABrowserSessionChoosesAndTakesBack(t *testing.T) {
	f := newCodingEnv(t)
	d := f.choose()
	other := f.invite(f.owner, f.p.Workspace, "other@example.com")
	f.sendChoice(409, "theirs", f.login(other.id), true)
	other.expect(404, "POST", f.endpoint("children/withdraw-account"), map[string]any{"delegation": d})
	elsewhere := f.owner.create(f.p.Workspace, nil)
	f.owner.expect(409, "POST", path(f.p.Workspace, fmt.Sprintf("/%d/children/withdraw-account", elsewhere.ID)), map[string]any{"delegation": d})
	for _, send := range []struct{ path, body string }{
		{f.endpoint("messages"), fmt.Sprintf(`{"content":"x","delegate":true,"request_id":"token","coding_account":%q}`, f.handle(f.owner.id))},
		{f.endpoint("children/withdraw-account"), fmt.Sprintf(`{"delegation":%d}`, d)},
	} {
		for name, h := range map[string]http.Handler{"the route": f.h, "the route if it took tokens": auth.AcceptTokens(f.h)} {
			if code := f.withToken(h, send.path, send.body); code != http.StatusForbidden {
				t.Fatalf("%s: %s with an access token = %d", name, send.path, code)
			}
		}
	}
	if len(f.family().Accounts) != 1 || f.audited("child_account_chosen") != 1 || f.audited("child_account_withdrawn") != 0 {
		t.Fatal("a refused request changed or recorded something")
	}
}

func TestAChoiceAndItsAuditEventAreOneTransaction(t *testing.T) {
	f := newCodingEnv(t)
	f.exec("CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events WHEN NEW.action LIKE 'child_account_%' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END")
	f.sendChoice(500, "chosen", f.handle(f.owner.id), true)
	if len(f.family().Accounts) != 0 {
		t.Fatal("the choice stands without its audit event")
	}
	f.exec("DROP TRIGGER refuse_audit")
	d := f.choose()
	f.exec("CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events WHEN NEW.action LIKE 'child_account_%' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END")
	f.withdraw(500, d)
	if len(f.family().Accounts) != 1 {
		t.Fatal("the choice ended without its audit event")
	}
}

func TestWithNoCodingAccountsWiredNothingIsOfferedOrAccepted(t *testing.T) {
	f := newChildEnv(t)
	account := f.login(f.owner.id)
	offered := decode[ChildAccountList](t, f.owner.expect(200, "GET", path(f.p.Workspace, "/child-accounts"), nil))
	if len(offered.Accounts) != 0 {
		t.Fatal("offered an account nothing can use")
	}
	f.sendChoice(409, "chosen", account, true)
	if f.delegationRows() != 0 || f.audited("child_account_chosen") != 0 {
		t.Fatal("recorded a choice nothing can use")
	}
}

func TestAChoiceNamesTheMessageItBelongsTo(t *testing.T) {
	f := newCodingEnv(t)
	f.choose()
	a := f.family().Accounts[0]
	if at, err := time.Parse(time.RFC3339, a.ChosenAt); a.Message != "Open conversations" || err != nil || time.Since(at).Abs() > time.Minute {
		t.Fatalf("choice = %+v, %v", a, err)
	}
	long := messageStart("  Compare\n\tthe drafts " + strings.Repeat("ã", 200))
	if !strings.HasPrefix(long, "Compare the drafts ã") || len([]rune(long)) != messageStartLength+1 || !strings.HasSuffix(long, "ã…") {
		t.Fatalf("start = %q", long)
	}
}

func TestASettledChoiceIsNotRewrittenByWhatHappensLater(t *testing.T) {
	for name, change := range map[string]func(f *childEnv){
		"signed in again": func(f *childEnv) { f.exec("UPDATE cli_accounts SET wait_login=wait_login+1") },
		"removed":         func(f *childEnv) { f.exec("DELETE FROM cli_accounts") },
		"shared": func(f *childEnv) {
			reader := f.invite(f.owner, f.p.Workspace, "reader@example.com")
			f.exec("INSERT INTO conversation_members (conversation_id,user_id,role) VALUES (?,?,'viewer')", f.p.Conversation, reader.id)
		},
		"disabled": func(f *childEnv) {
			f.exec("UPDATE users SET disabled_at='2026-01-01T00:00:00.000Z' WHERE id=?", f.owner.id)
		},
		"left": func(f *childEnv) { f.exec("DELETE FROM memberships WHERE user_id=?", f.owner.id) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			f.choose()
			f.finish(f.p.AgentConversation)
			f.tick()
			if f.count("SELECT count(*) FROM conversation_delegations WHERE joined=1 AND account<>'' AND account_ended=''") != 1 {
				t.Fatal("the choice didn't settle")
			}
			change(f)
			if f.count("SELECT count(*) FROM conversation_delegations WHERE account_ended=''") != 1 {
				t.Fatal("a settled choice was given another ending")
			}
		})
	}
}

func TestAChoiceNeedsTheSessionToLastUntilItIsRecorded(t *testing.T) {
	f := newCodingEnv(t)
	agent := f.svc.agent
	f.svc.agent = func(ctx context.Context) (Runtime, error) {
		f.exec("DELETE FROM sessions WHERE user_id=?", f.owner.id)
		return agent(ctx)
	}
	f.sendChoice(409, "late", f.handle(f.owner.id), true)
	if f.delegationRows() != 0 || f.audited("child_account_chosen") != 0 || len(f.rt.inputs[f.p.AgentConversation]) != 0 {
		t.Fatal("a session that had ended chose an account")
	}
}

func TestASuggestedOrPlainMessageNeitherDelegatesNorChoosesAnAccount(t *testing.T) {
	f := newCodingEnv(t)
	account := f.handle(f.owner.id)
	choices := map[string]map[string]any{
		"delegate": {"delegate": true},
		"account":  {"coding_account": account},
		"both":     {"delegate": true, "coding_account": account},
	}
	inputs := func() (n int) {
		for _, sent := range f.rt.inputs {
			n += len(sent)
		}
		return n
	}
	for name, choice := range choices {
		plain := map[string]any{"content": "Open conversations", "request_id": "plain-" + name, "plain": true}
		maps.Copy(plain, choice)
		if reply := f.owner.expect(400, "POST", f.endpoint("messages"), plain); !strings.Contains(reply.Body.String(), "a plain message can't delegate") {
			t.Errorf("%s: a plain message was refused for another reason: %s", name, reply.Body)
		}
	}
	if inputs() != 0 || f.delegationRows() != 0 {
		t.Error("a refused plain message was sent or delegated")
	}
	f.sendChoice(202, "own", account, true)
	if inputs() != 1 || f.delegationRows() != 1 {
		t.Error("the owner's own message didn't delegate")
	}

	author := f.invite(f.owner, f.p.Workspace, "author@example.com")
	f.exec("INSERT INTO conversation_members (conversation_id,user_id,role) VALUES (?,?,'viewer')", f.p.Conversation, author.id)
	f.exec("INSERT INTO conversation_suggestions(conversation_id,author_id,content) VALUES (?,?,'Open conversations')", f.p.Conversation, author.id)
	var id int64
	if err := f.db.QueryRow("SELECT id FROM conversation_suggestions").Scan(&id); err != nil {
		t.Fatal(err)
	}
	suggested := f.endpoint(fmt.Sprintf("suggestions/%d/send", id))
	for name, choice := range choices {
		f.owner.expect(400, "POST", suggested, choice)
		if inputs() != 1 || f.delegationRows() != 1 || f.count("SELECT count(*) FROM conversation_suggestions") != 1 {
			t.Errorf("%s: a refused suggestion was sent, delegated or lost", name)
		}
	}
	f.owner.expect(202, "POST", suggested, map[string]any{})
	if inputs() != 2 || f.delegationRows() != 1 {
		t.Error("a suggestion wasn't sent as an ordinary message")
	}
}

//go:build unix

package cliaccounts

import (
	"database/sql"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/conversations"
)

func TestChildAccountsAreTheOwnersPersonalClaudeAndCodexOnTheContainerWorker(t *testing.T) {
	e := newEnv(t, Local, nil)
	e.svc.mode = Container
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := e.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	list := func(user int64) []conversations.ChildAccount {
		t.Helper()
		tx, err := e.db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		found, err := e.svc.ChildAccounts(t.Context(), tx, ws, user)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	for _, cli := range []string{"claude", "codex", "grok", "opencode", "antigravity"} {
		exec("INSERT INTO cli_accounts (user_id,cli,slot,state,auth_method) VALUES (?,?,1,'connected','x')", owner.id, cli)
	}
	got := list(owner.id)
	if len(got) != 2 || got[0].CLI != "claude" || got[1].CLI != "codex" || got[0].Account == "" {
		t.Fatalf("offered %+v", got)
	}
	if len(list(other.id)) != 0 {
		t.Fatal("offered another person's accounts")
	}
	e.svc.mode = Local
	if len(list(owner.id)) != 0 {
		t.Fatal("offered accounts outside the container worker")
	}
	e.svc.mode = Container
	exec("UPDATE cli_accounts SET state='reconnect' WHERE cli='codex'")
	exec("INSERT INTO nodes (user_id,identity,credential_hash,name,os,version,address,phrase,expires_at,confirmed_at) VALUES (?,'id',randomblob(16),'laptop','linux','1','a','p',9999999999999,1)", owner.id)
	exec("UPDATE cli_accounts SET node_id=(SELECT id FROM nodes) WHERE cli='claude'")
	if got := list(owner.id); len(got) != 0 {
		t.Fatalf("offered a signed-out or computer account: %+v", got)
	}
	exec("UPDATE cli_accounts SET node_id=NULL WHERE cli='claude'")
	exec("INSERT INTO cli_workspace_modes (workspace_id,default_mode) VALUES (?,'shared')", ws)
	if got := list(owner.id); len(got) != 0 {
		t.Fatalf("offered a personal account where only shared ones are allowed: %+v", got)
	}
	exec("DELETE FROM cli_workspace_modes")
	exec("INSERT INTO cli_shared_accounts (workspace_id,cli,label,base_url) VALUES (?,'claude','shared','https://example.org')", ws)
	exec("DELETE FROM cli_accounts")
	exec("INSERT INTO cli_accounts (user_id,cli,state,shared_account_id) VALUES (?,'claude','connected',(SELECT id FROM cli_shared_accounts))", owner.id)
	if got := list(owner.id); len(got) != 0 {
		t.Fatalf("offered a shared account: %+v", got)
	}
}

func TestAChoiceOfALaterSlotEndsWithThatLoginOnly(t *testing.T) {
	for _, cli := range []string{"claude", "codex"} {
		for name, end := range map[string]string{
			"signed in again": "UPDATE cli_accounts SET wait_login=wait_login+1 WHERE cli=? AND slot=2",
			"removed":         "DELETE FROM cli_accounts WHERE cli=? AND slot=2",
		} {
			t.Run(cli+" "+name, func(t *testing.T) {
				e := newEnv(t, Local, nil)
				e.svc.mode = Container
				owner, ws := e.setup()
				exec := func(query string, args ...any) {
					t.Helper()
					if _, err := e.db.Exec(query, args...); err != nil {
						t.Fatal(err)
					}
				}
				for slot := range 3 {
					exec("INSERT INTO cli_accounts (user_id,cli,slot,state,auth_method) VALUES (?,?,?,'connected','x')", owner.id, cli, slot+1)
				}
				exec("INSERT INTO conversations (workspace_id,owner_id,agent_id) VALUES (?,?,1)", ws, owner.id)
				tx, err := e.db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
				if err != nil {
					t.Fatal(err)
				}
				offered, err := e.svc.ChildAccounts(t.Context(), tx, ws, owner.id)
				_ = tx.Rollback()
				if err != nil || len(offered) != 3 || !strings.HasPrefix(offered[1].Account, cli+"-2.") || offered[1].Number != 2 {
					t.Fatalf("offered %+v, %v", offered, err)
				}
				for _, a := range offered {
					exec("INSERT INTO conversation_delegations (parent_id,request_id,recorded,account,account_login) VALUES ((SELECT id FROM conversations),?,1,?,?)", a.Account, a.Account, a.Login)
				}
				exec(end, cli)
				var ended, count string
				if err := e.db.QueryRow("SELECT group_concat(account), count(*) FROM conversation_delegations WHERE account_ended='login'").Scan(&ended, &count); err != nil || count != "1" || ended != offered[1].Account {
					t.Fatalf("ended %q of %q, %v", ended, offered[1].Account, err)
				}
			})
		}
	}
}

func TestRoutineAccountsSayWhetherTheWorkspaceLetsAPersonUseTheirOwn(t *testing.T) {
	e := newEnv(t, Local, nil)
	e.svc.mode = Container
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := e.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	list := func(user int64) (bool, []conversations.ChildAccount) {
		t.Helper()
		tx, err := e.db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		own, found, err := e.svc.RoutineAccounts(t.Context(), tx, ws, user)
		if err != nil {
			t.Fatal(err)
		}
		return own, found
	}
	exec("INSERT INTO cli_accounts (user_id,cli,slot,state,auth_method,label) VALUES (?,'codex',1,'connected','x','Mine')", owner.id)
	if own, got := list(owner.id); !own || len(got) != 1 || got[0].CLI != "codex" || got[0].Label != "Mine" {
		t.Fatalf("the owner's = %v %+v", own, got)
	}
	if own, got := list(other.id); !own || len(got) != 0 {
		t.Fatalf("another person's = %v %+v", own, got)
	}
	exec("INSERT INTO cli_workspace_modes (workspace_id,default_mode) VALUES (?,'shared')", ws)
	if own, got := list(owner.id); own || len(got) != 0 {
		t.Fatalf("shared accounts only = %v %+v", own, got)
	}
}

package nodes

import (
	"database/sql"
	"errors"
	"testing"
)

func accountsOf(t *testing.T, d *sql.DB) map[string]int64 {
	t.Helper()
	rows, err := d.Query(`SELECT user_id || '/' || cli, coalesce(node_id, 0) FROM cli_accounts`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var key string
		var node int64
		if err := rows.Scan(&key, &node); err != nil {
			t.Fatal(err)
		}
		out[key] = node
	}
	return out
}

func TestRevokeDeletesThatComputersAccountsAndNoOthers(t *testing.T) {
	s, d := setup(t)
	a := confirmed(t, s, 1, 1)
	b := confirmed(t, s, 1, 1)
	c := confirmed(t, s, 2, 2)
	for _, q := range []struct {
		user, node int64
		cli        string
	}{{1, a.ID, "claude"}, {1, b.ID, "codex"}, {1, 0, "grok"}, {2, c.ID, "claude"}} {
		var node any
		if q.node != 0 {
			node = q.node
		}
		if _, err := d.Exec(`INSERT INTO cli_accounts (user_id, cli, slot, state, node_id) VALUES (?, ?, 1, 'connected', ?)`, q.user, q.cli, node); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Exec(`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (10, 1, 1, 90)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO cli_sessions (conversation_id, account_id, session_id) SELECT 10, id, 's' FROM cli_accounts WHERE user_id = 1 AND cli = 'claude'`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
		SELECT 't1', 't1', node_id, user_id, 1, 10, id, generation, cli, slot, 1000, 1000 + 1800000, 'nnnnnnnnnnnnnnnnnnnn' FROM cli_accounts WHERE user_id = 1 AND cli = 'claude'`); err != nil {
		t.Fatal(err)
	}

	if err := s.Revoke(t.Context(), 2, a.ID); !errors.Is(err, ErrRefused) {
		t.Fatalf("another person's revoke: %v", err)
	}
	if got := accountsOf(t, d); len(got) != 4 {
		t.Fatalf("a refused revoke deleted accounts: %v", got)
	}

	if err := s.Revoke(t.Context(), 1, a.ID); err != nil {
		t.Fatal(err)
	}
	got := accountsOf(t, d)
	if _, there := got["1/claude"]; there || len(got) != 3 || got["1/codex"] != b.ID || got["2/claude"] != c.ID {
		t.Fatalf("accounts after the revoke: %v", got)
	}
	if _, there := got["1/grok"]; !there {
		t.Fatal("the person's account on the server was deleted")
	}
	var sessions int
	if err := d.QueryRow(`SELECT count(*) FROM cli_sessions`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("sessions of the deleted account: %d, %v", sessions, err)
	}
	var kind string
	var stopOwed bool
	if err := d.QueryRow(`SELECT end_kind, stop_confirmed_at IS NULL FROM node_turns WHERE execution = 't1'`).Scan(&kind, &stopOwed); err != nil || kind != "revoked" || !stopOwed {
		t.Fatalf("the revoked computer's turn: %q, stop owed %v, %v", kind, stopOwed, err)
	}

	if err := s.Revoke(t.Context(), 1, a.ID); !errors.Is(err, ErrRefused) {
		t.Fatalf("revoking twice: %v", err)
	}
	if got := accountsOf(t, d); len(got) != 3 {
		t.Fatalf("a refused second revoke deleted accounts: %v", got)
	}
}

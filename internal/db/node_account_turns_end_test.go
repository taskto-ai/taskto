package db

import "testing"

func (f *nodeFixture) openTurnOn(execution string, node, ws, conv, account int64, cli string) {
	f.t.Helper()
	f.mustInsert(f.turn(execution, node, 1, ws, conv, account, cli))
}

func (f *nodeFixture) endKind(execution string) string {
	return f.text(`SELECT end_kind FROM node_turns WHERE execution = ?`, execution)
}

func TestRemovingAnAccountEndsItsOpenNodeTurnsAndOnlyThose(t *testing.T) {
	f := newNodeFixture(t)
	f.openTurnOn("mine", 1, 1, 10, 100, "claude")
	f.openTurnOn("other-account", 3, 1, 13, 101, "codex")
	f.openTurnOn("finished", 1, 2, 12, 100, "claude")
	f.exec(`UPDATE node_turns SET ended_at = ?, end_kind = 'done', done_status = 'ok' WHERE execution = 'finished'`, turnStart+5)
	f.exec(`DELETE FROM cli_accounts WHERE id = 100`)
	if got := f.endKind("mine"); got != "revoked" {
		t.Fatalf("the removed account's open turn ended as %q", got)
	}
	if f.int(`SELECT stop_confirmed_at IS NULL FROM node_turns WHERE execution = 'mine'`) != 1 {
		t.Fatal("the removed account's turn does not owe a stop")
	}
	if got := f.endKind("other-account"); got != "" {
		t.Fatalf("another account's turn ended as %q", got)
	}
	if got := f.endKind("finished"); got != "done" || f.int(`SELECT ended_at FROM node_turns WHERE execution = 'finished'`) != turnStart+5 {
		t.Fatal("a turn that had ended was ended again")
	}
}

func TestMovingAnAccountEndsItsOpenNodeTurns(t *testing.T) {
	for name, move := range map[string]string{
		"to another computer": `UPDATE cli_accounts SET node_id = 3 WHERE id = 100`,
		"to the server":       `UPDATE cli_accounts SET node_id = NULL WHERE id = 100`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newNodeFixture(t)
			f.openTurnOn("mine", 1, 1, 10, 100, "claude")
			f.openTurnOn("other-account", 3, 1, 13, 101, "codex")
			f.exec(move)
			if got := f.endKind("mine"); got != "revoked" {
				t.Fatalf("the moved account's open turn ended as %q", got)
			}
			if got := f.endKind("other-account"); got != "" {
				t.Fatalf("another account's turn ended as %q", got)
			}
		})
	}
}

func TestAnUpdateThatKeepsTheNodeLeavesTheTurnOpen(t *testing.T) {
	f := newNodeFixture(t)
	f.openTurnOn("mine", 1, 1, 10, 100, "claude")
	f.exec(`UPDATE cli_accounts SET node_id = 1, label = 'Work', state = 'reconnect' WHERE id = 100`)
	if got := f.endKind("mine"); got != "" {
		t.Fatalf("a change that kept the node ended the turn as %q", got)
	}
}

func TestARolledBackMoveOrRemovalLeavesTheTurnOpen(t *testing.T) {
	f := newNodeFixture(t)
	f.openTurnOn("mine", 1, 1, 10, 100, "claude")
	for _, q := range []string{`UPDATE cli_accounts SET node_id = 3 WHERE id = 100`, `DELETE FROM cli_accounts WHERE id = 100`} {
		tx, err := f.db.BeginTx(f.ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(f.ctx, q); err != nil {
			t.Fatal(err)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		if got := f.endKind("mine"); got != "" {
			t.Fatalf("%s: a rolled back change ended the turn as %q", q, got)
		}
	}
}

func TestARemovedAccountOfAHardDeletedComputerTakesItsTurnRowsWithIt(t *testing.T) {
	f := newNodeFixture(t)
	f.openTurnOn("mine", 1, 1, 10, 100, "claude")
	f.exec(`DELETE FROM nodes WHERE id = 1`)
	if f.int(`SELECT count(*) FROM node_turns WHERE execution = 'mine'`) != 0 {
		t.Fatal("a computer's row deleted for good left its turn rows")
	}
	if f.int(`SELECT count(*) FROM cli_accounts WHERE id = 100`) != 0 {
		t.Fatal("a computer's row deleted for good left its account")
	}
}

func TestASoftRemovedComputerKeepsItsRevokedTurnsAndOwesTheStop(t *testing.T) {
	f := newNodeFixture(t)
	f.openTurnOn("mine", 1, 1, 10, 100, "claude")
	f.exec(`UPDATE nodes SET removed_at = 9 WHERE id = 1`)
	f.exec(`DELETE FROM cli_accounts WHERE node_id = 1`)
	if got := f.endKind("mine"); got != "revoked" {
		t.Fatalf("turn of a removed computer ended as %q", got)
	}
	if f.int(`SELECT stop_confirmed_at IS NULL FROM node_turns WHERE execution = 'mine'`) != 1 {
		t.Fatal("the turn of a removed computer does not owe a stop")
	}
}

func TestAnAccountsOwnerCliAndSlotNeverChangeInPlace(t *testing.T) {
	const never = "never change"
	f := newNodeFixture(t)
	f.exec(`INSERT INTO cli_shared_accounts (id, workspace_id, cli, label, base_url) VALUES (9, 1, 'claude', 'team', 'https://gateway.example.test')`)
	f.exec(`INSERT INTO cli_accounts (id, user_id, cli, slot, state) VALUES (200, 1, 'grok', 1, 'connected')`)
	for name, q := range map[string]string{
		"owner":               `UPDATE cli_accounts SET user_id = 2 WHERE id = 200`,
		"CLI":                 `UPDATE cli_accounts SET cli = 'codex' WHERE id = 200`,
		"slot":                `UPDATE cli_accounts SET slot = 2 WHERE id = 200`,
		"shared":              `UPDATE cli_accounts SET shared_account_id = 9, slot = NULL WHERE id = 200`,
		"node account's slot": `UPDATE cli_accounts SET slot = 2 WHERE id = 100`,
	} {
		t.Run(name, func(t *testing.T) { f.refuse(never, q) })
	}
	f.exec(`UPDATE cli_accounts SET user_id = 1, cli = 'grok', slot = 1 WHERE id = 200`)
}

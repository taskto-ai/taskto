package db

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

const (
	turnStart    = int64(1_700_000_000_000)
	turnDeadline = turnStart + 30*60*1000
)

type nodeFixture struct {
	t   *testing.T
	ctx context.Context
	db  *sql.DB
}

func (f *nodeFixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.ExecContext(f.ctx, q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f *nodeFixture) refuse(want, q string, args ...any) {
	f.t.Helper()
	_, err := f.db.ExecContext(f.ctx, q, args...)
	if err == nil {
		f.t.Fatalf("accepted: %s", q)
	}
	if !strings.Contains(err.Error(), want) {
		f.t.Fatalf("%s: error %q does not say %q", q, err, want)
	}
}

func (f *nodeFixture) int(q string, args ...any) int64 {
	f.t.Helper()
	var n int64
	if err := f.db.QueryRowContext(f.ctx, q, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (f *nodeFixture) text(q string, args ...any) string {
	f.t.Helper()
	var s sql.NullString
	if err := f.db.QueryRowContext(f.ctx, q, args...).Scan(&s); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return s.String
}

func (f *nodeFixture) generation(account int64) int64 {
	return f.int(`SELECT generation FROM cli_accounts WHERE id = ?`, account)
}

func (f *nodeFixture) addNode(id, user int64) {
	f.exec(`INSERT INTO nodes (id, user_id, identity, credential_hash, name, os, version, address, phrase, expires_at, confirmed_at)
		VALUES (?, ?, (SELECT cli_identity FROM users WHERE id = ?), randomblob(16), 'laptop', 'linux', 'v1', 'a', 'p', 1, 1)`, id, user, user)
}

func newNodeFixture(t *testing.T) *nodeFixture {
	t.Helper()
	ctx := t.Context()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	f := &nodeFixture{t: t, ctx: ctx, db: sqlDB}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.test', 'A', 'x'), (2, 'b@example.test', 'B', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One'), (2, 'Two')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin'), (1, 2, 'member'), (2, 1, 'admin')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (10, 1, 1, 90), (11, 1, 2, 91), (12, 2, 1, 92), (13, 1, 1, 93)`,
	} {
		f.exec(q)
	}
	f.addNode(1, 1)
	f.addNode(2, 2)
	f.addNode(3, 1)
	f.exec(`INSERT INTO node_workspaces (node_id, workspace_id, user_id) VALUES (1, 1, 1), (1, 2, 1), (2, 1, 2), (3, 1, 1)`)
	f.exec(`INSERT INTO cli_accounts (id, user_id, cli, slot, state, node_id) VALUES (100, 1, 'claude', 1, 'connected', 1), (101, 1, 'codex', 1, 'connected', 3), (102, 2, 'claude', 1, 'connected', 2)`)
	return f
}

type turnRow struct {
	execution, turnID, cli, nonce      string
	attempt                            int
	node, user, ws, conv, account, gen int64
	slot                               int
	started, deadline                  int64
}

func (f *nodeFixture) turn(execution string, node, user, ws, conv, account int64, cli string) turnRow {
	return turnRow{
		execution: execution, turnID: execution, cli: cli, nonce: strings.Repeat("n", 16) + execution, attempt: 1,
		node: node, user: user, ws: ws, conv: conv, account: account, gen: f.generation(account), slot: 1,
		started: turnStart, deadline: turnDeadline,
	}
}

func (f *nodeFixture) insert(r turnRow) error {
	_, err := f.db.ExecContext(f.ctx, `INSERT INTO node_turns
		(execution, turn_id, attempt, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.execution, r.turnID, r.attempt, r.node, r.user, r.ws, r.conv, r.account, r.gen, r.cli, r.slot, r.started, r.deadline, r.nonce)
	return err
}

func (f *nodeFixture) mustInsert(r turnRow) {
	f.t.Helper()
	if err := f.insert(r); err != nil {
		f.t.Fatal(err)
	}
}

func (f *nodeFixture) mustRefuse(want string, r turnRow) {
	f.t.Helper()
	err := f.insert(r)
	if err == nil {
		f.t.Fatalf("accepted a turn that %q refuses: %+v", want, r)
	}
	if !strings.Contains(err.Error(), want) {
		f.t.Fatalf("error %q does not say %q", err, want)
	}
}

func (f *nodeFixture) openTurns() map[string]bool {
	rows, err := f.db.QueryContext(f.ctx, `SELECT execution FROM node_turns WHERE ended_at IS NULL`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			f.t.Fatal(err)
		}
		out[e] = true
	}
	return out
}

func TestNodeCLITurnsMigrationKeepsExistingAccountsWorking(t *testing.T) {
	ctx := t.Context()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, migrationsBefore(t, "_node_cli_turns.sql")); err != nil {
		t.Fatal(err)
	}
	f := &nodeFixture{t: t, ctx: ctx, db: sqlDB}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.test', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'W')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (5, 1, 1, 9)`,
		`INSERT INTO cli_shared_accounts (id, workspace_id, cli, label, base_url) VALUES (9, 1, 'claude', 'team', 'https://gateway.example.test')`,
		`INSERT INTO cli_accounts (id, user_id, cli, slot, label, state, auth_method, limits) VALUES (7, 1, 'codex', 2, 'Work', 'reconnect', 'chatgpt', '[]')`,
		`INSERT INTO cli_accounts (id, user_id, cli, shared_account_id, state) VALUES (8, 1, 'claude', 9, 'connected')`,
		`INSERT INTO cli_sessions (conversation_id, account_id, session_id, used, skills_hash) VALUES (5, 7, 'old-session', 6, 'stamp'), (5, 8, 'shared-session', 7, '')`,
		`INSERT INTO cli_switch_queue (user_id, position, account_id) VALUES (1, 1, 7)`,
	} {
		f.exec(q)
	}
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	if got := f.text(`SELECT cli || ':' || slot || ':' || label || ':' || state || ':' || auth_method || ':' || limits FROM cli_accounts WHERE id = 7`); got != "codex:2:Work:reconnect:chatgpt:[]" {
		t.Fatalf("account 7 = %q", got)
	}
	if got := f.int(`SELECT count(*) FROM cli_accounts WHERE node_id IS NULL`); got != 2 {
		t.Fatalf("%d accounts on the server, want both", got)
	}
	if f.generation(7) != 7 || f.generation(8) != 8 {
		t.Fatalf("existing accounts' generations are %d and %d, want their IDs", f.generation(7), f.generation(8))
	}
	if got := f.text(`SELECT session_id || ':' || used || ':' || skills_hash || ':' || generation FROM cli_sessions WHERE account_id = 7`); got != "old-session:6:stamp:7" {
		t.Fatalf("session of account 7 = %q", got)
	}
	if got := f.int(`SELECT account_id FROM cli_switch_queue WHERE user_id = 1`); got != 7 {
		t.Fatalf("queue entry = %d", got)
	}

	f.exec(`INSERT INTO cli_accounts (user_id, cli, slot, state, auth_method) VALUES (1, 'grok', 1, 'connected', 'oauth')`)
	grok := f.int(`SELECT id FROM cli_accounts WHERE cli = 'grok'`)
	if f.generation(grok) <= 8 {
		t.Fatalf("a new account's generation %d is not above the existing ones", f.generation(grok))
	}
	upsert := `INSERT INTO cli_accounts (user_id, cli, slot, state, auth_method) VALUES (1, 'codex', 2, 'connected', 'chatgpt')
		ON CONFLICT (user_id, cli, slot) DO UPDATE SET state = 'connected', updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
		WHERE cli_accounts.state <> 'connected'`
	f.exec(upsert)
	if f.generation(7) != 7 || f.text(`SELECT state FROM cli_accounts WHERE id = 7`) != "connected" {
		t.Fatal("the reconnect upsert changed the generation or didn't reconnect")
	}
	f.exec(`INSERT INTO cli_sessions (conversation_id, account_id, session_id) VALUES (5, ?, 'fresh')`, grok)
	if got := f.int(`SELECT generation FROM cli_sessions WHERE account_id = ?`, grok); got != f.generation(grok) {
		t.Fatalf("a session written without a generation got %d, want the account's %d", got, f.generation(grok))
	}
	f.exec(`INSERT INTO cli_sessions (conversation_id, account_id, session_id, used) VALUES (5, 7, 'again', 8)
		ON CONFLICT (conversation_id, account_id) DO UPDATE SET session_id = excluded.session_id, used = excluded.used`)
	if got := f.text(`SELECT session_id || ':' || generation FROM cli_sessions WHERE account_id = 7`); got != "again:7" {
		t.Fatalf("session upsert = %q", got)
	}
	f.exec(`UPDATE cli_accounts SET label = 'Renamed', limits = '[]' WHERE id = 7`)
	f.exec(`DELETE FROM cli_accounts WHERE id = 7`)
	if got := f.int(`SELECT count(*) FROM cli_sessions WHERE account_id = 7`) + f.int(`SELECT count(*) FROM cli_switch_queue WHERE account_id = 7`); got != 0 {
		t.Fatalf("%d rows left of a deleted account", got)
	}
	if got := f.int(`SELECT count(*) FROM pragma_foreign_key_check`); got != 0 {
		t.Fatalf("%d foreign key violations", got)
	}
}

func TestAccountGenerationIsNeverGivenTwice(t *testing.T) {
	f := newNodeFixture(t)
	first := f.generation(100)
	f.exec(`INSERT INTO cli_accounts (user_id, cli, slot, state) VALUES (1, 'grok', 1, 'connected'), (1, 'grok', 2, 'connected'), (1, 'grok', 3, 'connected')`)
	seen := map[int64]bool{}
	rows, err := f.db.QueryContext(f.ctx, `SELECT generation FROM cli_accounts`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var g int64
		if err := rows.Scan(&g); err != nil {
			t.Fatal(err)
		}
		if g <= 0 || seen[g] {
			t.Fatalf("generation %d is zero or given twice", g)
		}
		seen[g] = true
	}
	rows.Close()

	f.exec(`DELETE FROM cli_accounts WHERE id = 100`)
	f.exec(`INSERT INTO cli_accounts (id, user_id, cli, slot, state, node_id) VALUES (100, 1, 'claude', 1, 'connected', 1)`)
	if f.generation(100) == first || f.generation(100) < first {
		t.Fatalf("a slot deleted and made again with its ID has generation %d, the old one had %d", f.generation(100), first)
	}

	g0 := f.generation(100)
	f.exec(`UPDATE cli_accounts SET node_id = NULL WHERE id = 100`)
	g1 := f.generation(100)
	f.exec(`UPDATE cli_accounts SET node_id = 1 WHERE id = 100`)
	g2 := f.generation(100)
	if g0 >= g1 || g1 >= g2 {
		t.Fatalf("server to computer and back gave %d, %d, %d: want three increasing values", g0, g1, g2)
	}
	f.exec(`UPDATE cli_accounts SET label = 'x', state = 'reconnect', limits = '[]' WHERE id = 100`)
	f.exec(`UPDATE cli_accounts SET node_id = 1 WHERE id = 100`)
	if f.generation(100) != g2 {
		t.Fatal("an update that doesn't move the account changed its generation")
	}
}

func TestAGenerationDrawnForAnAccountThatIsGoneIsNeverGivenToAnother(t *testing.T) {
	f := newNodeFixture(t)
	gone := f.generation(102)
	if gone != f.int(`SELECT max(generation) FROM cli_accounts`) {
		t.Fatalf("the fixture's latest generation is not account 102's: %d", gone)
	}
	f.exec(`DELETE FROM cli_accounts WHERE id = 102`)
	f.refuse("only given by the counter", `UPDATE cli_accounts SET generation = ? WHERE id = 100`, gone)
	f.refuse("only given by the counter", `UPDATE cli_accounts SET generation = ? WHERE id = 101`, gone)
	for _, id := range []int64{100, 101} {
		if f.generation(id) == gone {
			t.Fatalf("account %d holds the generation drawn for an account that is gone", id)
		}
	}
	f.exec(`INSERT INTO cli_accounts (id, user_id, cli, slot, state) VALUES (102, 2, 'claude', 1, 'connected')`)
	if f.generation(102) <= gone {
		t.Fatalf("a new account with the same ID has generation %d, not above %d", f.generation(102), gone)
	}
}

func TestAccountGenerationGuards(t *testing.T) {
	f := newNodeFixture(t)
	f.refuse("only given by the counter", `UPDATE cli_accounts SET generation = 5000 WHERE id = 100`)
	f.refuse("only given by the counter", `UPDATE cli_accounts SET generation = 0 WHERE id = 100`)
	f.refuse("only given by the counter", `UPDATE cli_accounts SET generation = generation - 1 WHERE id = 100`)
	f.refuse("only given by the counter", `UPDATE cli_accounts SET generation = ? WHERE id = 101`, f.int(`SELECT last FROM cli_account_generations`))
	f.refuse("UNIQUE", `INSERT INTO cli_accounts (user_id, cli, slot, state, generation) VALUES (1, 'grok', 5, 'connected', ?)`, f.generation(101))
	f.refuse("only given by the counter", `INSERT INTO cli_accounts (user_id, cli, slot, state, generation) VALUES (1, 'grok', 1, 'connected', 99999)`)
	freed := f.generation(101)
	f.exec(`DELETE FROM cli_accounts WHERE id = 101`)
	f.exec(`INSERT INTO cli_accounts (id, user_id, cli, slot, state, generation) VALUES (200, 1, 'grok', 2, 'connected', ?)`, freed)
	if f.generation(200) == freed {
		t.Fatal("a row inserted with a generation of its own kept it")
	}
	f.refuse("never lowered", `UPDATE cli_account_generations SET last = last - 1`)
	f.refuse("never removed", `DELETE FROM cli_account_generations`)
	f.refuse("one row", `INSERT INTO cli_account_generations (last) VALUES (0)`)
	f.refuse("one row", `INSERT OR REPLACE INTO cli_account_generations (last) VALUES (0)`)
	f.refuse("NOT NULL", `UPDATE cli_account_generations SET last = NULL`)
	f.refuse("cannot store", `UPDATE cli_account_generations SET last = 'many'`)
	f.refuse("only named when the counter is raised", `UPDATE cli_account_generations SET last_account_id = 100`)
	f.refuse("only given by the counter", `UPDATE cli_accounts SET generation = 5000 WHERE id = (SELECT last_account_id FROM cli_account_generations)`)
	f.refuse("NOT NULL", `INSERT INTO cli_accounts (user_id, cli, slot, state, generation) VALUES (1, 'grok', 4, 'connected', NULL)`)
	f.exec(`UPDATE cli_accounts SET generation = generation WHERE id = 100`)
	raised := f.int(`SELECT last FROM cli_account_generations`)
	f.exec(`UPDATE cli_account_generations SET last = last + 1, last_account_id = 100`)
	f.exec(`UPDATE cli_accounts SET generation = (SELECT last FROM cli_account_generations) WHERE id = 100`)
	if f.generation(100) != raised+1 {
		t.Fatal("a draw made by raising the counter and naming the account was not accepted as a new number")
	}
	before := f.int(`SELECT last FROM cli_account_generations`)
	f.exec(`DELETE FROM cli_accounts`)
	if f.int(`SELECT last FROM cli_account_generations`) != before {
		t.Fatal("removing accounts changed the counter")
	}
	f.exec(`INSERT INTO cli_accounts (user_id, cli, slot, state) VALUES (1, 'claude', 1, 'connected')`)
	if f.generation(f.int(`SELECT id FROM cli_accounts`)) <= before {
		t.Fatal("a new account after every account was removed got a value already given")
	}
}

func TestAccountOnAComputerIsAPersonalLoginOnTheOwnersPairedComputer(t *testing.T) {
	const own = "an account on a computer must be"
	f := newNodeFixture(t)
	f.exec(`INSERT INTO cli_shared_accounts (id, workspace_id, cli, label, base_url) VALUES (9, 1, 'claude', 'team', 'https://gateway.example.test')`)
	f.exec(`INSERT INTO nodes (id, user_id, identity, credential_hash, name, os, version, address, phrase, expires_at)
		VALUES (4, 1, (SELECT cli_identity FROM users WHERE id = 1), randomblob(16), 'unconfirmed', 'linux', 'v', 'a', 'p', 1)`)
	f.addNode(5, 1)
	f.exec(`UPDATE nodes SET removed_at = 7 WHERE id = 5`)
	for name, q := range map[string]string{
		"another person's computer":    `INSERT INTO cli_accounts (user_id, cli, slot, state, node_id) VALUES (1, 'grok', 1, 'connected', 2)`,
		"a computer that isn't there":  `INSERT INTO cli_accounts (user_id, cli, slot, state, node_id) VALUES (1, 'grok', 1, 'connected', 999)`,
		"an unconfirmed computer":      `INSERT INTO cli_accounts (user_id, cli, slot, state, node_id) VALUES (1, 'grok', 1, 'connected', 4)`,
		"a removed computer":           `INSERT INTO cli_accounts (user_id, cli, slot, state, node_id) VALUES (1, 'grok', 1, 'connected', 5)`,
		"a shared account":             `INSERT INTO cli_accounts (user_id, cli, slot, state, node_id, shared_account_id) VALUES (1, 'claude', NULL, 'connected', 1, 9)`,
		"OpenCode":                     `INSERT INTO cli_accounts (user_id, cli, slot, state, node_id) VALUES (1, 'opencode', 1, 'connected', 1)`,
		"moving to another person's":   `UPDATE cli_accounts SET node_id = 2 WHERE id = 100`,
		"moving to a removed one":      `UPDATE cli_accounts SET node_id = 5 WHERE id = 100`,
		"moving to an unconfirmed":     `UPDATE cli_accounts SET node_id = 4 WHERE id = 100`,
		"the account's owner changing": `UPDATE cli_accounts SET user_id = 2 WHERE id = 100`,
		"the CLI becoming OpenCode":    `UPDATE cli_accounts SET cli = 'opencode' WHERE id = 100`,
		"becoming a shared account":    `UPDATE cli_accounts SET shared_account_id = 9, slot = NULL WHERE id = 100`,
	} {
		t.Run(name, func(t *testing.T) { f.refuse(own, q) })
	}
	f.exec(`INSERT INTO cli_accounts (user_id, cli, slot, state, node_id) VALUES (1, 'grok', 1, 'connected', 1)`)
	f.exec(`UPDATE cli_accounts SET node_id = 3 WHERE id = 100`)
	f.exec(`UPDATE cli_accounts SET node_id = NULL WHERE id = 100`)
	f.exec(`UPDATE cli_accounts SET cli = 'opencode', slot = 1 WHERE id = 100`)
}

func TestAnAccountOnARemovedComputerCanStillBeRenamedAndReconnected(t *testing.T) {
	f := newNodeFixture(t)
	f.exec(`UPDATE nodes SET removed_at = 5 WHERE id = 1`)
	f.exec(`UPDATE cli_accounts SET label = 'Renamed', state = 'reconnect', limits = '[]', slot = 2 WHERE id = 100`)
	if got := f.text(`SELECT label || ':' || state || ':' || slot FROM cli_accounts WHERE id = 100`); got != "Renamed:reconnect:2" {
		t.Fatalf("account = %q", got)
	}
}

func TestASessionKeepsTheGenerationItWasWrittenWith(t *testing.T) {
	f := newNodeFixture(t)
	f.exec(`INSERT INTO cli_sessions (conversation_id, account_id, session_id, generation) VALUES (10, 101, 's', ?)`, f.generation(100))
	if f.int(`SELECT generation FROM cli_sessions WHERE account_id = 101`) != f.generation(100) {
		t.Fatal("a session written with a generation of its own was given the account's")
	}
	f.exec(`INSERT INTO cli_sessions (conversation_id, account_id, session_id) VALUES (10, 100, 's')`)
	if f.int(`SELECT generation FROM cli_sessions WHERE account_id = 100`) != f.generation(100) {
		t.Fatal("a session written without a generation did not take the account's")
	}
	f.refuse("NOT NULL", `INSERT INTO cli_sessions (conversation_id, account_id, session_id, generation) VALUES (11, 100, 's', NULL)`)
}

func TestAComputerRowDeletedTakesItsAccountsNeverTurnsThemIntoServerAccounts(t *testing.T) {
	f := newNodeFixture(t)
	f.exec(`INSERT INTO cli_sessions (conversation_id, account_id, session_id) VALUES (10, 100, 's')`)
	f.exec(`INSERT INTO cli_switch_queue (user_id, position, account_id) VALUES (1, 1, 100)`)
	f.mustInsert(f.turn("t1", 1, 1, 1, 10, 100, "claude"))
	f.exec(`DELETE FROM nodes WHERE id = 1`)
	if got := f.int(`SELECT count(*) FROM cli_accounts WHERE id = 100`); got != 0 {
		t.Fatal("the account survived its computer, which would make it a server account")
	}
	if got := f.int(`SELECT count(*) FROM cli_accounts WHERE node_id IS NULL`); got != 0 {
		t.Fatalf("%d accounts are on the server after a computer was deleted", got)
	}
	if got := f.int(`SELECT count(*) FROM cli_sessions WHERE account_id = 100`) + f.int(`SELECT count(*) FROM cli_switch_queue`) + f.int(`SELECT count(*) FROM node_turns`); got != 0 {
		t.Fatalf("%d rows of the deleted computer are left", got)
	}
	f.exec(`UPDATE nodes SET removed_at = 9 WHERE id = 3`)
	if got := f.int(`SELECT count(*) FROM cli_accounts WHERE id = 101`); got != 1 {
		t.Fatal("marking a computer removed deletes its accounts in the schema; the server's revoke does that explicitly")
	}
}

func TestNodeTurnIsAdmittedOnlyWhileTheOwnerMayRunItOnTheirComputer(t *testing.T) {
	const admit = "a turn needs a live computer"
	cases := []struct {
		name string
		want string
		prep string
		mut  func(*turnRow)
	}{
		{name: "another person's conversation", mut: func(r *turnRow) { r.conv = 11 }},
		{name: "another person as the owner", want: "a turn", mut: func(r *turnRow) { r.user = 2 }},
		{name: "a workspace the conversation isn't in", mut: func(r *turnRow) { r.ws = 2 }},
		{name: "a workspace the computer isn't granted", prep: `DELETE FROM node_workspaces WHERE node_id = 1 AND workspace_id = 2`, mut: func(r *turnRow) { r.conv, r.ws = 12, 2 }},
		{name: "an unconfirmed computer", prep: `UPDATE nodes SET confirmed_at = NULL WHERE id = 1`},
		{name: "a removed computer", prep: `UPDATE nodes SET removed_at = 5 WHERE id = 1`},
		{name: "a computer of another identity", prep: `UPDATE nodes SET identity = 'someone-else' WHERE id = 1`},
		{name: "a computer whose identity is another person's", prep: `UPDATE nodes SET identity = (SELECT cli_identity FROM users WHERE id = 2) WHERE id = 1`},
		{name: "a disabled owner", prep: `UPDATE users SET disabled_at = 'now' WHERE id = 1`},
		{name: "an owner being deleted", prep: `INSERT INTO account_deletions (user_id, requested_at, purge_at) VALUES (1, 'now', 'later')`},
		{name: "an archived conversation", prep: `UPDATE conversations SET archived_at = 'now' WHERE id = 10`},
		{name: "a membership that ended", prep: `DELETE FROM memberships WHERE workspace_id = 1 AND user_id = 1`},
		{name: "a conversation that isn't there", mut: func(r *turnRow) { r.conv = 999 }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newNodeFixture(t)
			if c.prep != "" {
				f.exec(c.prep)
			}
			r := f.turn("t1", 1, 1, 1, 10, 100, "claude")
			if c.mut != nil {
				c.mut(&r)
			}
			want := c.want
			if want == "" {
				want = admit
			}
			f.mustRefuse(want, r)
		})
	}
	f := newNodeFixture(t)
	f.exec(`INSERT INTO account_deletions (user_id, requested_at, purge_at) VALUES (2, 'now', 'later')`)
	f.mustInsert(f.turn("ok", 1, 1, 1, 10, 100, "claude"))
}

func TestNodeTurnRunsOnlyOnThePlacementItWasPinnedTo(t *testing.T) {
	const pin = "pinned"
	f := newNodeFixture(t)
	r := f.turn("t1", 1, 1, 1, 10, 100, "claude")
	stale := r
	stale.gen--
	f.mustRefuse(pin, stale)
	other := r
	other.account, other.gen, other.cli = 101, f.generation(101), "codex"
	f.mustRefuse(pin, other)
	cli := r
	cli.cli = "codex"
	f.mustRefuse(pin, cli)
	slot := r
	slot.slot = 2
	f.mustRefuse(pin, slot)
	missing := r
	missing.account = 4242
	f.mustRefuse(pin, missing)
	foreignUser := f.turn("t2", 2, 2, 1, 11, 102, "claude")
	foreignUser.account, foreignUser.gen = 100, f.generation(100)
	f.mustRefuse(pin, foreignUser)

	f.exec(`UPDATE cli_accounts SET node_id = NULL WHERE id = 100`)
	f.mustRefuse(pin, r)
	f.exec(`UPDATE cli_accounts SET node_id = 1 WHERE id = 100`)
	f.mustRefuse(pin, r)
	r.gen = f.generation(100)
	f.mustInsert(r)

	g := newNodeFixture(t)
	g.exec(`DELETE FROM node_workspaces WHERE node_id = 1`)
	g.exec(`UPDATE nodes SET user_id = 2, identity = (SELECT cli_identity FROM users WHERE id = 2) WHERE id = 1`)
	g.exec(`INSERT INTO node_workspaces (node_id, workspace_id, user_id) VALUES (1, 1, 2)`)
	otherOwner := g.turn("t4", 1, 2, 1, 11, 100, "claude")
	g.mustRefuse(pin, otherOwner)
	accountOwnerInTheNewOwnersConversation := g.turn("t5", 1, 1, 1, 11, 100, "claude")
	g.mustRefuse("a turn needs a live computer", accountOwnerInTheNewOwnersConversation)

	f.exec(`DELETE FROM cli_accounts WHERE id = 101`)
	f.exec(`INSERT INTO cli_accounts (id, user_id, cli, slot, state, node_id) VALUES (101, 1, 'codex', 1, 'connected', 3)`)
	old := f.turn("t3", 3, 1, 1, 13, 101, "codex")
	old.gen = 101
	f.mustRefuse(pin, old)
}

func TestNodeTurnShapeAndLimits(t *testing.T) {
	f := newNodeFixture(t)
	base := func(name string) turnRow { return f.turn(name, 1, 1, 1, 10, 100, "claude") }

	for name, mut := range map[string]func(*turnRow){
		"a deadline under a minute":   func(r *turnRow) { r.deadline = r.started + 59_999 },
		"a deadline over two hours":   func(r *turnRow) { r.deadline = r.started + 7_200_001 },
		"a deadline before the start": func(r *turnRow) { r.deadline = r.started - 1 },
	} {
		r := base("d")
		mut(&r)
		t.Run(name, func(t *testing.T) { f.mustRefuse("deadline is set once", r) })
	}
	for _, d := range []int64{60_000, 7_200_000} {
		r := base(fmt.Sprintf("edge%d", d))
		r.deadline = r.started + d
		f.mustInsert(r)
		f.exec(`UPDATE node_turns SET ended_at = ?, end_kind = 'stopped' WHERE execution = ?`, turnStart, r.execution)
	}

	for want, q := range map[string]string{
		"a turn is recorded open": `INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce, ended_at, end_kind)
			VALUES ('e1', 'e1', 1, 1, 1, 10, 100, %d, 'claude', 1, 1000, 100000, '%s', 2000, 'done')`,
	} {
		f.refuse(want, fmt.Sprintf(q, f.generation(100), strings.Repeat("n", 16)))
	}
	insertWith := func(extra string) string {
		return fmt.Sprintf(`INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce, %s)`, extra)
	}
	values := fmt.Sprintf(`VALUES ('e2', 'e2', 1, 1, 1, 10, 100, %d, 'claude', 1, 1000, 100000, '%s', `, f.generation(100), strings.Repeat("n", 16))
	f.refuse("a turn is recorded open", insertWith("stop_confirmed_at")+values+`5)`)
	f.refuse("a turn is recorded open", insertWith("start_unknown")+values+`1)`)
	f.refuse("a turn is recorded open", insertWith("tools_seq")+values+`2)`)
	f.refuse("a turn is recorded open", insertWith("done_status")+values+`'ok')`)
	f.refuse("a turn is recorded open", insertWith("done_text")+values+`'late')`)

	f.refuse("CHECK", `INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce, node_boot)
		VALUES ('boot', 'boot', 1, 1, 1, 10, 100, ?, 'claude', 1, 1000, 100000, ?, ?)`, f.generation(100), strings.Repeat("n", 16), strings.Repeat("b", 65))
	short := base("short")
	short.nonce = "tiny"
	f.refuse("CHECK", `INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
		VALUES ('x', 'x', 1, 1, 1, 10, 100, ?, 'claude', 1, 1000, 100000, 'tiny')`, f.generation(100))
	f.refuse("CHECK", `INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
		VALUES ('other', 'x', 1, 1, 1, 10, 100, ?, 'claude', 1, 1000, 100000, ?)`, f.generation(100), strings.Repeat("n", 16))
	f.refuse("CHECK", `INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
		VALUES ('a~b', 'a~b', 1, 1, 1, 10, 100, ?, 'claude', 1, 1000, 100000, ?)`, f.generation(100), strings.Repeat("n", 16))
}

func TestAComputerRunsAtMostThreeTurnsAtOnce(t *testing.T) {
	f := newNodeFixture(t)
	for _, name := range []string{"t1", "t2", "t3"} {
		f.mustInsert(f.turn(name, 1, 1, 1, 10, 100, "claude"))
	}
	f.mustRefuse("at most three", f.turn("t4", 1, 1, 1, 10, 100, "claude"))
	f.mustInsert(f.turn("n1", 3, 1, 1, 13, 101, "codex"))
	f.exec(`UPDATE node_turns SET ended_at = ?, end_kind = 'done' WHERE execution = 't2'`, turnStart+1)
	f.mustInsert(f.turn("t4", 1, 1, 1, 10, 100, "claude"))
	f.mustRefuse("at most three", f.turn("t5", 1, 1, 1, 10, 100, "claude"))
}

func TestAReplacementAttemptIsAllowedOnceForALostOneWithTheOriginalDeadline(t *testing.T) {
	f := newNodeFixture(t)
	first := f.turn("c10-1", 1, 1, 1, 10, 100, "claude")
	f.mustInsert(first)
	replacement := first
	replacement.attempt, replacement.execution, replacement.nonce = 2, "c10-1~r2", strings.Repeat("r", 20)
	replacement.started = first.started + 60_000
	f.mustRefuse("deadline is set once", replacement)

	f.exec(`UPDATE node_turns SET ended_at = ?, end_kind = 'stopped' WHERE execution = ?`, first.started+1, first.execution)
	f.mustRefuse("deadline is set once", replacement)

	f2 := newNodeFixture(t)
	f2.mustInsert(first)
	f2.exec(`UPDATE node_turns SET ended_at = ?, end_kind = 'lost' WHERE execution = ?`, first.started+1, first.execution)
	later := replacement
	later.deadline = first.deadline + 60_000
	f2.mustRefuse("deadline is set once", later)
	late := replacement
	late.started = first.deadline + 1
	f2.mustRefuse("deadline is set once", late)
	otherNode := replacement
	otherNode.node, otherNode.account, otherNode.gen, otherNode.cli = 3, 101, f2.generation(101), "codex"
	f2.mustRefuse("deadline is set once", otherNode)
	otherConversation := replacement
	otherConversation.conv = 13
	f2.mustRefuse("deadline is set once", otherConversation)
	f3 := newNodeFixture(t)
	f3.mustInsert(first)
	f3.exec(`UPDATE node_turns SET ended_at = ?, end_kind = 'lost' WHERE execution = ?`, first.started+1, first.execution)
	f3.exec(`UPDATE cli_accounts SET node_id = NULL WHERE id = 100`)
	f3.exec(`UPDATE cli_accounts SET node_id = 1 WHERE id = 100`)
	movedAndBack := replacement
	movedAndBack.gen = f3.generation(100)
	f3.mustRefuse("deadline is set once", movedAndBack)
	skipped := replacement
	skipped.attempt, skipped.execution = 3, "c10-1~r3"
	f2.mustRefuse("deadline is set once", skipped)
	for _, attempt := range []int{0, -1} {
		first := replacement
		first.attempt, first.execution = attempt, fmt.Sprintf("c10-1~r%d", attempt)
		f2.mustRefuse("deadline is set once", first)
	}
	stranger := replacement
	stranger.turnID, stranger.execution = "c10-9", "c10-9~r2"
	f2.mustRefuse("deadline is set once", stranger)
	renamed := replacement
	renamed.execution = "c10-1~r9"
	f2.refuse("CHECK", `INSERT INTO node_turns (execution, turn_id, attempt, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
		VALUES (?, ?, 2, 1, 1, 1, 10, 100, ?, 'claude', 1, ?, ?, ?)`, renamed.execution, renamed.turnID, renamed.gen, renamed.started, renamed.deadline, renamed.nonce)

	f2.mustInsert(replacement)
	again := replacement
	again.nonce = strings.Repeat("s", 20)
	f2.refuse("never replaced", `INSERT INTO node_turns (execution, turn_id, attempt, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
		VALUES (?, ?, 2, 1, 1, 1, 10, 100, ?, 'claude', 1, ?, ?, ?)`, again.execution, again.turnID, again.gen, again.started, again.deadline, again.nonce)
	f2.exec(`UPDATE node_turns SET ended_at = ?, end_kind = 'lost' WHERE execution = 'c10-1~r2'`, replacement.started+1)
	third := replacement
	third.attempt, third.execution, third.nonce = 3, "c10-1~r3", strings.Repeat("t", 20)
	f2.mustRefuse("deadline is set once", third)
	if got := f2.int(`SELECT deadline_at FROM node_turns WHERE execution = 'c10-1~r2'`); got != first.deadline {
		t.Fatalf("the replacement's deadline is %d, the original's is %d", got, first.deadline)
	}
}

func TestAnExistingExecutionCanNotBeReplacedByARowWithALaterDeadline(t *testing.T) {
	f := newNodeFixture(t)
	r := f.turn("t1", 1, 1, 1, 10, 100, "claude")
	f.mustInsert(r)
	later := r
	later.deadline += 60_000
	if err := f.insert(later); err == nil {
		t.Fatal("a second row for an existing execution with a later deadline was accepted")
	}
	f.refuse("never replaced", `INSERT OR REPLACE INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
		VALUES ('t1', 't1', 1, 1, 1, 10, 100, ?, 'claude', 1, ?, ?, ?)`, f.generation(100), r.started, r.deadline+60_000, strings.Repeat("z", 20))
	if got := f.int(`SELECT deadline_at FROM node_turns WHERE execution = 't1'`); got != r.deadline {
		t.Fatalf("deadline is %d, want the original %d", got, r.deadline)
	}
}

func TestNodeTurnOnlyEnds(t *testing.T) {
	f := newNodeFixture(t)
	f.mustInsert(f.turn("t1", 1, 1, 1, 10, 100, "claude"))
	f.mustInsert(f.turn("t2", 1, 1, 1, 10, 100, "claude"))
	const fixed = "fixed once written"
	for name, set := range map[string]string{
		"execution":    `execution = 'zz'`,
		"turn":         `turn_id = 'zz'`,
		"attempt":      `attempt = 2`,
		"node":         `node_id = 3`,
		"user":         `user_id = 2`,
		"workspace":    `workspace_id = 2`,
		"conversation": `conversation_id = 13`,
		"account":      `account_id = 101`,
		"generation":   `generation = generation + 1`,
		"cli":          `cli = 'codex'`,
		"slot":         `slot = 2`,
		"boot":         `node_boot = 'other'`,
		"start":        `started_at = started_at + 1`,
		"deadline":     `deadline_at = deadline_at + 60000`,
	} {
		t.Run(name, func(t *testing.T) { f.refuse(fixed, `UPDATE node_turns SET `+set+` WHERE execution = 't1'`) })
	}
	f.refuse("CHECK", `UPDATE node_turns SET ended_at = ? , end_kind = 'done' WHERE execution = 't1'`, turnStart-1)
	f.refuse("CHECK", `UPDATE node_turns SET ended_at = ? WHERE execution = 't1'`, turnStart+1)
	f.refuse("CHECK", `UPDATE node_turns SET done_text = 'x' WHERE execution = 't1'`)
	f.refuse("CHECK", `UPDATE node_turns SET done_status = 'ok' WHERE execution = 't1'`)
	f.refuse("CHECK", `UPDATE node_turns SET end_kind = 'done' WHERE execution = 't1'`)
	f.refuse("CHECK", `UPDATE node_turns SET stop_confirmed_at = 5 WHERE execution = 't1'`)
	f.refuse("CHECK", `UPDATE node_turns SET end_kind = 'vanished', ended_at = ? WHERE execution = 't1'`, turnStart+1)
	f.refuse("CHECK", `UPDATE node_turns SET done_status = 'weird', done_text = 'x', end_kind = 'done', ended_at = ? WHERE execution = 't1'`, turnStart+1)
	f.refuse("CHECK", `UPDATE node_turns SET done_text = ?, end_kind = 'done', ended_at = ? WHERE execution = 't1'`, strings.Repeat("x", 2049), turnStart+1)

	f.exec(`UPDATE node_turns SET tools_seq = 2, tools_nonce = ? WHERE execution = 't1'`, strings.Repeat("b", 20))
	for name, set := range map[string]string{
		"the same nonce":    `tools_seq = tools_seq + 1`,
		"a skipped seq":     `tools_seq = tools_seq + 2, tools_nonce = 'cccccccccccccccccccc'`,
		"a lowered seq":     `tools_seq = 1, tools_nonce = 'cccccccccccccccccccc'`,
		"a nonce alone":     `tools_nonce = 'cccccccccccccccccccc'`,
		"a swap and an end": `tools_seq = tools_seq + 1, tools_nonce = 'cccccccccccccccccccc', ended_at = 1700000000001, end_kind = 'done'`,
	} {
		t.Run(name, func(t *testing.T) { f.refuse("token swap", `UPDATE node_turns SET `+set+` WHERE execution = 't1'`) })
	}
	f.exec(`UPDATE node_turns SET start_unknown = 1 WHERE execution = 't1'`)
	f.refuse("a lost start reply", `UPDATE node_turns SET start_unknown = 0 WHERE execution = 't1'`)

	f.exec(`UPDATE node_turns SET ended_at = ?, end_kind = 'expired', done_status = 'failed', done_text = 'late' WHERE execution = 't1'`, turnStart+5)
	for name, set := range map[string]string{
		"a second end":     `ended_at = ended_at + 1`,
		"another end kind": `end_kind = 'done'`,
		"another status":   `done_status = 'ok'`,
		"another text":     `done_text = 'other'`,
		"reopening":        `ended_at = NULL, end_kind = NULL`,
	} {
		t.Run(name, func(t *testing.T) { f.refuse("ends once", `UPDATE node_turns SET `+set+` WHERE execution = 't1'`) })
	}
	f.refuse("token swap", `UPDATE node_turns SET tools_seq = tools_seq + 1, tools_nonce = 'cccccccccccccccccccc' WHERE execution = 't1'`)
	f.exec(`UPDATE node_turns SET stop_confirmed_at = 9 WHERE execution = 't1'`)
	f.refuse("confirmed once", `UPDATE node_turns SET stop_confirmed_at = 10 WHERE execution = 't1'`)
	f.refuse("confirmed once", `UPDATE node_turns SET stop_confirmed_at = NULL WHERE execution = 't1'`)
	f.exec(`DELETE FROM node_turns WHERE execution = 't1'`)
}

type lostAccess struct {
	name  string
	do    string
	ended []string
}

func TestNodeTurnsEndInTheTransactionThatTakesAwayTheRight(t *testing.T) {
	for _, c := range []lostAccess{
		{"the computer is removed", `UPDATE nodes SET removed_at = 5 WHERE id = 1`, []string{"a", "b"}},
		{"a workspace is taken from the computer", `DELETE FROM node_workspaces WHERE node_id = 1 AND workspace_id = 2`, []string{"b"}},
		{"a membership ends", `DELETE FROM memberships WHERE workspace_id = 2 AND user_id = 1`, []string{"b"}},
		{"the owner is disabled", `UPDATE users SET disabled_at = 'now' WHERE id = 1`, []string{"a", "b", "c"}},
		{"the owner's deletion is requested", `INSERT INTO account_deletions (user_id, requested_at, purge_at) VALUES (1, 'now', 'later')`, []string{"a", "b", "c"}},
		{"another person's computer is removed", `UPDATE nodes SET removed_at = 5 WHERE id = 2`, []string{"d"}},
		{"a workspace is taken from one of two computers granted it", `DELETE FROM node_workspaces WHERE node_id = 1 AND workspace_id = 1`, []string{"a"}},
		{"another person is disabled", `UPDATE users SET disabled_at = 'now' WHERE id = 2`, []string{"d"}},
		{"another person's deletion is requested", `INSERT INTO account_deletions (user_id, requested_at, purge_at) VALUES (2, 'now', 'later')`, []string{"d"}},
		{"a conversation is archived", `UPDATE conversations SET archived_at = 'now' WHERE id = 10`, []string{"a"}},
		{"a conversation is deleted", `DELETE FROM conversations WHERE id = 12`, []string{"b"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newNodeFixture(t)
			f.mustInsert(f.turn("a", 1, 1, 1, 10, 100, "claude"))
			f.mustInsert(f.turn("b", 1, 1, 2, 12, 100, "claude"))
			f.mustInsert(f.turn("c", 3, 1, 1, 13, 101, "codex"))
			f.mustInsert(f.turn("d", 2, 2, 1, 11, 102, "claude"))
			for _, ended := range []turnRow{f.turn("e", 1, 1, 2, 12, 100, "claude"), f.turn("f", 1, 1, 1, 10, 100, "claude")} {
				f.mustInsert(ended)
				f.exec(`UPDATE node_turns SET ended_at = ?, end_kind = 'done' WHERE execution = ?`, turnStart+1, ended.execution)
			}
			f.exec(c.do)
			for _, e := range []string{"e", "f"} {
				if got := f.text(`SELECT end_kind || ':' || ended_at FROM node_turns WHERE execution = ?`, e); got != fmt.Sprintf("done:%d", turnStart+1) {
					t.Fatalf("turn %s had ended and was ended again: %q", e, got)
				}
			}
			want := map[string]bool{"a": true, "b": true, "c": true, "d": true}
			for _, e := range c.ended {
				delete(want, e)
				if got := f.text(`SELECT end_kind FROM node_turns WHERE execution = ?`, e); got != "revoked" {
					t.Fatalf("turn %s ended as %q", e, got)
				}
			}
			open := f.openTurns()
			for e := range want {
				if !open[e] {
					t.Errorf("turn %s was ended and shouldn't have been", e)
				}
			}
			for _, e := range c.ended {
				if open[e] {
					t.Errorf("turn %s is still open", e)
				}
			}
		})
	}
}

func TestEndedNodeTurnsStayEndedWhenAccessComesBack(t *testing.T) {
	f := newNodeFixture(t)
	f.mustInsert(f.turn("a", 1, 1, 1, 10, 100, "claude"))
	f.exec(`UPDATE users SET disabled_at = 'now' WHERE id = 1`)
	f.exec(`UPDATE users SET disabled_at = NULL WHERE id = 1`)
	if len(f.openTurns()) != 0 {
		t.Fatal("enabling the account again reopened a turn")
	}
	if got := f.int(`SELECT count(*) FROM node_turn_live`); got != 0 {
		t.Fatalf("%d turns are live after being ended", got)
	}
	f.refuse("ends once", `UPDATE node_turns SET ended_at = NULL, end_kind = NULL WHERE execution = 'a'`)
}

func TestNodeTurnEndedByTheDatabaseNeverEndsBeforeItStarted(t *testing.T) {
	for name, q := range map[string]string{
		"the computer is removed":      `UPDATE nodes SET removed_at = 5 WHERE id = 1`,
		"a workspace is taken":         `DELETE FROM node_workspaces WHERE node_id = 1 AND workspace_id = 2`,
		"the owner is disabled":        `UPDATE users SET disabled_at = 'now' WHERE id = 1`,
		"the owner's deletion":         `INSERT INTO account_deletions (user_id, requested_at, purge_at) VALUES (1, 'now', 'later')`,
		"the conversation is archived": `UPDATE conversations SET archived_at = 'now' WHERE id = 12`,
		"the conversation is deleted":  `DELETE FROM conversations WHERE id = 12`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newNodeFixture(t)
			r := f.turn("a", 1, 1, 2, 12, 100, "claude")
			r.started = 4_000_000_000_000
			r.deadline = r.started + 60_000
			f.mustInsert(r)
			f.exec(q)
			if got := f.int(`SELECT ended_at FROM node_turns WHERE execution = 'a'`); got < r.started {
				t.Fatalf("ended at %d, before it started at %d", got, r.started)
			}
		})
	}
}

func TestWritesThatTakeNothingAwayLeaveTurnsOpen(t *testing.T) {
	f := newNodeFixture(t)
	f.mustInsert(f.turn("a", 1, 1, 1, 10, 100, "claude"))
	for _, q := range []string{
		`UPDATE nodes SET removed_at = NULL WHERE id = 1`,
		`UPDATE users SET disabled_at = NULL WHERE id = 1`,
		`UPDATE conversations SET archived_at = NULL WHERE id = 10`,
		`UPDATE nodes SET name = 'renamed' WHERE id = 1`,
	} {
		f.exec(q)
		if !f.openTurns()["a"] {
			t.Fatalf("%s ended a turn", q)
		}
	}
}

func TestNodeTurnEndsWhenItsConversationIsArchivedAndStaysEndedWhenRestored(t *testing.T) {
	f := newNodeFixture(t)
	for _, name := range []string{"a", "b", "c"} {
		f.mustInsert(f.turn(name, 1, 1, 1, 10, 100, "claude"))
	}
	f.mustInsert(f.turn("other", 3, 1, 1, 13, 101, "codex"))
	f.exec(`UPDATE conversations SET archived_at = 'now' WHERE id = 10`)
	if got := f.text(`SELECT group_concat(execution) FROM (SELECT execution FROM node_turns WHERE end_kind = 'revoked' ORDER BY execution)`); got != "a,b,c" {
		t.Fatalf("revoked turns = %q, want a,b,c", got)
	}
	f.mustInsert(f.turn("d", 1, 1, 2, 12, 100, "claude"))
	f.exec(`UPDATE conversations SET archived_at = NULL WHERE id = 10`)
	if got := f.int(`SELECT count(*) FROM node_turns WHERE execution IN ('a', 'b', 'c') AND ended_at IS NULL`); got != 0 {
		t.Fatalf("%d turns of a restored conversation are open again", got)
	}
	if got := f.int(`SELECT count(*) FROM node_turn_live WHERE conversation_id = 10`); got != 0 {
		t.Fatalf("%d turns of a restored conversation are live", got)
	}
	if open := f.openTurns(); !open["other"] || !open["d"] || len(open) != 2 {
		t.Fatalf("open turns = %v", open)
	}
}

func TestNodeTurnLiveIsTheOpenTurnsThatAreStillAdmissible(t *testing.T) {
	f := newNodeFixture(t)
	f.mustInsert(f.turn("a", 1, 1, 1, 10, 100, "claude"))
	f.mustInsert(f.turn("c", 3, 1, 1, 13, 101, "codex"))
	if got := f.int(`SELECT count(*) FROM node_turn_live`); got != 2 {
		t.Fatalf("%d live turns, want 2", got)
	}
	f.exec(`UPDATE conversations SET archived_at = 'now' WHERE id = 10`)
	if got := f.text(`SELECT group_concat(execution) FROM node_turn_live`); got != "c" {
		t.Fatalf("live turns = %q after archiving a conversation, want c", got)
	}
	f.exec(`UPDATE nodes SET identity = 'someone-else' WHERE id = 3`)
	if got := f.int(`SELECT count(*) FROM node_turn_live`); got != 0 {
		t.Fatalf("%d live turns on a computer of another identity", got)
	}
}

func TestNodeTurnLiveIsNotForAComputerThatChangedOwner(t *testing.T) {
	owner := newNodeFixture(t)
	owner.mustInsert(owner.turn("a", 1, 1, 1, 10, 100, "claude"))
	owner.exec(`UPDATE nodes SET user_id = 2, identity = (SELECT cli_identity FROM users WHERE id = 2) WHERE id = 1`)
	if got := owner.int(`SELECT count(*) FROM node_turn_live`); got != 0 {
		t.Fatalf("%d live turns of another owner", got)
	}
}

func TestNodeTurnsGoWithTheirComputerAndOwner(t *testing.T) {
	f := newNodeFixture(t)
	f.mustInsert(f.turn("a", 1, 1, 1, 10, 100, "claude"))
	f.mustInsert(f.turn("d", 2, 2, 1, 11, 102, "claude"))
	f.exec(`DELETE FROM nodes WHERE id = 1`)
	if got := f.text(`SELECT group_concat(execution) FROM node_turns`); got != "d" {
		t.Fatalf("turns after deleting a computer = %q", got)
	}
	f.exec(`DELETE FROM cli_accounts WHERE user_id = 2`)
	f.exec(`DELETE FROM nodes WHERE user_id = 2`)
	if got := f.int(`SELECT count(*) FROM node_turns`); got != 0 {
		t.Fatalf("%d turns left", got)
	}
}

var turnColumns = []string{
	"execution", "turn_id", "attempt", "node_id", "user_id", "workspace_id", "conversation_id", "account_id",
	"generation", "cli", "slot", "node_boot", "started_at", "deadline_at", "start_unknown", "tools_nonce", "tools_seq",
}

func (f *nodeFixture) insertWith(r turnRow, over map[string]any) error {
	values := map[string]any{
		"execution": r.execution, "turn_id": r.turnID, "attempt": r.attempt, "node_id": r.node, "user_id": r.user,
		"workspace_id": r.ws, "conversation_id": r.conv, "account_id": r.account, "generation": r.gen, "cli": r.cli,
		"slot": r.slot, "node_boot": "", "started_at": r.started, "deadline_at": r.deadline, "start_unknown": 0,
		"tools_nonce": r.nonce, "tools_seq": 1,
	}
	for k, v := range over {
		values[k] = v
	}
	args := make([]any, len(turnColumns))
	for i, c := range turnColumns {
		args[i] = values[c]
	}
	_, err := f.db.ExecContext(f.ctx, `INSERT INTO node_turns (execution, turn_id, attempt, node_id, user_id, workspace_id, conversation_id, account_id,
		generation, cli, slot, node_boot, started_at, deadline_at, start_unknown, tools_nonce, tools_seq)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, args...)
	return err
}

func (f *nodeFixture) insertWithAndEnd(r turnRow, over map[string]any) {
	f.t.Helper()
	if err := f.insertWith(r, over); err != nil {
		f.t.Fatal(err)
	}
	execution := r.execution
	if v, ok := over["execution"]; ok {
		execution = v.(string)
	}
	f.exec(`UPDATE node_turns SET ended_at = ?, end_kind = 'stopped' WHERE execution = ?`, turnStart, execution)
}

func TestNodeTurnColumnsRefuseNullAndTheWrongKind(t *testing.T) {
	f := newNodeFixture(t)
	for _, col := range turnColumns {
		t.Run(col, func(t *testing.T) {
			if err := f.insertWith(f.turn("n", 1, 1, 1, 10, 100, "claude"), map[string]any{col: nil}); err == nil {
				t.Fatalf("a turn with no %s was accepted", col)
			}
		})
	}
	err := f.insertWith(f.turn("w", 1, 1, 1, 10, 100, "claude"), map[string]any{"node_boot": []byte{1}})
	if err == nil || !strings.Contains(err.Error(), "cannot store") {
		t.Fatalf("a number in a text column: %v", err)
	}
}

func TestNodeTurnTextBoundsAreInclusive(t *testing.T) {
	f := newNodeFixture(t)
	nonce := func(n int) string { return strings.Repeat("n", n) }
	base := func(id string) turnRow {
		r := f.turn(id, 1, 1, 1, 10, 100, "claude")
		r.nonce = nonce(16)
		return r
	}
	for name, id := range map[string]string{"one character": "a", "128 characters": strings.Repeat("i", 128)} {
		t.Run("turn id of "+name, func(t *testing.T) { f.insertWithAndEnd(base(id), nil) })
	}
	for name, id := range map[string]string{"no character": "", "129 characters": strings.Repeat("i", 129)} {
		t.Run("turn id of "+name, func(t *testing.T) {
			if err := f.insertWith(base(id), nil); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	for _, n := range []int{16, 128} {
		f.insertWithAndEnd(base(fmt.Sprintf("n%d", n)), map[string]any{"tools_nonce": nonce(n)})
	}
	for _, n := range []int{15, 129} {
		if err := f.insertWith(base(fmt.Sprintf("n%d", n)), map[string]any{"tools_nonce": nonce(n)}); err == nil {
			t.Fatalf("a nonce of %d characters was accepted", n)
		}
	}
	f.insertWithAndEnd(base("boot64"), map[string]any{"node_boot": strings.Repeat("b", 64)})
	if err := f.insertWith(base("boot65"), map[string]any{"node_boot": strings.Repeat("b", 65)}); err == nil {
		t.Fatal("a boot id of 65 characters was accepted")
	}
	f.exec(`INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
		VALUES ('text', 'text', 1, 1, 1, 10, 100, ?, 'claude', 1, ?, ?, ?)`, f.generation(100), turnStart, turnDeadline, nonce(16))
	f.exec(`UPDATE node_turns SET done_text = ?, done_status = 'ok', end_kind = 'done', ended_at = ? WHERE execution = 'text'`, strings.Repeat("x", 2048), turnStart)
}

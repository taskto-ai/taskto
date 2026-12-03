package nodes

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func mustExec(t *testing.T, d *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := d.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func confirmed(t *testing.T, s *Service, user int64, workspaces ...int64) Pending {
	t.Helper()
	p, err := s.Create(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.Redeem(t.Context(), p.Code, Metadata{Name: "computer"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Confirm(t.Context(), user, n.ID, workspaces); err != nil {
		t.Fatal(err)
	}
	return n
}

func grants(t *testing.T, d *sql.DB, node int64) []int64 {
	t.Helper()
	rows, err := d.Query(`SELECT workspace_id FROM node_workspaces WHERE node_id=? ORDER BY workspace_id`, node)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var ws int64
		if err := rows.Scan(&ws); err != nil {
			t.Fatal(err)
		}
		out = append(out, ws)
	}
	return out
}

func changes(t *testing.T, d *sql.DB) []string {
	t.Helper()
	rows, err := d.Query(`SELECT workspace_id || ':' || json_extract(details,'$.allowed') FROM audit_events WHERE action='node_workspaces_changed' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func extraWorkspaces(t *testing.T, d *sql.DB) {
	t.Helper()
	mustExec(t, d, `INSERT INTO workspaces(id,name) VALUES(4,'d')`)
	mustExec(t, d, `INSERT INTO memberships(workspace_id,user_id,role) VALUES(4,2,'member'),(2,1,'member'),(1,2,'member')`)
}

func TestSetWorkspacesAuditsEachChangeOnce(t *testing.T) {
	s, d := setup(t)
	extraWorkspaces(t, d)
	n := confirmed(t, s, 1, 1)
	base := len(changes(t, d))
	if err := s.SetWorkspaces(t.Context(), 1, n.ID, []int64{3, 2}); err != nil {
		t.Fatal(err)
	}
	if got := grants(t, d, n.ID); !slices.Equal(got, []int64{2, 3}) {
		t.Fatalf("grants %v", got)
	}
	if got := changes(t, d)[base:]; !slices.Equal(got, []string{"1:0", "2:1", "3:1"}) {
		t.Fatalf("audit %v", got)
	}
	base = len(changes(t, d))
	if err := s.SetWorkspaces(t.Context(), 1, n.ID, []int64{2, 3}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWorkspaces(t.Context(), 1, n.ID, []int64{3, 2}); err != nil {
		t.Fatal(err)
	}
	if len(changes(t, d)) != base {
		t.Fatalf("a reordered no-op was audited: %v", changes(t, d)[base:])
	}
	if err := s.SetWorkspaces(t.Context(), 1, n.ID, []int64{}); err != nil {
		t.Fatal(err)
	}
	if got := grants(t, d, n.ID); len(got) != 0 {
		t.Fatalf("grants %v", got)
	}
	if got := changes(t, d)[base:]; !slices.Equal(got, []string{"2:0", "3:0"}) {
		t.Fatalf("audit %v", got)
	}
}

func TestSetWorkspacesRefusalsChangeNothing(t *testing.T) {
	s, d := setup(t)
	extraWorkspaces(t, d)
	mine := confirmed(t, s, 1, 1, 3)
	theirs := confirmed(t, s, 2, 2)
	pending := func() Pending {
		p, err := s.Create(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		n, err := s.Redeem(t.Context(), p.Code, Metadata{Name: "p"})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}()
	removed := confirmed(t, s, 1, 1)
	if err := s.Revoke(t.Context(), 1, removed.ID); err != nil {
		t.Fatal(err)
	}
	base := len(changes(t, d))
	for name, c := range map[string]struct {
		user, node int64
		ws         []int64
	}{
		"duplicate":                {1, mine.ID, []int64{1, 1}},
		"zero":                     {1, mine.ID, []int64{0}},
		"another person's node":    {2, mine.ID, []int64{1}},
		"another person's own":     {1, theirs.ID, []int64{1}},
		"not a member":             {1, mine.ID, []int64{1, 3, 4}},
		"a change then not member": {1, mine.ID, []int64{3, 4}},
		"pending":                  {1, pending.ID, []int64{1}},
		"removed":                  {1, removed.ID, []int64{1}},
		"unknown":                  {1, 9999, []int64{1}},
	} {
		if err := s.SetWorkspaces(t.Context(), c.user, c.node, c.ws); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := grants(t, d, mine.ID); !slices.Equal(got, []int64{1, 3}) {
		t.Fatalf("grants %v", got)
	}
	if got := grants(t, d, theirs.ID); !slices.Equal(got, []int64{2}) {
		t.Fatalf("their grants %v", got)
	}
	if len(grants(t, d, pending.ID))+len(grants(t, d, removed.ID)) != 0 {
		t.Fatal("a refused node was granted")
	}
	if len(changes(t, d)) != base {
		t.Fatalf("a refused request was audited: %v", changes(t, d)[base:])
	}
}

func TestAGrantCannotBelongToAnotherPersonThanTheNodesOwner(t *testing.T) {
	s, d := setup(t)
	extraWorkspaces(t, d)
	n := confirmed(t, s, 1)
	_, err := d.Exec(`INSERT INTO node_workspaces(node_id,workspace_id,user_id) VALUES(?,4,2)`, n.ID)
	if err == nil {
		t.Fatal("another member's membership was accepted for this node")
	}
	mustExec(t, d, `INSERT INTO node_workspaces(node_id,workspace_id,user_id) VALUES(?,1,1)`, n.ID)
	if _, err = d.Exec(`UPDATE node_workspaces SET user_id=2, workspace_id=4 WHERE node_id=?`, n.ID); err == nil {
		t.Fatal("a grant was moved to another member")
	}
}

func TestSetWorkspacesRollsBackWhenAnAuditWriteFails(t *testing.T) {
	s, d := setup(t)
	extraWorkspaces(t, d)
	n := confirmed(t, s, 1, 1)
	base := len(changes(t, d))
	mustExec(t, d, `CREATE TRIGGER fail_audit BEFORE INSERT ON audit_events WHEN NEW.workspace_id=3 BEGIN SELECT RAISE(ABORT,'refused'); END`)
	if err := s.SetWorkspaces(t.Context(), 1, n.ID, []int64{3}); err == nil || errors.Is(err, ErrRefused) {
		t.Fatalf("want the audit failure, got %v", err)
	}
	if got := grants(t, d, n.ID); !slices.Equal(got, []int64{1}) || len(changes(t, d)) != base {
		t.Fatalf("a partial change stayed: %v %v", got, changes(t, d)[base:])
	}
}

func raceWith(t *testing.T, d *sql.DB, run func(context.Context) error, compete func(*sql.Tx)) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d.SetMaxOpenConns(1)
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	waits := d.Stats().WaitCount
	result := make(chan error, 1)
	go func() { result <- run(ctx) }()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for d.Stats().WaitCount == waits {
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("the request did not wait for the write transaction")
		}
	}
	compete(tx)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return <-result
}

func TestSetWorkspacesChecksAgainAfterWaitingForTheWriteTransaction(t *testing.T) {
	deletion := `INSERT INTO account_deletions(user_id,requested_at,purge_at) VALUES(1,'2026-01-01T00:00:00Z','2026-02-01T00:00:00Z')`
	for name, q := range map[string]string{
		"node removed":            `UPDATE nodes SET removed_at=1 WHERE user_id=1`,
		"owner disabled":          `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`,
		"deletion requested":      deletion,
		"identity changed":        `UPDATE nodes SET identity='stale' WHERE user_id=1`,
		"membership removed":      `DELETE FROM memberships WHERE workspace_id=3 AND user_id=1`,
		"membership of the added": `DELETE FROM memberships WHERE workspace_id=2 AND user_id=1`,
	} {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			extraWorkspaces(t, d)
			n := confirmed(t, s, 1, 1, 3)
			base := len(changes(t, d))
			err := raceWith(t, d, func(ctx context.Context) error {
				return s.SetWorkspaces(ctx, 1, n.ID, []int64{1, 2, 3})
			}, func(tx *sql.Tx) {
				if _, err := tx.Exec(q); err != nil {
					t.Fatal(err)
				}
			})
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("want a refusal, got %v", err)
			}
			want := []int64{1, 3}
			if strings.HasPrefix(name, "membership removed") {
				want = []int64{1}
			}
			if got := grants(t, d, n.ID); !slices.Equal(got, want) {
				t.Fatalf("grants %v, want %v", got, want)
			}
			if len(changes(t, d)) != base {
				t.Fatalf("audited: %v", changes(t, d)[base:])
			}
		})
	}
}

func TestACredentialOfAnotherIdentityAndItsGrantsAreRefused(t *testing.T) {
	s, d := setup(t)
	n := confirmed(t, s, 1, 1)
	mustExec(t, d, `UPDATE nodes SET identity='stale' WHERE id=?`, n.ID)
	if _, _, err := s.Authenticate(t.Context(), n.Credential); !errors.Is(err, ErrRefused) {
		t.Fatalf("credential: %v", err)
	}
	if err := s.SetWorkspaces(t.Context(), 1, n.ID, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("grants: %v", err)
	}
}

func TestNodeIDsAreNotGivenAgainAfterThePendingRowIsDeleted(t *testing.T) {
	s, d := setup(t)
	p, err := s.Create(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.Redeem(t.Context(), p.Code, Metadata{Name: "old"})
	if err != nil {
		t.Fatal(err)
	}
	later := p.ExpiresAt.Add(time.Hour)
	s.now = func() time.Time { return later }
	if err = s.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	var left int
	if err = d.QueryRow(`SELECT count(*) FROM nodes`).Scan(&left); err != nil || left != 0 {
		t.Fatal("the pending node was not deleted", left, err)
	}
	fresh := confirmed(t, s, 1, 1)
	if fresh.ID == old.ID {
		t.Fatalf("node id %d was given again", old.ID)
	}
	if err = s.SetWorkspaces(t.Context(), 1, old.ID, []int64{1}); !errors.Is(err, ErrRefused) {
		t.Fatalf("old id: %v", err)
	}
	if err = s.SetWorkspaces(t.Context(), 1, fresh.ID, []int64{3}); err != nil {
		t.Fatal(err)
	}
}

func TestRedeemRefusalsAreIndistinguishableAndMakeNothing(t *testing.T) {
	cases := map[string]func(t *testing.T, s *Service, d *sql.DB, code string){
		"unknown while a live one exists": func(t *testing.T, s *Service, d *sql.DB, code string) {},
		"used": func(t *testing.T, s *Service, d *sql.DB, code string) {
			if _, err := s.Redeem(t.Context(), code, Metadata{Name: "first"}); err != nil {
				t.Fatal(err)
			}
		},
		"expired": func(t *testing.T, s *Service, d *sql.DB, code string) {
			s.now = func() time.Time { return time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC) }
		},
		"disabled owner": func(t *testing.T, s *Service, d *sql.DB, code string) {
			mustExec(t, d, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
		},
		"deletion pending": func(t *testing.T, s *Service, d *sql.DB, code string) {
			mustExec(t, d, `INSERT INTO account_deletions(user_id,requested_at,purge_at) VALUES(1,'2026-01-01T00:00:00Z','2026-02-01T00:00:00Z')`)
		},
		"changed identity": func(t *testing.T, s *Service, d *sql.DB, code string) {
			mustExec(t, d, `UPDATE node_pairings SET identity='stale'`)
		},
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			p, err := s.Create(t.Context(), 1)
			if err != nil {
				t.Fatal(err)
			}
			attempt := p.Code
			if name == "unknown while a live one exists" {
				attempt = strings.Repeat("AAAA-", 7) + "AAAA"
			}
			prepare(t, s, d, p.Code)
			var before int
			if err = d.QueryRow(`SELECT count(*) FROM nodes`).Scan(&before); err != nil {
				t.Fatal(err)
			}
			got, err := s.Redeem(t.Context(), attempt, Metadata{Name: "x"})
			if !errors.Is(err, ErrRefused) || got != (Pending{}) {
				t.Fatalf("%+v %v", got, err)
			}
			var after int
			if err = d.QueryRow(`SELECT count(*) FROM nodes`).Scan(&after); err != nil || after != before {
				t.Fatalf("a refusal made a node: %d -> %d", before, after)
			}
		})
	}
}

func TestAFailedNodeInsertLeavesTheCodeUsable(t *testing.T) {
	s, d := setup(t)
	p, err := s.Create(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, d, `CREATE TRIGGER fail_node BEFORE INSERT ON nodes BEGIN SELECT RAISE(ABORT,'refused'); END`)
	if _, err = s.Redeem(t.Context(), p.Code, Metadata{Name: "x"}); err == nil || errors.Is(err, ErrRefused) {
		t.Fatalf("want the insert failure, got %v", err)
	}
	mustExec(t, d, `DROP TRIGGER fail_node`)
	if _, err = s.Redeem(t.Context(), p.Code, Metadata{Name: "x"}); err != nil {
		t.Fatalf("the code was spent by a failed redemption: %v", err)
	}
}

func TestTheCodeCannotBeCopiedIntoTheNodesName(t *testing.T) {
	s, _ := setup(t)
	p, err := s.Create(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"my " + p.Code, strings.ToLower(p.Code)} {
		for field, m := range map[string]Metadata{
			"name":    {Name: value},
			"os":      {Name: "laptop", OS: value},
			"version": {Name: "laptop", Version: value},
		} {
			if _, err = s.Redeem(t.Context(), p.Code, m); !errors.Is(err, ErrRefused) {
				t.Fatalf("%s %q: %v", field, value, err)
			}
		}
	}
	if _, err = s.Redeem(t.Context(), p.Code, Metadata{Name: "laptop"}); err != nil {
		t.Fatalf("the refused attempts spent the code: %v", err)
	}
}

func TestStoredHashesAreTheKeysMACs(t *testing.T) {
	s, d := setup(t)
	p, err := s.Create(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	var stored []byte
	if err = d.QueryRow(`SELECT code_hash FROM node_pairings`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(s.key.MAC("node pairing code v1", []byte(p.Code))) {
		t.Fatal("the code is not stored as the key's MAC")
	}
	n, err := s.Redeem(t.Context(), p.Code, Metadata{Name: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.QueryRow(`SELECT credential_hash FROM nodes WHERE id=?`, n.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(s.key.MAC("node credential v1", []byte(n.Credential))) {
		t.Fatal("the credential is not stored as the key's MAC")
	}
}

func TestAnotherPersonCannotChangeANodeWhoseIdentityMatchesTheirs(t *testing.T) {
	s, d := setup(t)
	extraWorkspaces(t, d)
	n := confirmed(t, s, 1, 1, 3)
	mustExec(t, d, `UPDATE nodes SET identity=(SELECT cli_identity FROM users WHERE id=2) WHERE id=?`, n.ID)
	base := len(changes(t, d))
	for _, ws := range [][]int64{{}, {1}, {4}, {1, 3}} {
		if err := s.SetWorkspaces(t.Context(), 2, n.ID, ws); !errors.Is(err, ErrRefused) {
			t.Errorf("%v: %v", ws, err)
		}
	}
	if got := grants(t, d, n.ID); !slices.Equal(got, []int64{1, 3}) {
		t.Fatalf("grants %v", got)
	}
	if len(changes(t, d)) != base {
		t.Fatalf("a refused request was audited: %v", changes(t, d)[base:])
	}
}

func TestNoPairingCodeCanBeStoredInTheNodesMetadata(t *testing.T) {
	s, _ := setup(t)
	first, err := s.Create(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Create(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	for field, m := range map[string]Metadata{
		"name":    {Name: "x " + second.Code},
		"os":      {Name: "laptop", OS: second.Code},
		"version": {Name: "laptop", Version: strings.ToLower(second.Code)},
	} {
		if _, err = s.Redeem(t.Context(), first.Code, m); !errors.Is(err, ErrRefused) {
			t.Fatalf("%s: %v", field, err)
		}
	}
	if _, err = s.Redeem(t.Context(), first.Code, Metadata{Name: "laptop", OS: "linux", Version: "1.2.0"}); err != nil {
		t.Fatalf("the refused attempts spent the code: %v", err)
	}
}

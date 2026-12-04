package nodes

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"testing"

	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/browser"
)

func choose(t *testing.T, s *Service, user, node int64) error {
	t.Helper()
	return s.write(context.Background(), func(tx *sql.Tx) error {
		return s.ChooseBrowserComputer(context.Background(), tx, user, node)
	})
}

func locationRows(t *testing.T, d *sql.DB) int {
	t.Helper()
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM browser_locations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func locationEvents(t *testing.T, d *sql.DB) int {
	t.Helper()
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM audit_events WHERE action='browser_location_changed'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestBrowserLocationTriggersRefuseAForeignNode(t *testing.T) {
	s, d := setup(t)
	mine := confirmed(t, s, 1, 1).ID
	theirs := confirmed(t, s, 2, 2).ID
	pending, err := s.Redeem(context.Background(), mustCode(t, s, 1), Metadata{Name: "pending"})
	if err != nil {
		t.Fatal(err)
	}
	removed := confirmed(t, s, 1, 1).ID
	mustExec(t, d, `UPDATE nodes SET removed_at=1 WHERE id=?`, removed)
	t.Run("insert", func(t *testing.T) {
		for name, c := range map[string][2]int64{"another person's node": {1, theirs}, "someone else's row": {2, mine}, "a pending node": {1, pending.ID}, "a removed node": {1, removed}} {
			if _, err := d.Exec(`INSERT INTO browser_locations(user_id,node_id,set_at) VALUES(?,?,1)`, c[0], c[1]); err == nil {
				t.Errorf("%s: the row was written", name)
			}
		}
		if locationRows(t, d) != 0 {
			t.Fatal("a refused insert left a row")
		}
	})
	t.Run("update", func(t *testing.T) {
		mustExec(t, d, `INSERT INTO browser_locations(user_id,node_id,set_at) VALUES(1,?,1)`, mine)
		for name, q := range map[string]string{
			"another person's node": `UPDATE browser_locations SET node_id=` + strconv.FormatInt(theirs, 10) + ` WHERE user_id=1`,
			"a removed node":        `UPDATE browser_locations SET node_id=` + strconv.FormatInt(removed, 10) + ` WHERE user_id=1`,
			"another person":        `UPDATE browser_locations SET user_id=2 WHERE user_id=1`,
		} {
			if _, err := d.Exec(q); err == nil {
				t.Errorf("%s: the row was changed", name)
			}
		}
		var node int64
		if err := d.QueryRow(`SELECT node_id FROM browser_locations WHERE user_id=1`).Scan(&node); err != nil || node != mine {
			t.Fatalf("the row is %d, %v", node, err)
		}
	})
}

func mustCode(t *testing.T, s *Service, user int64) string {
	t.Helper()
	p, err := s.Create(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	return p.Code
}

func TestChoiceSurvivesRemovalOfTheNode(t *testing.T) {
	s, d := setup(t)
	ctx := context.Background()
	n := confirmed(t, s, 1, 1, 3).ID
	if err := choose(t, s, 1, n); err != nil {
		t.Fatal(err)
	}
	if err := s.Revoke(ctx, 1, n); err != nil {
		t.Fatal(err)
	}
	if err := s.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	if locationRows(t, d) != 1 {
		t.Fatal("removing the computer removed the choice")
	}
	loc, err := s.BrowserLocation(ctx, 1)
	if err != nil || loc.Kind != browser.OnComputer || loc.NodeID != n || !loc.Gone || loc.Online {
		t.Fatalf("location %+v, %v", loc, err)
	}
	if _, found, err := s.BrowserNode(ctx, 1, 0); !found || !errors.Is(err, errNodeGone) {
		t.Fatalf("selection: %v %v", found, err)
	}
}

func TestBrowserNodeChecks(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name      string
		change    string
		workspace int64
		want      error
	}{
		{"served", ``, 1, nil},
		{"no conversation", ``, 0, nil},
		{"a workspace it does not serve", ``, 2, errWorkspaceNotKept},
		{"a disabled person", `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`, 1, errNodeNotFound},
		{"a deletion pending", `INSERT INTO account_deletions(user_id,requested_at,purge_at) VALUES(1,'2026-01-01T00:00:00Z','2026-02-01T00:00:00Z')`, 1, errNodeNotFound},
		{"another identity", `UPDATE nodes SET identity='another'`, 1, errNodeGone},
		{"a removed node", `UPDATE nodes SET removed_at=1`, 1, errNodeGone},
		{"no workspace left", `DELETE FROM node_workspaces`, 1, errWorkspaceNotKept},
		{"no workspace left and no conversation", `DELETE FROM node_workspaces`, 0, errWorkspaceNotKept},
		{"the workspace left", `DELETE FROM node_workspaces WHERE workspace_id=1`, 1, errWorkspaceNotKept},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, d := setup(t)
			n := confirmed(t, s, 1, 1, 3).ID
			if err := choose(t, s, 1, n); err != nil {
				t.Fatal(err)
			}
			if c.change != "" {
				mustExec(t, d, c.change)
			}
			got, found, err := s.BrowserNode(ctx, 1, c.workspace)
			if !found || !errors.Is(err, c.want) && (c.want != nil || err != nil) {
				t.Fatalf("found %v, err %v, want %v", found, err, c.want)
			}
			if c.want == nil && (got.ID != n || got.Online || len(got.Workspaces) != 2) {
				t.Fatalf("computer %+v", got)
			}
		})
	}
	t.Run("no choice is this server", func(t *testing.T) {
		s, _ := setup(t)
		confirmed(t, s, 1, 1)
		if _, found, err := s.BrowserNode(ctx, 1, 1); found || err != nil {
			t.Fatalf("found %v, %v", found, err)
		}
	})
	t.Run("another person's choice is not mine", func(t *testing.T) {
		s, _ := setup(t)
		n := confirmed(t, s, 1, 1).ID
		if err := choose(t, s, 1, n); err != nil {
			t.Fatal(err)
		}
		if _, found, err := s.BrowserNode(ctx, 2, 2); found || err != nil {
			t.Fatalf("found %v, %v", found, err)
		}
		if loc, err := s.BrowserLocation(ctx, 2); err != nil || loc.Kind != browser.OnServer {
			t.Fatalf("location %+v, %v", loc, err)
		}
	})
}

func TestUnjoinedOrClosingTunnelIsOffline(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	n := confirmed(t, s, 1, 1).ID
	if err := choose(t, s, 1, n); err != nil {
		t.Fatal(err)
	}
	online := func() bool {
		t.Helper()
		c, found, err := s.BrowserNode(ctx, 1, 1)
		loc, lerr := s.BrowserLocation(ctx, 1)
		if !found || err != nil || lerr != nil || c.Online != loc.Online {
			t.Fatalf("%+v %v %v %v", c, found, err, lerr)
		}
		return c.Online
	}
	if online() {
		t.Fatal("online with no tunnel")
	}
	e, _, err := s.reg.Reserve(n, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if online() {
		t.Fatal("an unjoined reservation is online")
	}
	if !e.Join(&tunnelCloser{}) || !e.SetClient(&http.ClientConn{}) {
		t.Fatal("could not join")
	}
	if !online() {
		t.Fatal("a joined tunnel is offline")
	}
	e.registry.mu.Lock()
	e.closing = true
	e.registry.mu.Unlock()
	if online() {
		t.Fatal("a closing tunnel is online")
	}
}

func TestAnotherPersonsTunnelIsNeverMine(t *testing.T) {
	s, _ := setup(t)
	n := confirmed(t, s, 1, 1).ID
	if err := choose(t, s, 1, n); err != nil {
		t.Fatal(err)
	}
	e, _, err := s.reg.Reserve(n, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Join(&tunnelCloser{}) || !e.SetClient(&http.ClientConn{}) {
		t.Fatal("could not join")
	}
	if c, _, err := s.BrowserNode(context.Background(), 1, 1); err != nil || c.Online {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestChooseRechecksInsideTheTransaction(t *testing.T) {
	s, d := setup(t)
	mine := confirmed(t, s, 1, 1).ID
	theirs := confirmed(t, s, 2, 2).ID
	bare := confirmed(t, s, 1).ID
	gone := confirmed(t, s, 1, 1).ID
	if err := s.Revoke(context.Background(), 1, gone); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]int64{"another person's node": {1, theirs}, "a node with no workspace": {1, bare}, "a removed node": {1, gone}, "a missing node": {1, 999}, "someone else's choice": {2, mine}} {
		if err := choose(t, s, c[0], c[1]); !errors.Is(err, errNodeNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	other := confirmed(t, s, 1, 1).ID
	mustExec(t, d, `UPDATE nodes SET identity='another' WHERE id=?`, other)
	if err := choose(t, s, 1, other); !errors.Is(err, errNodeNotFound) {
		t.Errorf("a node of another identity: %v", err)
	}
	mustExec(t, d, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
	if err := choose(t, s, 1, mine); !errors.Is(err, errNodeNotFound) {
		t.Errorf("a disabled person: %v", err)
	}
	mustExec(t, d, `UPDATE users SET disabled_at=NULL WHERE id=1`)
	mustExec(t, d, `INSERT INTO account_deletions(user_id,requested_at,purge_at) VALUES(1,'2026-01-01T00:00:00Z','2026-02-01T00:00:00Z')`)
	if err := choose(t, s, 1, mine); !errors.Is(err, errNodeNotFound) {
		t.Errorf("a deletion pending: %v", err)
	}
	if locationRows(t, d) != 0 || locationEvents(t, d) != 0 {
		t.Fatal("a refused choice left a row or an event")
	}
}

func TestAuditFailureRollsTheChoiceBack(t *testing.T) {
	s, d := setup(t)
	n := confirmed(t, s, 1, 1).ID
	mustExec(t, d, `CREATE TRIGGER refuse_location_audit BEFORE INSERT ON audit_events WHEN NEW.action='browser_location_changed' BEGIN SELECT RAISE(ABORT,'no audit'); END`)
	if err := choose(t, s, 1, n); err == nil {
		t.Fatal("the choice stood without its audit row")
	}
	if locationRows(t, d) != 0 {
		t.Fatal("the choice was kept")
	}
	mustExec(t, d, `DROP TRIGGER refuse_location_audit`)
	if err := choose(t, s, 1, n); err != nil {
		t.Fatal(err)
	}
	mustExec(t, d, `CREATE TRIGGER refuse_location_audit BEFORE INSERT ON audit_events WHEN NEW.action='browser_location_changed' BEGIN SELECT RAISE(ABORT,'no audit'); END`)
	if err := s.ChooseBrowserServer(context.Background(), 1); err == nil {
		t.Fatal("the move back stood without its audit row")
	}
	if locationRows(t, d) != 1 {
		t.Fatal("the choice was dropped without its audit row")
	}
}

func TestLocationChangesAreAuditedWithTheNodeTheyConcern(t *testing.T) {
	s, d := setup(t)
	ctx := context.Background()
	a := confirmed(t, s, 1, 1).ID
	b := confirmed(t, s, 1, 3).ID
	type event struct {
		target  int64
		details string
	}
	last := func() event {
		t.Helper()
		var e event
		if err := d.QueryRow(`SELECT target_id,details FROM audit_events WHERE action='browser_location_changed' AND target_type='node' ORDER BY id DESC LIMIT 1`).Scan(&e.target, &e.details); err != nil {
			t.Fatal(err)
		}
		return e
	}
	if err := choose(t, s, 1, a); err != nil {
		t.Fatal(err)
	}
	if got := last(); got.target != a || got.details != `{"on_computer":true}` {
		t.Fatalf("to a computer: %+v", got)
	}
	if err := choose(t, s, 1, a); err != nil || locationEvents(t, d) != 1 {
		t.Fatalf("the same computer again: %v, %d events", err, locationEvents(t, d))
	}
	if err := choose(t, s, 1, b); err != nil {
		t.Fatal(err)
	}
	if got := last(); got.target != b || locationEvents(t, d) != 2 {
		t.Fatalf("to another computer: %+v", got)
	}
	if err := s.ChooseBrowserServer(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if got := last(); got.target != b || got.details != `{"on_computer":false}` || locationRows(t, d) != 0 {
		t.Fatalf("back to the server: %+v", got)
	}
	if err := s.ChooseBrowserServer(ctx, 1); err != nil || locationEvents(t, d) != 3 {
		t.Fatalf("the server again: %v, %d events", err, locationEvents(t, d))
	}
	audittest.NoSecrets(t, d, map[string]string{"a computer's name": "laptop-name-probe"})
}

func TestPairingNameWithControlCharactersIsRefused(t *testing.T) {
	s, d := setup(t)
	ctx := context.Background()
	code := mustCode(t, s, 1)
	for name, bad := range map[string]string{"a line break": "lap\ntop", "a control character": "lap\x07top", "blank": "  \t ", "a pairing code": "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH", "invalid text": "lap\xfftop"} {
		if _, err := s.Redeem(ctx, code, Metadata{Name: bad, OS: "linux", Version: "1"}); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	var nodes int
	if err := d.QueryRow(`SELECT count(*) FROM nodes`).Scan(&nodes); err != nil || nodes != 0 {
		t.Fatalf("%d nodes, %v", nodes, err)
	}
	p, err := s.Redeem(ctx, code, Metadata{Name: "  desk  ", OS: "linux", Version: "1"})
	if err != nil {
		t.Fatalf("a refused name used the code up: %v", err)
	}
	var name string
	if err := d.QueryRow(`SELECT name FROM nodes WHERE id=?`, p.ID).Scan(&name); err != nil || name != "desk" {
		t.Fatalf("name %q, %v", name, err)
	}
}

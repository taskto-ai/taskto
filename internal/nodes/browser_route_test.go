package nodes

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"testing"

	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/browser"
)

func chooseRoute(t *testing.T, s *Service, user, node int64) error {
	t.Helper()
	return s.write(context.Background(), func(tx *sql.Tx) error {
		return s.ChooseBrowserRoute(context.Background(), tx, user, node)
	})
}

func routeRows(t *testing.T, d *sql.DB) int {
	t.Helper()
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM browser_routes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func routeEvents(t *testing.T, d *sql.DB) int {
	t.Helper()
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM audit_events WHERE action='browser_route_changed'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestBrowserRouteTriggersRefuseAForeignOrUnusableNode(t *testing.T) {
	s, d := setup(t)
	mine := confirmed(t, s, 1, 1).ID
	theirs := confirmed(t, s, 2, 2).ID
	pending, err := s.Redeem(context.Background(), mustCode(t, s, 1), Metadata{Name: "pending"})
	if err != nil {
		t.Fatal(err)
	}
	removed := confirmed(t, s, 1, 1).ID
	mustExec(t, d, `UPDATE nodes SET removed_at=1 WHERE id=?`, removed)
	for name, c := range map[string][2]int64{"another person's node": {1, theirs}, "someone else's row": {2, mine}, "a pending node": {1, pending.ID}, "a removed node": {1, removed}} {
		if _, err := d.Exec(`INSERT INTO browser_routes(user_id,node_id,set_at) VALUES(?,?,1)`, c[0], c[1]); err == nil {
			t.Errorf("%s: the row was written", name)
		}
	}
	mustExec(t, d, `INSERT INTO browser_routes(user_id,node_id,set_at) VALUES(1,?,1)`, mine)
	for name, q := range map[string]string{
		"another person's node": `UPDATE browser_routes SET node_id=` + strconv.FormatInt(theirs, 10) + ` WHERE user_id=1`,
		"a removed node":        `UPDATE browser_routes SET node_id=` + strconv.FormatInt(removed, 10) + ` WHERE user_id=1`,
		"another person":        `UPDATE browser_routes SET user_id=2 WHERE user_id=1`,
	} {
		if _, err := d.Exec(q); err == nil {
			t.Errorf("%s: the row was changed", name)
		}
	}
	if routeRows(t, d) != 1 {
		t.Fatal("a refused write changed the rows")
	}
}

func TestChoosingARouteWritesOneRowAndOneEventAndRefusalsWriteNone(t *testing.T) {
	s, d := setup(t)
	a := confirmed(t, s, 1, 1).ID
	b := confirmed(t, s, 1, 1).ID
	theirs := confirmed(t, s, 2, 2).ID
	if err := chooseRoute(t, s, 1, a); err != nil {
		t.Fatal(err)
	}
	if routeRows(t, d) != 1 || routeEvents(t, d) != 1 {
		t.Fatalf("rows %d events %d", routeRows(t, d), routeEvents(t, d))
	}
	if err := chooseRoute(t, s, 1, a); err != nil || routeEvents(t, d) != 1 {
		t.Fatalf("the same computer again: %v, %d events", err, routeEvents(t, d))
	}
	if err := chooseRoute(t, s, 1, b); err != nil {
		t.Fatal(err)
	}
	var node int64
	if err := d.QueryRow(`SELECT node_id FROM browser_routes WHERE user_id=1`).Scan(&node); err != nil || node != b || routeRows(t, d) != 1 || routeEvents(t, d) != 2 {
		t.Fatalf("one routed computer per person: node %d rows %d events %d %v", node, routeRows(t, d), routeEvents(t, d), err)
	}
	for name, node := range map[string]int64{"another person's": theirs, "missing": 9999} {
		if err := chooseRoute(t, s, 1, node); !errors.Is(err, errNodeNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	mustExec(t, d, `UPDATE nodes SET removed_at=1 WHERE id=?`, a)
	if err := chooseRoute(t, s, 1, a); !errors.Is(err, errNodeNotFound) {
		t.Errorf("a removed computer: %v", err)
	}
	mustExec(t, d, `DELETE FROM node_workspaces WHERE node_id=?`, b)
	mustExec(t, d, `UPDATE browser_routes SET node_id=node_id`)
	if routeRows(t, d) != 1 || routeEvents(t, d) != 2 {
		t.Fatalf("a refusal changed rows %d or events %d", routeRows(t, d), routeEvents(t, d))
	}
	audittest.NoSecrets(t, d, map[string]string{"a probe": "audit-probe-value"})
	var details string
	if err := d.QueryRow(`SELECT details FROM audit_events WHERE action='browser_route_changed' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil || details != `{"routed":true}` {
		t.Fatalf("details %q %v", details, err)
	}
}

func TestClearingARouteRecordsItOnceAndNothingWhenThereWasNone(t *testing.T) {
	s, d := setup(t)
	ctx := context.Background()
	n := confirmed(t, s, 1, 1).ID
	if err := s.ClearBrowserRoute(ctx, 1); err != nil || routeEvents(t, d) != 0 {
		t.Fatalf("clearing nothing: %v, %d events", err, routeEvents(t, d))
	}
	if err := chooseRoute(t, s, 1, n); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearBrowserRoute(ctx, 2); err != nil || routeRows(t, d) != 1 {
		t.Fatalf("another person clearing: %v, %d rows", err, routeRows(t, d))
	}
	if err := s.ClearBrowserRoute(ctx, 1); err != nil || routeRows(t, d) != 0 || routeEvents(t, d) != 2 {
		t.Fatalf("clearing: %v, rows %d events %d", err, routeRows(t, d), routeEvents(t, d))
	}
	var details string
	if err := d.QueryRow(`SELECT details FROM audit_events WHERE action='browser_route_changed' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil || details != `{"routed":false}` {
		t.Fatalf("details %q %v", details, err)
	}
}

func TestTheRouteIsKeptWhenItsComputerCannotBeUsedAndNeverReadAsNoRoute(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]string{
		"removed":              `UPDATE nodes SET removed_at=1`,
		"another identity":     `UPDATE nodes SET identity='another'`,
		"no workspace left":    `DELETE FROM node_workspaces`,
		"a disabled person":    `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`,
		"a deletion requested": `INSERT INTO account_deletions(user_id,requested_at,purge_at) VALUES(1,'2026-01-01T00:00:00Z','2026-02-01T00:00:00Z')`,
	} {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			n := confirmed(t, s, 1, 1).ID
			if err := chooseRoute(t, s, 1, n); err != nil {
				t.Fatal(err)
			}
			if c, err := s.BrowserRoute(ctx, 1); err != nil || !c.Chosen || !c.Live || c.NodeID != n || c.Name == "" {
				t.Fatalf("before: %+v %v", c, err)
			}
			mustExec(t, d, change)
			c, err := s.BrowserRoute(ctx, 1)
			if err != nil || !c.Chosen || c.Live || c.Online || c.NodeID != n {
				t.Fatalf("after: %+v %v", c, err)
			}
			if routeRows(t, d) != 1 {
				t.Fatal("the choice was removed")
			}
		})
	}
	s, _ := setup(t)
	if c, err := s.BrowserRoute(ctx, 1); err != nil || c.Chosen {
		t.Fatalf("no row: %+v %v", c, err)
	}
	closed, err := setupClosed(t)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := closed.BrowserRoute(ctx, 1); err == nil {
		t.Fatal("a database that cannot be read was taken for no route")
	}
}

func setupClosed(t *testing.T) (*Service, error) {
	t.Helper()
	s, d := setup(t)
	if err := d.Close(); err != nil {
		return nil, err
	}
	return s, nil
}

func TestAnotherPersonsRouteIsNotMine(t *testing.T) {
	s, _ := setup(t)
	n := confirmed(t, s, 1, 1).ID
	if err := chooseRoute(t, s, 1, n); err != nil {
		t.Fatal(err)
	}
	if c, err := s.BrowserRoute(context.Background(), 2); err != nil || c.Chosen {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := s.BrowserRouteGrant(context.Background(), 2, n, 7, false); !errors.Is(err, browser.ErrRouteNodeGone) {
		t.Fatalf("a grant for another person's computer: %v", err)
	}
}

func TestAGrantComesBackAsASecretOnceAndAFingerprintAfter(t *testing.T) {
	e := newHomeEnv(t)
	n := e.node(1, 1)
	first, err := e.s.BrowserRouteGrant(t.Context(), 1, n, homeTestUID, false)
	if err != nil || len(first.Secret) != 32 {
		t.Fatalf("%+v %v", first, err)
	}
	again, err := e.s.BrowserRouteGrant(t.Context(), 1, n, homeTestUID, false)
	if err != nil || again.Secret != nil || again.Fingerprint != first.Fingerprint {
		t.Fatalf("%+v %v", again, err)
	}
	renewed, err := e.s.BrowserRouteGrant(t.Context(), 1, n, homeTestUID, true)
	if err != nil || len(renewed.Secret) != 32 || renewed.Fingerprint == first.Fingerprint {
		t.Fatalf("%+v %v", renewed, err)
	}
}

func TestAccountLossRevokesTheGrant(t *testing.T) {
	e := newHomeEnv(t)
	n1 := e.node(1, 1)
	n2 := e.node(2, 2)
	e.tunnel(1, n1)
	e.tunnel(2, n2)
	a := e.grant(1, n1)
	b := e.grant(2, n2)
	mustExec(t, e.d, `UPDATE users SET node_loss_epoch=node_loss_epoch+1 WHERE id=1`)
	e.s.EndUser(1)
	if _, ok := e.s.home.nodeOf(1); ok {
		t.Fatal("the grant of an account that ended is still live")
	}
	if _, status := e.openOrigin(a.Secret); status != int(homeStatusOff) {
		t.Fatalf("the secret still works: %d", status)
	}
	if _, status := e.openOrigin(b.Secret); status != 0 {
		t.Fatalf("another person's secret: %d", status)
	}
}

func TestAMembershipLossRevokesTheGrantOfAnOfflineComputerOnlyWhenItsRowIsGone(t *testing.T) {
	e := newHomeEnv(t)
	n1 := e.node(1, 1)
	n2 := e.node(2, 2)
	e.grant(1, n1)
	e.grant(2, n2)
	e.s.Recheck(1)
	if _, ok := e.s.home.nodeOf(1); !ok {
		t.Fatal("a membership change that left the computer usable revoked its grant")
	}
	mustExec(t, e.d, `DELETE FROM node_workspaces WHERE node_id=?`, n1)
	e.s.Recheck(1)
	if _, ok := e.s.home.nodeOf(1); ok {
		t.Fatal("the grant of a computer with no workspace left is still live")
	}
	if _, ok := e.s.home.nodeOf(2); !ok {
		t.Fatal("another person's grant was revoked")
	}
}

func TestAMembershipLossDuringAFirstGrantLeavesNoGrantBehind(t *testing.T) {
	e := newHomeEnv(t)
	n := e.node(1, 1)
	step := e.pause("home-issue-row-read")
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = e.s.BrowserRouteGrant(t.Context(), 1, n, homeTestUID, false)
	}()
	e.wait(step)
	mustExec(t, e.d, `DELETE FROM node_workspaces WHERE node_id=?`, n)
	e.s.Recheck(1)
	e.resume("home-issue-row-read", step)
	<-done
	if _, ok := e.s.home.nodeOf(1); ok {
		t.Fatal("a computer that lost its last workspace while a grant was issued holds the grant")
	}
}

func TestADatabaseThatCannotBeReadRevokesTheGrantAtMembershipLoss(t *testing.T) {
	e := newHomeEnv(t)
	n := e.node(1, 1)
	e.grant(1, n)
	e.s.home.row = func(context.Context, int64, int64) (string, lossEpochs, error) {
		return "", lossEpochs{}, errors.New("database is locked")
	}
	e.s.Recheck(1)
	if _, ok := e.s.home.nodeOf(1); ok {
		t.Fatal("a grant that could not be checked was kept")
	}
}

func TestAnotherPersonsRevokeDoesNotRefuseMyGrantAsIfMyComputerWereGone(t *testing.T) {
	e := newHomeEnv(t)
	n := e.node(1, 1)
	e.node(2, 2)
	step := e.pause("home-issue-row-read")
	type result struct {
		g   browser.RouteGrant
		err error
	}
	done := make(chan result, 1)
	go func() {
		g, err := e.s.BrowserRouteGrant(t.Context(), 1, n, homeTestUID, false)
		done <- result{g, err}
	}()
	e.wait(step)
	e.s.RevokeHome(2)
	e.resume("home-issue-row-read", step)
	r := <-done
	if r.err != nil || len(r.g.Secret) != 32 {
		t.Fatalf("a grant refused because another person's grant ended: %+v %v", r.g, r.err)
	}
}

func TestAGrantForAComputerThatWentIsGoneAndNotRetriedForever(t *testing.T) {
	e := newHomeEnv(t)
	n := e.node(1, 1)
	mustExec(t, e.d, `UPDATE nodes SET removed_at=1 WHERE id=?`, n)
	if _, err := e.s.BrowserRouteGrant(t.Context(), 1, n, homeTestUID, false); !errors.Is(err, browser.ErrRouteNodeGone) {
		t.Fatalf("%v", err)
	}
}

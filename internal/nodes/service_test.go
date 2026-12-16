package nodes

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/serverkey"
)

const testPassword = "correct horse battery"
const pairBody = `{"password":"` + testPassword + `"}`

func setup(t *testing.T) (*Service, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	d, err := db.Open(ctx, filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err = dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.New(d, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}}).HashSecret(ctx, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`INSERT INTO users(id,email,name,password_hash) VALUES(1,'a@example.com','a','` + hash + `'),(2,'b@example.com','b','` + hash + `')`, `INSERT INTO workspaces(id,name) VALUES(1,'a'),(2,'b'),(3,'c')`, `INSERT INTO memberships(workspace_id,user_id,role) VALUES(1,1,'member'),(2,2,'member'),(3,1,'member')`} {
		if _, err = d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	k, err := serverkey.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := New(d, k)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	return s, d
}
func TestLifecycle(t *testing.T) {
	ctx := context.Background()
	s, d := setup(t)
	p, err := s.Create(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.Redeem(ctx, p.Code, Metadata{Name: "computer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Redeem(ctx, p.Code, Metadata{Name: "computer"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("reuse: %v", err)
	}
	if _, _, err = s.Authenticate(ctx, n.Credential); !errors.Is(err, ErrRefused) {
		t.Fatalf("pending: %v", err)
	}
	if err = s.Confirm(ctx, 2, n.ID, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("other owner: %v", err)
	}
	if err = s.Confirm(ctx, 1, n.ID, []int64{2}); !errors.Is(err, ErrRefused) {
		t.Fatalf("other workspace: %v", err)
	}
	if err = s.Confirm(ctx, 1, n.ID, []int64{1, 3}); err != nil {
		t.Fatal(err)
	}
	if id, user, err := s.Authenticate(ctx, n.Credential); err != nil || id != n.ID || user != 1 {
		t.Fatalf("authenticate: %d %d %v", id, user, err)
	}
	var count int
	if err = d.QueryRow(`SELECT count(*) FROM node_pairings WHERE CAST(code_hash AS TEXT)=?`, p.Code).Scan(&count); err != nil || count != 0 {
		t.Fatal("code stored", err)
	}
	if err = d.QueryRow(`SELECT count(*) FROM nodes WHERE CAST(credential_hash AS TEXT)=?`, n.Credential).Scan(&count); err != nil || count != 0 {
		t.Fatal("credential stored", err)
	}
	if err = s.Revoke(ctx, 2, n.ID); !errors.Is(err, ErrRefused) {
		t.Fatalf("other revoke: %v", err)
	}
	if err = s.Revoke(ctx, 1, n.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.Authenticate(ctx, n.Credential); !errors.Is(err, ErrRefused) {
		t.Fatal("revoked credential accepted")
	}
	checkLifecycleAudit(t, ctx, d, n.ID)
	audittest.NoSecrets(t, d, map[string]string{"pairing code": p.Code, "node credential": n.Credential, "check phrase": n.Phrase})
}

func checkLifecycleAudit(t *testing.T, ctx context.Context, d *sql.DB, node int64) {
	t.Helper()
	grants := []audit.Event{
		{Action: audit.NodeWorkspacesChanged, TargetType: audit.TargetNode, Target: node, Details: audit.Details{"allowed": false}},
		{Action: audit.NodeWorkspacesChanged, TargetType: audit.TargetNode, Target: node, Details: audit.Details{"allowed": true}},
	}
	want := map[int64][]audit.Event{
		0: {
			{Action: audit.NodeRemoved, TargetType: audit.TargetNode, Target: node, Details: audit.Details{"confirmed": true}},
			{Action: audit.NodePaired, TargetType: audit.TargetNode, Target: node, Details: audit.Details{"install": "protected"}},
			{Action: audit.NodePairingCreated, TargetType: audit.TargetUser, Target: 1},
		},
		1: grants,
		3: grants,
	}
	rows, err := audit.List(ctx, d, audit.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		var workspace int64
		if row.WorkspaceID != nil {
			workspace = *row.WorkspaceID
		}
		events := want[workspace]
		if len(events) == 0 {
			t.Fatalf("unexpected audit action %s in workspace %d", row.Action, workspace)
		}
		event := events[0]
		if row.ActorID == nil || *row.ActorID != 1 || row.Action != event.Action ||
			row.TargetType != event.TargetType || row.TargetID == nil || *row.TargetID != event.Target ||
			row.TargetCreatedAt == nil || !maps.Equal(row.Details, event.Details) {
			t.Fatalf("incorrect audit actor, target or details for %s in workspace %d", event.Action, workspace)
		}
		want[workspace] = events[1:]
	}
	for workspace, missing := range want {
		if len(missing) != 0 {
			t.Fatalf("missing audit events %v for workspace %d", missing, workspace)
		}
	}
}
func TestExpiryLimitAndRace(t *testing.T) {
	ctx := context.Background()
	s, _ := setup(t)
	p, err := s.Create(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err = s.Create(ctx, 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.Create(ctx, 1); !errors.Is(err, ErrPairingLimit) {
		t.Fatal("limit", err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, e := s.Redeem(ctx, p.Code, Metadata{Name: "n"}); results <- e }()
	}
	wg.Wait()
	close(results)
	successes := 0
	for e := range results {
		if e == nil {
			successes++
		} else if !errors.Is(e, ErrRefused) {
			t.Fatal(e)
		}
	}
	if successes != 1 {
		t.Fatalf("successes %d", successes)
	}
	p, err = s.Create(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	expiredAt := p.ExpiresAt
	s.now = func() time.Time { return expiredAt }
	if _, err = s.Redeem(ctx, p.Code, Metadata{Name: "n"}); !errors.Is(err, ErrRefused) {
		t.Fatal("expired code", err)
	}
	p, err = s.Create(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.Redeem(ctx, p.Code, Metadata{Name: "n"})
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return p.ExpiresAt.Add(10 * time.Minute) }
	if err = s.Confirm(ctx, 1, n.ID, nil); !errors.Is(err, ErrRefused) {
		t.Fatal("expired pending", err)
	}
}

func TestRedeemChecksExpiryAfterWaitingForWriteTransaction(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s, d := setup(t)
	d.SetMaxOpenConns(1)
	p, err := s.Create(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	var expired atomic.Bool
	s.now = func() time.Time {
		if expired.Load() {
			return p.ExpiresAt
		}
		return p.ExpiresAt.Add(-time.Millisecond)
	}
	waitCount := d.Stats().WaitCount
	result := make(chan error, 1)
	go func() {
		_, err := s.Redeem(ctx, p.Code, Metadata{Name: "computer"})
		result <- err
	}()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for d.Stats().WaitCount == waitCount {
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("redemption did not wait for the write transaction")
		}
	}
	expired.Store(true)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrRefused) {
		t.Fatalf("redeemed a code that expired while waiting: %v", err)
	}
}

package nodes

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/serverkey"
)

func setup(t *testing.T) (*Service, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	d, err := db.Open(ctx, filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err = db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`INSERT INTO users(id,email,name,password_hash) VALUES(1,'a@example.com','a','x'),(2,'b@example.com','b','x')`, `INSERT INTO workspaces(id,name) VALUES(1,'a'),(2,'b')`, `INSERT INTO memberships(workspace_id,user_id,role) VALUES(1,1,'member'),(2,2,'member')`} {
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
	if err = s.Confirm(ctx, 1, n.ID, []int64{1}); err != nil {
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
	if _, err = s.Create(ctx, 1); !errors.Is(err, ErrRefused) {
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

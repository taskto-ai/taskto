package integrations

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestSendLedger(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.db")
	d, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'W')`,
		`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (1, 1, 'shared', 'Team')`,
		`INSERT INTO apps (id, space_id, name, definition) VALUES (1, 1, 'App', '{}')`,
		`INSERT INTO records (id, collection_id, data, declared, created_by) SELECT 1, c.id, '{}', c.version, 1 FROM record_collections c WHERE c.app_id = 1 AND c.name = 'records'`,
		`INSERT INTO app_operations (id, app_id, user_id, operation, action, request_hash, record_id) VALUES (1, 1, 1, 'op-0000001', 'send', 'h', 1)`,
		`INSERT INTO app_effects (id, app_id, operation_id, position, kind, record_id, record_revision, user_id, action_kind, payload, next_attempt_at) VALUES (1, 1, 1, 0, 'create_card', 1, 1, 1, 'update', '{}', '2026-01-01T00:00:00.000Z')`,
		`INSERT INTO integrations (id, workspace_id, public_id, provider, name, display_name, mode, max_amount_minor, currencies) VALUES (1, 1, lower(hex(randomblob(16))), 'stripe', 'main', 'main', 'test', 1000, '["EUR"]')`,
	} {
		if _, err = d.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	ledger := NewSendLedger(d)
	const workers = 12
	results := make(chan SendReservation, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() { defer wg.Done(); r, e := ledger.Reserve(ctx, 1, 1, 1, 1); results <- r; errs <- e }()
	}
	wg.Wait()
	close(results)
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	reserved := 0
	var reservationID int64
	for r := range results {
		if r.State == SendReserved {
			reserved++
			reservationID = r.ID
		} else if r.State != SendInFlight {
			t.Fatalf("unexpected state %q", r.State)
		}
	}
	if reserved != 1 || reservationID == 0 {
		t.Fatalf("reserved %d times with ID %d", reserved, reservationID)
	}
	if err = d.Close(); err != nil {
		t.Fatal(err)
	}
	d, err = db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	ledger = NewSendLedger(d)
	r, err := ledger.Reserve(ctx, 1, 1, 1, 1)
	if err != nil || r.State != SendInFlight {
		t.Fatalf("reopen: %+v %v", r, err)
	}
	if err = ledger.Finish(ctx, reservationID, SendUnknown, ""); err != nil {
		t.Fatal(err)
	}
	r, err = ledger.Reserve(ctx, 1, 1, 1, 1)
	if err != nil || r.State != SendUnknown {
		t.Fatalf("replay: %+v %v", r, err)
	}
	if err = ledger.Finish(ctx, reservationID, SendSent, "id"); err == nil {
		t.Fatal("changed terminal outcome")
	}
	for i, state := range []SendState{SendSent, SendFailed} {
		id := i + 2
		if _, err = d.ExecContext(ctx, `INSERT INTO app_effects (id, app_id, operation_id, position, kind, record_id, record_revision, user_id, action_kind, payload, next_attempt_at) VALUES (?, 1, 1, ?, 'create_card', 1, 1, 1, 'update', '{}', '2026-01-01T00:00:00.000Z')`, id, id); err != nil {
			t.Fatal(err)
		}
		if r, err = ledger.Reserve(ctx, 1, 1, 1, int64(id)); err != nil || r.State != SendReserved {
			t.Fatalf("reserve: %+v %v", r, err)
		}
		providerID := ""
		if state == SendSent {
			providerID = "provider-id"
		}
		if err = ledger.Finish(ctx, r.ID, state, providerID); err != nil {
			t.Fatal(err)
		}
		if r, err = ledger.Reserve(ctx, 1, 1, 1, int64(id)); err != nil || r.State != state || r.ProviderMessageID != providerID {
			t.Fatalf("terminal replay: %+v %v", r, err)
		}
	}
	if _, err = d.ExecContext(ctx, `DELETE FROM app_effects WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = d.QueryRowContext(ctx, `SELECT count(*) FROM integration_sends WHERE effect_id IS NULL AND state = 'unknown'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("cleanup: %d %v", n, err)
	}
	if _, err = d.ExecContext(ctx, `INSERT INTO app_effects (id, app_id, operation_id, position, kind, record_id, record_revision, user_id, action_kind, payload, next_attempt_at) VALUES (9, 1, 1, 9, 'create_card', 1, 1, 1, 'update', '{}', '2026-01-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	r, err = ledger.Reserve(ctx, 1, 1, 1, 9)
	if err != nil || r.State != SendReserved || r.ID <= 0 {
		t.Fatalf("reserve before cleanup: %+v %v", r, err)
	}
	if _, err = d.ExecContext(ctx, `DELETE FROM app_effects WHERE id = 9`); err != nil {
		t.Fatal(err)
	}
	if err = ledger.Finish(ctx, r.ID, SendSent, "after-cleanup"); err != nil {
		t.Fatal(err)
	}
	if err = d.QueryRowContext(ctx, `SELECT count(*) FROM integration_sends WHERE id = ? AND effect_id IS NULL AND state = 'sent' AND provider_message_id = 'after-cleanup'`, r.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("completed after cleanup: %d %v", n, err)
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM integrations WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO integrations (id, workspace_id, public_id, provider, name, display_name, mode, max_amount_minor, currencies) VALUES (2, 1, lower(hex(randomblob(16))), 'stripe', 'new', 'new', 'test', 1000, '["EUR"]')`); err != nil {
		t.Fatal(err)
	}
	if r, err := ledger.Reserve(ctx, 2, 1, 1, 2); err == nil || r.State == SendReserved {
		t.Fatalf("replacement integration reserved a previously sent effect: %+v %v", r, err)
	}
}

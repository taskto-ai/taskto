package usageinvoices

import (
	"context"
	"fmt"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

func (w *world) invoice(ws int64, month, engine string) {
	w.t.Helper()
	w.exec(`INSERT INTO usage_invoices (workspace_id, month, engine, currency, amount_micro) VALUES (?, ?, ?, 'USD', 5)`, ws, month, engine)
}

func (w *world) invoices(ws int64) int64 {
	w.t.Helper()
	return w.scalar(`SELECT count(*) FROM usage_invoices WHERE workspace_id = ?`, ws)
}

func TestAnInvoiceLeavesWithItsMonthOfUsageAndANewerOneStays(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.now = time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	if _, err := w.svc.Set(ctx, w.ws, w.ann, "2025-12", "claude", "5"); err != nil {
		t.Fatalf("the earliest month still kept: %v", err)
	}
	if _, err := w.svc.Set(ctx, w.ws, w.ann, "2026-01", "claude", "6"); err != nil {
		t.Fatal(err)
	}
	if n, err := w.svc.Sweep(ctx); err != nil || n != 0 {
		t.Fatalf("sweep inside the retention = %d, %v", n, err)
	}
	if got := w.invoices(w.ws); got != 2 {
		t.Fatalf("%d invoices, want 2", got)
	}

	w.now = time.Date(2027, 1, 6, 9, 0, 0, 0, time.UTC)
	if _, err := w.svc.Set(ctx, w.ws, w.ann, "2025-12", "claude", "5"); err == nil || code(t, err) != apierr.CodeUsageInvoiceMonth {
		t.Fatalf("the month past the retention is still accepted: %v", err)
	}
	if n, err := w.svc.Sweep(ctx); err != nil || n != 1 {
		t.Fatalf("sweep past the retention = %d, %v", n, err)
	}
	if got := w.scalar(`SELECT count(*) FROM usage_invoices WHERE month = '2025-12'`); got != 0 {
		t.Fatal("the invoice past the retention was kept")
	}
	if got := w.scalar(`SELECT count(*) FROM usage_invoices WHERE month = '2026-01'`); got != 1 {
		t.Fatal("the newer invoice was removed")
	}
}

func TestTheSweepFollowsTheCutoffOfTheUsageRetentionToTheDay(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.invoice(w.ws, "2025-12", "claude")
	w.now = time.Date(2027, 1, 5, 23, 59, 0, 0, time.UTC)
	if n, err := w.svc.Sweep(ctx); err != nil || n != 0 {
		t.Fatalf("sweep on the last day the month's first day is kept = %d, %v", n, err)
	}
	w.now = time.Date(2027, 1, 6, 0, 0, 0, 0, time.UTC)
	if n, err := w.svc.Sweep(ctx); err != nil || n != 1 {
		t.Fatalf("sweep on the first day it is not = %d, %v", n, err)
	}
}

func TestTheSweepRemovesWhatItFreesFromTheLimitInBatchesForEveryWorkspace(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.now = time.Date(2027, 6, 1, 9, 0, 0, 0, time.UTC)
	for i := 0; i < MaxInvoices; i++ {
		w.invoice(w.ws, "2025-01", fmt.Sprintf("engine-%d", i))
	}
	for i := 0; i < MaxInvoices-1; i++ {
		w.invoice(w.other, "2025-01", fmt.Sprintf("engine-%d", i))
	}
	w.invoice(w.other, "2027-05", "kept")
	if _, err := w.svc.Set(ctx, w.ws, w.ann, "2027-05", "claude", "1"); err == nil || code(t, err) != apierr.CodeUsageInvoiceLimit {
		t.Fatalf("a full workspace accepted another invoice: %v", err)
	}
	removed, err := w.svc.Sweep(ctx)
	if err != nil || removed != int64(2*MaxInvoices-1) {
		t.Fatalf("sweep = %d, %v", removed, err)
	}
	if got := w.invoices(w.ws); got != 0 {
		t.Fatalf("%d invoices left in the first workspace", got)
	}
	if got := w.invoices(w.other); got != 1 {
		t.Fatalf("%d invoices left in the second workspace, want 1", got)
	}
	if _, err := w.svc.Set(ctx, w.ws, w.ann, "2027-05", "claude", "1"); err != nil {
		t.Fatalf("the limit was not freed: %v", err)
	}
}

func TestTheSweepIsRetentionAndRecordsNoAuditEvent(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.invoice(w.ws, "2025-01", "claude")
	before := w.scalar(`SELECT count(*) FROM audit_events`)
	if n, err := w.svc.Sweep(ctx); err != nil || n != 1 {
		t.Fatalf("sweep = %d, %v", n, err)
	}
	if after := w.scalar(`SELECT count(*) FROM audit_events`); after != before {
		t.Fatalf("the sweep recorded %d audit events", after-before)
	}
}

func TestRetainSweepsOnStartAndStopsWithItsContext(t *testing.T) {
	w := newWorld(t)
	w.invoice(w.ws, "2025-01", "claude")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.svc.Retain(ctx, time.Hour)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for w.invoices(w.ws) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the retention loop did not sweep")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the retention loop did not stop")
	}
}

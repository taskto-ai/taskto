package notifications_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/notifications"
)

func (w *world) suspendWorkspace() {
	w.t.Helper()
	if _, err := w.db.Exec(`UPDATE workspaces SET is_setup = 0 WHERE id = ?`, w.ws); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.db.Exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_by, requested_at, purge_after)
		SELECT id, created_at, ?, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z' FROM workspaces WHERE id = ?`, w.owner.id, w.ws); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) cancelSuspension() {
	w.t.Helper()
	if _, err := w.db.Exec(`UPDATE workspace_deletions SET state = 'cancelled', cancelled_at = '2030-01-02T00:00:00.000Z' WHERE workspace_id = ?`, w.ws); err != nil {
		w.t.Fatal(err)
	}
}

func TestASuspendedWorkspacesNotificationIsNotReadableThroughTheDeepLink(t *testing.T) {
	w := newWorld(t, true)
	w.assign("Secret plan", w.bob)
	id := w.inbox(w.bob, "").Notifications[0].ID
	link := fmt.Sprintf("/api/me/notifications/%d", id)
	expect(t, w.bob.do(http.MethodGet, link, nil), http.StatusOK)
	w.suspendWorkspace()
	rec := w.bob.do(http.MethodGet, link, nil)
	expect(t, rec, http.StatusForbidden)
	if got := decode[struct {
		Code string `json:"code"`
	}](t, rec).Code; got != "workspace_suspended" {
		t.Fatalf("code = %q", got)
	}
	w.cancelSuspension()
	expect(t, w.bob.do(http.MethodGet, link, nil), http.StatusOK)
}

func TestNothingIsPushedForASuspendedWorkspace(t *testing.T) {
	w := newWorld(t, true)
	d := w.newDevice("phone")
	w.subscribe(w.bob, d)
	w.assign("Fix the secret thing", w.bob)
	w.suspendWorkspace()
	w.svc.DrainOnce(context.Background())
	if payloads, _ := w.pushed(d); len(payloads) != 0 {
		t.Fatalf("%d pushes for a suspended workspace", len(payloads))
	}
}

func TestNoInstantMailIsSentForASuspendedWorkspace(t *testing.T) {
	w := newMailWorld(t)
	ctx := context.Background()
	w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindCardAssigned: "instant"}})
	w.assign("Secret plan", w.bob)
	w.suspendWorkspace()
	w.svc.DrainEmailOnce(ctx)
	if n := len(w.box.messages()); n != 0 {
		t.Fatalf("%d mails for a suspended workspace: %+v", n, w.box.messages())
	}
}

func TestASummaryOfASuspendedWorkspaceWaitsAndIsSentOnceItIsCancelled(t *testing.T) {
	w := newMailWorld(t)
	ctx := context.Background()
	w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindCardAssigned: "digest"}})
	w.assign("Secret plan", w.bob)
	w.suspendWorkspace()
	w.later(26 * time.Hour)
	w.sched.RunDue(ctx)
	if n := len(w.box.messages()); n != 0 {
		t.Fatalf("%d summaries for a suspended workspace: %+v", n, w.box.messages())
	}
	w.cancelSuspension()
	w.later(2 * time.Minute)
	w.sched.RunDue(ctx)
	if n := len(w.box.messages()); n != 1 {
		t.Fatalf("%d summaries after the cancel, want 1", n)
	}
}

func TestTheReaderRendersNothingOfASuspendedWorkspace(t *testing.T) {
	w := newWorld(t, true)
	ctx := context.Background()
	tx, err := w.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := notifications.Add(ctx, tx, notifications.Notice{UserID: w.bob.id, WorkspaceID: w.ws, Kind: notifications.KindBudgetReached, Ref: notifications.Ref{Percent: 80}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	id := w.inbox(w.bob, "").Notifications[0].ID
	if it, err := w.svc.ItemOf(ctx, w.bob.id, id); err != nil || it.Kind != notifications.KindBudgetReached || it.Params["percent"] != "80" {
		t.Fatalf("item before = %+v, %v", it, err)
	}
	w.suspendWorkspace()
	it, err := w.svc.ItemOf(ctx, w.bob.id, id)
	if err != nil || it.Kind != notifications.KindChanged || len(it.Params) != 0 || it.Target.Section != "home" {
		t.Fatalf("item while suspended = %+v, %v", it, err)
	}
	w.cancelSuspension()
	if it, err := w.svc.ItemOf(ctx, w.bob.id, id); err != nil || it.Kind != notifications.KindBudgetReached {
		t.Fatalf("item after the cancel = %+v, %v", it, err)
	}
}

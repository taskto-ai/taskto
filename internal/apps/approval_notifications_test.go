package apps

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/serverkey"
)

func approvalCount(t *testing.T, u *user, workspace int64, want int) {
	t.Helper()
	rec := u.do(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/approval-count", workspace), nil)
	expect(t, rec, http.StatusOK)
	if got := decode[ApprovalCount](t, rec).Count; got != want {
		t.Fatalf("pending count = %d, want %d", got, want)
	}
}

func TestSourceApprovalNotifiesAdminsOnceAndCountTracksDecision(t *testing.T) {
	x := newSourceWorld(t)
	if _, err := x.e.db.Exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, x.ws, x.bob.id); err != nil {
		t.Fatal(err)
	}
	req := x.mustRequest(x.alice, x.shared, x.app)
	x.mustRequest(x.alice, x.shared, x.app)
	for _, tc := range []struct {
		u    *user
		want int
	}{{x.owner, 1}, {x.bob, 1}, {x.alice, 0}, {x.mallory, 0}, {x.stranger, 0}} {
		if n := x.count(`SELECT count(*) FROM notifications WHERE user_id = ? AND kind = ?`, tc.u.id, notifications.KindApprovalRequested); n != tc.want {
			t.Fatalf("user %d has %d notices, want %d", tc.u.id, n, tc.want)
		}
	}
	approvalCount(t, x.owner, x.ws, 1)
	expect(t, x.alice.do(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/approval-count", x.ws), nil), http.StatusForbidden)
	approvalCount(t, x.stranger, x.other, 0)
	expect(t, x.decide(x.owner, x.ws, req.ID, "approve"), http.StatusOK)
	approvalCount(t, x.owner, x.ws, 0)
}

func TestIntegrationApprovalNotifiesOnceAndCountTracksDecision(t *testing.T) {
	i := newInv(t)
	req := i.mustRequest(i.alice, i.shared, i.app)
	i.mustRequest(i.alice, i.shared, i.app)
	if n := i.count(`SELECT count(*) FROM notifications WHERE kind = ? AND user_id = ?`, notifications.KindApprovalRequested, i.owner.id); n != 1 {
		t.Fatalf("owner notices = %d", n)
	}
	if n := i.count(`SELECT count(*) FROM notifications WHERE kind = ? AND user_id <> ?`, notifications.KindApprovalRequested, i.owner.id); n != 0 {
		t.Fatalf("other notices = %d", n)
	}
	approvalCount(t, i.owner, i.ws, 1)
	expect(t, i.decide(i.owner, i.ws, req.ID, "reject", map[string]any{}), http.StatusOK)
	approvalCount(t, i.owner, i.ws, 0)
}

func TestApprovalNotificationRechecksAdminAndRequest(t *testing.T) {
	x := newSourceWorld(t)
	req := x.mustRequest(x.alice, x.shared, x.app)
	var id int64
	if err := x.e.db.QueryRow(`SELECT id FROM notifications WHERE user_id = ? AND kind = ?`, x.owner.id, notifications.KindApprovalRequested).Scan(&id); err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := notifications.New(context.Background(), x.e.db, access.New(x.e.db, x.e.accounts), notifications.Options{Key: key})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	x.e.accounts.Routes(mux)
	svc.Routes(mux, x.e.accounts)
	previous := x.e.h
	x.e.h = auth.CSRF(mux)
	read := func() notifications.Item {
		rec := x.owner.do(http.MethodGet, fmt.Sprintf("/api/me/notifications/%d", id), nil)
		expect(t, rec, http.StatusOK)
		return decode[notifications.Item](t, rec)
	}
	if item := read(); item.Kind != notifications.KindApprovalRequested || item.Target.Section != "admin" || item.Target.Item != "integration-approvals" || item.Params["app"] != "Usage" || len(item.Params) != 1 {
		t.Fatalf("notice = %+v", item)
	}
	if _, err := x.e.db.Exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, x.ws, x.owner.id); err != nil {
		t.Fatal(err)
	}
	if item := read(); item.Kind != notifications.KindChanged || item.Target.Section != "home" {
		t.Fatalf("demoted admin sees %+v", item)
	}
	if _, err := x.e.db.Exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, x.ws, x.owner.id); err != nil {
		t.Fatal(err)
	}
	x.e.h = previous
	expect(t, x.decide(x.owner, x.ws, req.ID, "approve"), http.StatusOK)
	x.e.h = auth.CSRF(mux)
	if item := read(); item.Kind != notifications.KindChanged || item.Target.Section != "home" {
		t.Fatalf("decided request sees %+v", item)
	}
}

func TestTwoApprovalNotificationsNameTheirOwnApps(t *testing.T) {
	x := newSourceWorld(t)
	rec := x.alice.do(http.MethodPost, appsPath(x.shared, ""), map[string]any{"name": "Ledger", "definition": sourceDefinition(t, "used_bytes")})
	expect(t, rec, http.StatusCreated)
	second := decode[App](t, rec)
	x.mustRequest(x.alice, x.shared, x.app)
	x.mustRequest(x.alice, x.shared, second)
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := notifications.New(context.Background(), x.e.db, access.New(x.e.db, x.e.accounts), notifications.Options{Key: key})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	x.e.accounts.Routes(mux)
	svc.Routes(mux, x.e.accounts)
	x.e.h = auth.CSRF(mux)
	list := x.owner.do(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/notifications", x.ws), nil)
	expect(t, list, http.StatusOK)
	var apps []string
	for _, item := range decode[notifications.List](t, list).Notifications {
		if item.Kind == notifications.KindApprovalRequested {
			apps = append(apps, item.Params["app"])
		}
	}
	slices.Sort(apps)
	if !slices.Equal(apps, []string{"Ledger", "Usage"}) {
		t.Fatalf("approval notifications name %v, want one for each app", apps)
	}
}

func TestApprovalNotificationFailureRollsBackRequest(t *testing.T) {
	x := newSourceWorld(t)
	if _, err := x.e.db.Exec(`CREATE TRIGGER fail_approval_notice BEFORE INSERT ON notifications BEGIN SELECT RAISE(ABORT, 'synthetic failure'); END`); err != nil {
		t.Fatal(err)
	}
	rec := x.request(x.alice, x.shared, x.app, x.slot(x.alice, x.shared, x.app).ContractHash)
	expect(t, rec, http.StatusInternalServerError)
	if n := x.count(`SELECT count(*) FROM app_data_source_approvals`); n != 0 {
		t.Fatalf("failed notification left %d approvals", n)
	}
}

func TestApprovalCountCombinesBothQueues(t *testing.T) {
	x := newSourceWorld(t)
	source := x.mustRequest(x.alice, x.shared, x.app)
	rec := x.alice.do(http.MethodPost, appsPath(x.shared, ""), map[string]any{"name": "Invoices", "definition": invoices(t)})
	expect(t, rec, http.StatusCreated)
	app := decode[App](t, rec)
	rec = x.alice.do(http.MethodGet, appPath(x.shared, app.ID, "/integrations"), nil)
	expect(t, rec, http.StatusOK)
	slot := decode[IntegrationStatus](t, rec).Slots[0]
	rec = x.alice.do(http.MethodPost, appPath(x.shared, app.ID, "/integrations/payments/request"), map[string]any{"contract_hash": slot.ContractHash})
	expect(t, rec, http.StatusOK)
	integration := decode[IntegrationApproval](t, rec)
	if !integration.AdminsNotified {
		t.Fatal("request did not report its admin notification")
	}
	approvalCount(t, x.owner, x.ws, 2)
	expect(t, x.decide(x.owner, x.ws, source.ID, "approve"), http.StatusOK)
	approvalCount(t, x.owner, x.ws, 1)
	expect(t, x.owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/integration-approvals/%d/reject", x.ws, integration.ID), map[string]any{}), http.StatusOK)
	approvalCount(t, x.owner, x.ws, 0)
}

func TestPrivateApprovalReachesAdminWithoutSpaceAccess(t *testing.T) {
	x := newSourceWorld(t)
	app := x.create(x.alice, x.alicePrivate, []string{"used_bytes"})
	req := x.mustRequest(x.alice, x.alicePrivate, app)
	if !req.AdminsNotified {
		t.Fatal("admin notification was not reported")
	}
	if n := x.count(`SELECT count(*) FROM notifications WHERE kind = ? AND user_id = ?`, notifications.KindApprovalRequested, x.owner.id); n != 1 {
		t.Fatalf("admin notices = %d", n)
	}
	approvalCount(t, x.owner, x.ws, 1)
}

func TestNoEnabledAdminsDoesNotClaimNotification(t *testing.T) {
	x := newSourceWorld(t)
	if _, err := x.e.db.Exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00Z' WHERE id = ?`, x.owner.id); err != nil {
		t.Fatal(err)
	}
	req := x.mustRequest(x.alice, x.shared, x.app)
	if req.AdminsNotified {
		t.Fatal("claimed to notify a disabled admin")
	}
	if n := x.count(`SELECT count(*) FROM notifications WHERE kind = ?`, notifications.KindApprovalRequested); n != 0 {
		t.Fatalf("disabled admin received %d notices", n)
	}
}

package budgets

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"taskto.ai/taskto/internal/usage"
)

func (w *world) notices(user int64, kind string) int64 {
	w.t.Helper()
	return w.scalar(`SELECT count(*) FROM notifications WHERE user_id = ? AND kind = ? AND workspace_id = ?`, user, kind, w.ws)
}

func (w *world) admit() error {
	w.t.Helper()
	ctx := context.Background()
	res, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	if err != nil {
		return err
	}
	res.Release(ctx)
	return nil
}

func TestEachThresholdAlertsThePersonAndTheAdminsOncePerMonth(t *testing.T) {
	w := newWorld(t)
	w.cap("1")
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "big", usage.FundingWorkspaceKey, 700_000)
	if err := w.admit(); err != nil {
		t.Fatal(err)
	}
	if w.notices(w.bob, "budget_reached") != 0 || w.notices(w.ann, "budget_member_reached") != 0 {
		t.Fatal("an alert before 80%")
	}
	w.spent(w.ws, w.bob, "2026-12-11", "ws1-openai", "big", usage.FundingWorkspaceKey, 100_000)
	if err := w.admit(); err != nil {
		t.Fatal(err)
	}
	if w.notices(w.bob, "budget_reached") != 1 || w.notices(w.ann, "budget_member_reached") != 1 {
		t.Fatalf("at 80%%: person %d, admin %d", w.notices(w.bob, "budget_reached"), w.notices(w.ann, "budget_member_reached"))
	}
	if w.notices(w.ann, "budget_reached") != 0 || w.notices(w.bob, "budget_member_reached") != 0 {
		t.Fatal("a notice went to the wrong person")
	}
	for i := 0; i < 3; i++ {
		if err := w.admit(); err != nil {
			t.Fatal(err)
		}
	}
	if w.notices(w.bob, "budget_reached") != 1 {
		t.Fatalf("80%% alerted %d times", w.notices(w.bob, "budget_reached"))
	}

	w.spent(w.ws, w.bob, "2026-12-12", "ws1-openai", "big", usage.FundingWorkspaceKey, 200_000)
	exceeded(t, w.admit())
	exceeded(t, w.admit())
	if w.notices(w.bob, "budget_reached") != 2 || w.notices(w.ann, "budget_member_reached") != 2 {
		t.Fatalf("at 100%%: person %d, admin %d", w.notices(w.bob, "budget_reached"), w.notices(w.ann, "budget_member_reached"))
	}
	if got := w.scalar(`SELECT count(*) FROM usage_budget_alerts WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob); got != 2 {
		t.Fatalf("%d alert marks", got)
	}

	w.now = time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC)
	if err := w.admit(); err != nil {
		t.Fatalf("a new month starts under the cap: %v", err)
	}
	if w.notices(w.bob, "budget_reached") != 2 {
		t.Fatal("an alert in a month with no spend")
	}
	w.spent(w.ws, w.bob, "2027-01-04", "ws1-openai", "big", usage.FundingWorkspaceKey, 900_000)
	if err := w.admit(); err != nil {
		t.Fatal(err)
	}
	if w.notices(w.bob, "budget_reached") != 3 || w.notices(w.ann, "budget_member_reached") != 3 {
		t.Fatalf("in the new month: person %d, admin %d", w.notices(w.bob, "budget_reached"), w.notices(w.ann, "budget_member_reached"))
	}
}

func TestAlertsCarryNoAmountAndNeverGoToAnotherWorkspace(t *testing.T) {
	w := newWorld(t)
	w.cap("1")
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "big", usage.FundingWorkspaceKey, 1_000_000)
	exceeded(t, w.admit())
	var ref string
	if err := w.db.QueryRow(`SELECT ref FROM notifications WHERE user_id = ? AND kind = 'budget_member_reached' AND dedupe_key LIKE 'budget:2026-12:100:%'`, w.ann).Scan(&ref); err != nil {
		t.Fatal(err)
	}
	var fields map[string]int64
	if err := json.Unmarshal([]byte(ref), &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 2 || fields["percent"] != 100 || fields["user"] != w.bob {
		t.Fatalf("ref = %s", ref)
	}
	if got := w.scalar(`SELECT count(*) FROM notifications WHERE workspace_id = ?`, w.other); got != 0 {
		t.Fatalf("%d notices in another workspace", got)
	}
}

func TestPersonalAndUnpricedSpendAlertsNobodyAndACapOfZeroSendsNone(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("1")
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "big", usage.FundingPersonalProvider, 5_000_000)
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "unlisted", usage.FundingWorkspaceKey, 5_000_000)
	res, err := w.svc.Reserve(ctx, Turn{Workspace: w.ws, User: w.bob, Engine: "ws1-openai", Model: "unlisted", Funding: usage.FundingWorkspaceKey})
	if err != nil {
		t.Fatal(err)
	}
	res.Release(ctx)
	if err := w.admit(); err != nil {
		t.Fatal(err)
	}
	if got := w.scalar(`SELECT count(*) FROM notifications`); got != 0 {
		t.Fatalf("%d notices for spend that doesn't count", got)
	}
	w.cap("0")
	exceeded(t, w.admit())
	if got := w.scalar(`SELECT count(*) FROM notifications`); got != 0 {
		t.Fatalf("%d notices for a cap of zero", got)
	}
}

func TestAnAdminAtTheirOwnCapIsToldOnceAsThePerson(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if err := w.svc.SetCap(ctx, w.ws, w.ann, &w.ann, "1"); err != nil {
		t.Fatal(err)
	}
	w.spent(w.ws, w.ann, "2026-12-10", "ws1-openai", "big", usage.FundingWorkspaceKey, 1_000_000)
	_, err := w.svc.Reserve(ctx, Turn{Workspace: w.ws, User: w.ann, Engine: "ws1-openai", Model: "big", Funding: usage.FundingWorkspaceKey})
	exceeded(t, err)
	if w.notices(w.ann, "budget_reached") != 2 || w.notices(w.ann, "budget_member_reached") != 0 {
		t.Fatalf("person %d, as an admin %d", w.notices(w.ann, "budget_reached"), w.notices(w.ann, "budget_member_reached"))
	}
}

func TestOnceBothAlertsOfAMonthAreSentAReleaseOrARefusalNeverWritesAgain(t *testing.T) {
	w := newWorld(t)
	w.cap("1")
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "big", usage.FundingWorkspaceKey, 1_000_000)
	exceeded(t, w.admit())
	if got := w.scalar(`SELECT count(*) FROM usage_budget_alerts WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob); got != 2 {
		t.Fatalf("%d alert marks, want both thresholds", got)
	}
	w.exec(`CREATE TABLE alert_writes (n INTEGER)`)
	w.exec(`CREATE TRIGGER count_alert_writes BEFORE INSERT ON usage_budget_alerts BEGIN INSERT INTO alert_writes VALUES (1); END`)
	for i := 0; i < 3; i++ {
		exceeded(t, w.admit())
	}
	if got := w.scalar(`SELECT count(*) FROM alert_writes`); got != 0 {
		t.Fatalf("%d attempts to write an alert after both were sent", got)
	}
	if w.notices(w.bob, "budget_reached") != 2 {
		t.Fatalf("%d notices, want 2", w.notices(w.bob, "budget_reached"))
	}
}

func TestAReleaseUnderEightyPercentWritesNoAlert(t *testing.T) {
	w := newWorld(t)
	w.cap("1")
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "big", usage.FundingWorkspaceKey, 100_000)
	w.exec(`CREATE TABLE alert_writes (n INTEGER)`)
	w.exec(`CREATE TRIGGER count_alert_writes BEFORE INSERT ON usage_budget_alerts BEGIN INSERT INTO alert_writes VALUES (1); END`)
	if err := w.admit(); err != nil {
		t.Fatal(err)
	}
	if got := w.scalar(`SELECT count(*) FROM alert_writes`); got != 0 {
		t.Fatalf("%d attempts to write an alert under 80%%", got)
	}
}

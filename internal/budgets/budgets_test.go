package budgets

import (
	"context"
	"database/sql"
	"errors"
	"math/big"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/usage"
	"taskto.ai/taskto/internal/usageprices"
)

type world struct {
	t     *testing.T
	db    *sql.DB
	svc   *Service
	now   time.Time
	ws    int64
	other int64
	ann   int64
	bob   int64
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: d, now: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return w.now }
	prices := usageprices.New(d).WithClock(clock)
	w.svc = New(d, prices).WithClock(clock)
	w.ann = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('ann@example.com', 'Ann', 'x') RETURNING id`)
	w.bob = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'Bob', 'x') RETURNING id`)
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	w.other = w.scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	for _, ws := range []int64{w.ws, w.other} {
		w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, ws, w.ann)
		w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, ws, w.bob)
		w.price(ws)
	}
	return w
}

func (w *world) price(ws int64) {
	w.t.Helper()
	one, two, three, four := "1", "2", "3", "4"
	_, err := usageprices.New(w.db).WithClock(func() time.Time { return w.now }).Replace(context.Background(), ws, w.ann, usageprices.Change{
		Currency: "USD", EffectiveFrom: "2026-12-01",
		Prices: []usageprices.Price{{Engine: "ws1-openai", Model: "big", Input: &one, Output: &two}, {Engine: "claude", Model: "sonnet", Input: &one, Output: &two}, {Engine: "claude", Model: "opus", Input: &three, Output: &four}},
	})
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) scalar(q string, args ...any) int64 {
	w.t.Helper()
	var v int64
	if err := w.db.QueryRow(q, args...).Scan(&v); err != nil {
		w.t.Fatal(err)
	}
	return v
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.db.Exec(q, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) spent(ws, user int64, day, engine, model string, funding usage.Funding, input int64) {
	w.t.Helper()
	w.exec(`INSERT INTO agent_usage_daily
		(user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
		 input_partial, output_partial, cache_read_partial, cache_write_partial, turns)
		VALUES (?, ?, ?, 'agent', ?, ?, ?, ?, 0, 0, 0, 0, 0, 0, 0, 1)`, user, ws, day, engine, model, string(funding), input)
}

func (w *world) spend() usageprices.Spend {
	w.t.Helper()
	tx, err := w.db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	spend, err := usageprices.New(w.db).WorkspacePaidMonth(context.Background(), tx, w.ws, w.bob, w.now)
	if err != nil {
		w.t.Fatal(err)
	}
	return spend
}

func (w *world) turn(funding usage.Funding) Turn {
	return Turn{Workspace: w.ws, User: w.bob, Engine: "ws1-openai", Model: "big", Funding: funding}
}

func (w *world) cap(amount string) {
	w.t.Helper()
	if err := w.svc.SetCap(context.Background(), w.ws, w.ann, &w.bob, amount); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) reservations() int64 {
	return w.scalar(`SELECT count(*) FROM usage_budget_reservations`)
}

func exceeded(t *testing.T, err error) *ExceededError {
	t.Helper()
	e, ok := AsExceeded(err)
	if !ok {
		t.Fatalf("err = %v, want a refusal for the cap", err)
	}
	return e
}

func refused(t *testing.T, err error) {
	t.Helper()
	if _, ok := AsExceeded(err); !ok {
		t.Fatalf("err = %v, want a refusal for the cap", err)
	}
}

func TestATurnFundedByTheWorkspaceIsRefusedAtOrOverTheCap(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("1")
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "big", usage.FundingWorkspaceKey, 999_999)
	res, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	if err != nil {
		t.Fatalf("under the cap: %v", err)
	}
	res.Release(ctx)
	w.spent(w.ws, w.bob, "2026-12-11", "ws1-openai", "big", usage.FundingWorkspaceKey, 1)
	_, err = w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	e := exceeded(t, err)
	if e.Cap != "1" || e.Currency != "USD" || e.Resets != "2027-01-01" {
		t.Errorf("refusal = %+v, want cap 1 USD resetting 2027-01-01", e)
	}
	if api := e.API(); api.Status != 403 || api.Code != apierr.CodeBudgetExceeded || api.Params["resets"] != "2027-01-01" {
		t.Errorf("api = %+v", api)
	}
}

func TestConcurrentAdmissionsCannotOverrunByMoreThanOneTurnBound(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("1")
	var wg sync.WaitGroup
	var mu sync.Mutex
	admitted := 0
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
			if err == nil && res != nil {
				mu.Lock()
				admitted++
				mu.Unlock()
				return
			}
			if _, ok := AsExceeded(err); !ok {
				t.Errorf("err = %v", err)
			}
		}()
	}
	wg.Wait()
	if admitted != 4 {
		t.Errorf("%d turns admitted at a cap of 1 and a bound of 0.264, want exactly 4 (3 bounds fit, the 4th starts below the cap)", admitted)
	}
	if got := w.reservations(); got != 4 {
		t.Errorf("%d reservations held, want 4", got)
	}
	var held int64
	if err := w.db.QueryRow(`SELECT sum(amount) FROM usage_budget_reservations`).Scan(&held); err != nil {
		t.Fatal(err)
	}
	const capScaled, bound = 1_000_000_000_000, 264_000_000_000
	if held >= capScaled+bound {
		t.Errorf("reserved %d, want less than the cap plus one turn's bound (%d)", held, capScaled+bound)
	}
}

func TestReleasingAReservationMakesRoomForTheNextTurn(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("0.3")
	first, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	if err != nil {
		t.Fatal(err)
	}
	second, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey)); err == nil {
		t.Fatal("a third turn fit under 0.3 with two held")
	}
	first.Release(ctx)
	second.Release(ctx)
	third, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	if err != nil {
		t.Fatalf("after both were released: %v", err)
	}
	third.Release(ctx)
	if w.reservations() != 0 {
		t.Error("a released reservation is still held")
	}
}

func TestAnExpiredReservationIsNotCounted(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("0.3")
	for i := 0; i < 2; i++ {
		if _, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey)); err != nil {
			t.Fatal(err)
		}
	}
	w.now = w.now.Add(ReservationTTL + time.Minute)
	if _, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey)); err != nil {
		t.Fatalf("after the reservations expired: %v", err)
	}
	if got := w.reservations(); got != 1 {
		t.Errorf("%d reservations after the sweep, want only the new one", got)
	}
}

func TestPersonalAndPairedSpendIsNeverRefusedNorCounted(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("1")
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "big", usage.FundingPersonalProvider, 50_000_000)
	w.spent(w.ws, w.bob, "2026-12-10", "claude", "sonnet", usage.FundingPersonalCLILogin, 50_000_000)
	w.spent(w.ws, w.bob, "2026-12-10", "claude", "sonnet", usage.FundingPairedComputer, 50_000_000)
	w.spent(w.ws, w.bob, "2026-12-10", "claude", "sonnet", "", 50_000_000)
	for _, funding := range []usage.Funding{usage.FundingPersonalProvider, usage.FundingPersonalCLILogin, usage.FundingPairedComputer, ""} {
		res, err := w.svc.Reserve(ctx, w.turn(funding))
		if err != nil || res != nil {
			t.Errorf("funding %q: reservation %v, err %v, want neither", funding, res, err)
		}
	}
	res, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	if err != nil || res == nil {
		t.Errorf("a workspace-funded turn after only personal spend: %v, %v", res, err)
	}
}

func TestAWorkspaceSharedCLIAccountCountsAndIsRefused(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("1")
	w.spent(w.ws, w.bob, "2026-12-10", "claude", "sonnet", usage.FundingWorkspaceCLIAccount, 1_000_000)
	_, err := w.svc.Reserve(ctx, Turn{Workspace: w.ws, User: w.bob, Engine: "claude", Model: "sonnet", Funding: usage.FundingWorkspaceCLIAccount})
	refused(t, err)
}

func TestAnUnpricedModelIsNeverRefusedAndIsCounted(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("1")
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "big", usage.FundingWorkspaceKey, 5_000_000)
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "mystery", usage.FundingWorkspaceKey, 5_000_000)
	res, err := w.svc.Reserve(ctx, Turn{Workspace: w.ws, User: w.bob, Engine: "ws1-openai", Model: "mystery", Funding: usage.FundingWorkspaceKey})
	if err != nil || res != nil {
		t.Fatalf("an unpriced model over the cap: %v, %v, want it let through with no reservation", res, err)
	}
	spend := w.spend()
	if spend.UnpricedTurns != 1 || spend.PricedTurns != 1 {
		t.Errorf("priced %d and unpriced %d turns, want 1 and 1", spend.PricedTurns, spend.UnpricedTurns)
	}
	exceededAgain := Turn{Workspace: w.ws, User: w.bob, Engine: "ws1-openai", Model: "big", Funding: usage.FundingWorkspaceKey}
	_, err = w.svc.Reserve(ctx, exceededAgain)
	refused(t, err)
}

func TestTheBudgetMonthIsTheUTCCalendarMonth(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("1")
	w.spent(w.ws, w.bob, "2026-12-31", "ws1-openai", "big", usage.FundingWorkspaceKey, 1_000_000)
	w.now = time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	_, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	if e := exceeded(t, err); e.Resets != "2027-01-01" {
		t.Errorf("resets = %q, want 2027-01-01", e.Resets)
	}
	w.now = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	res, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	if err != nil || res == nil {
		t.Fatalf("at 00:00 UTC of the next month: %v, %v, want a fresh month", res, err)
	}
	w.spent(w.ws, w.bob, "2027-01-01", "ws1-openai", "big", usage.FundingWorkspaceKey, 1_000_000)
	_, err = w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	if e := exceeded(t, err); e.Resets != "2027-02-01" {
		t.Errorf("resets = %q, want 2027-02-01", e.Resets)
	}
}

func TestACapOfOnePersonOrWorkspaceNeverBindsAnother(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("1")
	if err := w.svc.SetCap(ctx, w.ws, w.ann, &w.ann, "1"); err != nil {
		t.Fatal(err)
	}
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "big", usage.FundingWorkspaceKey, 5_000_000)
	res, err := w.svc.Reserve(ctx, Turn{Workspace: w.ws, User: w.ann, Engine: "ws1-openai", Model: "big", Funding: usage.FundingWorkspaceKey})
	if err != nil || res == nil {
		t.Errorf("Ann under a cap of her own while Bob spent: %v, %v, want a reservation", res, err)
	}
	res, err = w.svc.Reserve(ctx, Turn{Workspace: w.other, User: w.bob, Engine: "ws1-openai", Model: "big", Funding: usage.FundingWorkspaceKey})
	if err != nil || res != nil {
		t.Errorf("another workspace with no cap: %v, %v, want neither", res, err)
	}
	if err := w.svc.SetCap(ctx, w.other, w.ann, &w.bob, "1"); err != nil {
		t.Fatal(err)
	}
	res, err = w.svc.Reserve(ctx, Turn{Workspace: w.other, User: w.bob, Engine: "ws1-openai", Model: "big", Funding: usage.FundingWorkspaceKey})
	if err != nil || res == nil {
		t.Errorf("another workspace's own cap and no spend of Bob there: %v, %v", res, err)
	}
}

func TestTheWorkspaceDefaultAppliesUntilAPersonHasTheirOwnCap(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if err := w.svc.SetCap(ctx, w.ws, w.ann, nil, "1"); err != nil {
		t.Fatal(err)
	}
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "big", usage.FundingWorkspaceKey, 2_000_000)
	_, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	refused(t, err)
	w.cap("5")
	res, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	if err != nil || res == nil {
		t.Errorf("with a cap of his own of 5: %v, %v", res, err)
	}
	if err := w.svc.ClearCap(ctx, w.ws, w.ann, &w.bob); err != nil {
		t.Fatal(err)
	}
	_, err = w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	refused(t, err)
}

func TestAWorkspaceWithNoCapNeverRefuses(t *testing.T) {
	w := newWorld(t)
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "big", usage.FundingWorkspaceKey, 900_000_000)
	res, err := w.svc.Reserve(context.Background(), w.turn(usage.FundingWorkspaceKey))
	if err != nil || res != nil {
		t.Errorf("no cap: %v, %v", res, err)
	}
}

func auditRows(w *world) int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_budget_changed'`)
}

func TestChangingACapIsAuditedAndARefusedChangeIsNot(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("10")
	if err := w.svc.ClearCap(ctx, w.ws, w.ann, &w.bob); err != nil {
		t.Fatal(err)
	}
	if got := auditRows(w); got != 2 {
		t.Fatalf("%d audit rows after a set and a clear, want 2", got)
	}
	var details string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'usage_budget_changed' ORDER BY id LIMIT 1`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if details != `{"cleared":false,"currency":"USD","unlimited":false,"workspace_default":false}` {
		t.Errorf("details = %s, want no amount", details)
	}
	stranger := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('eve@example.com', 'Eve', 'x') RETURNING id`)
	for name, run := range map[string]func() error{
		"a bad amount":        func() error { return w.svc.SetCap(ctx, w.ws, w.ann, &w.bob, "ten") },
		"too large":           func() error { return w.svc.SetCap(ctx, w.ws, w.ann, &w.bob, "1000001") },
		"a non-member":        func() error { return w.svc.SetCap(ctx, w.ws, w.ann, &stranger, "5") },
		"a member of another": func() error { return w.svc.SetCap(ctx, w.ws, w.ann, &stranger, "5") },
	} {
		if err := run(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if got := auditRows(w); got != 2 {
		t.Errorf("%d audit rows after refused changes, want still 2", got)
	}
}

func TestACapNeedsAPriceTable(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO workspaces (name) VALUES ('Three')`)
	third := w.scalar(`SELECT max(id) FROM workspaces`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, third, w.bob)
	err := w.svc.SetCap(context.Background(), third, w.ann, &w.bob, "5")
	var api *apierr.Error
	if !errors.As(err, &api) || api.Code != apierr.CodeBudgetNoPrices {
		t.Errorf("err = %v, want budget_no_prices", err)
	}
	if got := auditRows(w); got != 0 {
		t.Errorf("%d audit rows for a refused cap", got)
	}
}

func TestDeletingAWorkspaceRemovesItsCapsAndReservations(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("5")
	if _, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey)); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.ws)
	if got := w.scalar(`SELECT (SELECT count(*) FROM usage_budgets) + (SELECT count(*) FROM usage_budget_reservations)`); got != 0 {
		t.Errorf("%d rows left after the workspace was deleted", got)
	}
}

func (w *world) heldAmounts() []int64 {
	w.t.Helper()
	rows, err := w.db.Query(`SELECT amount FROM usage_budget_reservations ORDER BY id`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

func TestADefaultModelTurnIsRefusedOverTheCapAndBoundedByTheHighestPriceOfItsEngine(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("10")
	for _, model := range []string{"default", "", "opus"} {
		res, err := w.svc.Reserve(ctx, Turn{Workspace: w.ws, User: w.bob, Engine: "claude", Model: model, Funding: usage.FundingWorkspaceCLIAccount})
		if err != nil || res == nil {
			t.Fatalf("model %q under the cap: %v, %v", model, res, err)
		}
	}
	held := w.heldAmounts()
	if len(held) != 3 || held[0] != held[2] || held[1] != held[2] {
		t.Fatalf("held %v, want the default and the empty model bound as opus, the engine's highest price", held)
	}
	sonnet, err := w.svc.Reserve(ctx, Turn{Workspace: w.ws, User: w.bob, Engine: "claude", Model: "sonnet", Funding: usage.FundingWorkspaceCLIAccount})
	if err != nil || sonnet == nil {
		t.Fatal(err)
	}
	if held = w.heldAmounts(); held[3] >= held[2] {
		t.Errorf("held %v, want sonnet below opus", held)
	}
	w.exec(`DELETE FROM usage_budget_reservations`)
	w.cap("1")
	w.spent(w.ws, w.bob, "2026-12-10", "claude", "sonnet", usage.FundingWorkspaceCLIAccount, 1_000_000)
	for _, model := range []string{"default", "", "opus", "sonnet"} {
		_, err := w.svc.Reserve(ctx, Turn{Workspace: w.ws, User: w.bob, Engine: "claude", Model: model, Funding: usage.FundingWorkspaceCLIAccount})
		refused(t, err)
	}
	if got := w.reservations(); got != 0 {
		t.Errorf("%d reservations held by refused turns", got)
	}
}

func TestADefaultModelOfAnEngineWithNoPriceIsLetThroughUnchecked(t *testing.T) {
	w := newWorld(t)
	w.cap("1")
	w.spent(w.ws, w.bob, "2026-12-10", "claude", "sonnet", usage.FundingWorkspaceCLIAccount, 5_000_000)
	res, err := w.svc.Reserve(context.Background(), Turn{Workspace: w.ws, User: w.bob, Engine: "grok", Model: "default", Funding: usage.FundingWorkspaceCLIAccount})
	if err != nil || res != nil {
		t.Errorf("an engine with no price: %v, %v, want it let through with no reservation", res, err)
	}
}

func TestACappedTurnIsRefusedWhateverModelTheSpendWasOn(t *testing.T) {
	w := newWorld(t)
	w.cap("1")
	w.spent(w.ws, w.bob, "2026-12-10", "claude", "sonnet", usage.FundingWorkspaceKey, 1_000_000)
	_, err := w.svc.Reserve(context.Background(), w.turn(usage.FundingWorkspaceKey))
	refused(t, err)
}

func TestAPersonWithNoCapIsExemptFromTheWorkspaceDefault(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if err := w.svc.SetCap(ctx, w.ws, w.ann, nil, "1"); err != nil {
		t.Fatal(err)
	}
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "big", usage.FundingWorkspaceKey, 5_000_000)
	_, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	refused(t, err)
	if err := w.svc.SetUnlimited(ctx, w.ws, w.ann, w.bob); err != nil {
		t.Fatal(err)
	}
	if res, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey)); err != nil || res != nil {
		t.Fatalf("exempt: %v, %v, want no refusal and no reservation", res, err)
	}
	var details string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'usage_budget_changed' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if details != `{"cleared":false,"currency":"USD","unlimited":true,"workspace_default":false}` {
		t.Errorf("details = %s", details)
	}
	w.cap("100")
	if res, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey)); err != nil || res == nil {
		t.Errorf("with a cap of his own again: %v, %v", res, err)
	}
	if err := w.svc.SetUnlimited(ctx, w.ws, w.ann, w.bob); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.ClearCap(ctx, w.ws, w.ann, &w.bob); err != nil {
		t.Fatal(err)
	}
	_, err = w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	refused(t, err)
}

func TestAnExemptionNeedsAMemberAndAPriceTableAndIsAudited(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	stranger := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('eve@example.com', 'Eve', 'x') RETURNING id`)
	if err := w.svc.SetUnlimited(ctx, w.ws, w.ann, stranger); err == nil {
		t.Error("an exemption for a non-member was accepted")
	}
	fresh := w.scalar(`INSERT INTO workspaces (name) VALUES ('Three') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, fresh, w.bob)
	if err := w.svc.SetUnlimited(ctx, fresh, w.ann, w.bob); err == nil {
		t.Error("an exemption with no price table was accepted")
	}
	if got := auditRows(w); got != 0 {
		t.Errorf("%d audit rows after refused exemptions, want 0", got)
	}
	if err := w.svc.SetUnlimited(ctx, w.ws, w.ann, w.bob); err != nil {
		t.Fatal(err)
	}
	if got := auditRows(w); got != 1 {
		t.Errorf("%d audit rows after an exemption, want 1", got)
	}
}

func TestTheWorkspaceDefaultCannotBeStoredWithNoCap(t *testing.T) {
	w := newWorld(t)
	if _, err := w.db.Exec(`INSERT INTO usage_budgets (workspace_id, user_id, cap_micro) VALUES (?, NULL, NULL)`, w.ws); err == nil {
		t.Error("a default with no cap was stored")
	}
}

func TestEveryAdmissionRemovesExpiredReservationsEvenOfPeopleWithNoCap(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.exec(`INSERT INTO usage_budget_reservations (workspace_id, user_id, amount, expires_at) VALUES (?, ?, 5, ?)`,
		w.ws, w.ann, w.now.Add(-time.Minute).Format(timeFormat))
	w.exec(`INSERT INTO usage_budget_reservations (workspace_id, user_id, amount, expires_at) VALUES (?, ?, 5, ?)`,
		w.other, w.ann, w.now.Add(time.Hour).Format(timeFormat))
	if res, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey)); err != nil || res != nil {
		t.Fatal(res, err)
	}
	if got := w.reservations(); got != 1 {
		t.Errorf("%d reservations left, want only the live one", got)
	}
}

func TestATurnBoundBeyondAWholeNumberIsRefusedNotWrapped(t *testing.T) {
	if _, err := amountOf(new(big.Int).Lsh(big.NewInt(1), 70)); err == nil {
		t.Error("a bound beyond int64 was accepted")
	}
	if n, err := amountOf(big.NewInt(7)); err != nil || n != 7 {
		t.Errorf("amountOf(7) = %d, %v", n, err)
	}
}

func (w *world) unknownHold() *Reservation {
	w.t.Helper()
	res, err := w.svc.Reserve(context.Background(), w.turn(usage.FundingWorkspaceKey))
	if err != nil {
		w.t.Fatal(err)
	}
	res.Unknown(context.Background())
	return res
}

func (w *world) held(r *Reservation) bool {
	return w.scalar(`SELECT count(*) FROM usage_budget_reservations WHERE id = ?`, r.id) == 1
}

func TestRecentUnknownOutcomesAreAllKeptWhateverTheirNumber(t *testing.T) {
	w := newWorld(t)
	w.cap("100")
	var held []*Reservation
	for i := 0; i < MaxUnknownOutcomes+1; i++ {
		held = append(held, w.unknownHold())
		w.now = w.now.Add(time.Minute)
	}
	if got := w.reservations(); got != MaxUnknownOutcomes+1 {
		t.Fatalf("%d reservations held, want all %d: each turn may still be running", got, MaxUnknownOutcomes+1)
	}
	for i, r := range held {
		if !w.held(r) {
			t.Errorf("unknown outcome %d admitted a minute apart was evicted inside the grace period", i)
		}
	}
}

func TestUnknownOutcomesPastTheGraceHoldAtMostTheNewestFewBounds(t *testing.T) {
	w := newWorld(t)
	w.cap("100")
	var held []*Reservation
	for i := 0; i < MaxUnknownOutcomes+1; i++ {
		held = append(held, w.unknownHold())
	}
	w.now = w.now.Add(UnknownGrace + time.Minute)
	held[len(held)-1].Unknown(context.Background())
	if got := w.reservations(); got != MaxUnknownOutcomes {
		t.Fatalf("%d reservations held after the grace period, want %d", got, MaxUnknownOutcomes)
	}
	if w.held(held[0]) {
		t.Error("the oldest unknown outcome was kept after the grace period")
	}
	for _, r := range held[1:] {
		if !w.held(r) {
			t.Error("a newer unknown outcome was evicted instead of the oldest")
		}
	}
}

func TestUnknownOutcomesNeverTouchAnotherPersonsOrAKnownReservation(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("100")
	if err := w.svc.SetCap(ctx, w.ws, w.ann, &w.ann, "100"); err != nil {
		t.Fatal(err)
	}
	running, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	if err != nil {
		t.Fatal(err)
	}
	annTurn := w.turn(usage.FundingWorkspaceKey)
	annTurn.User = w.ann
	annUnknown, err := w.svc.Reserve(ctx, annTurn)
	if err != nil {
		t.Fatal(err)
	}
	annUnknown.Unknown(ctx)
	var last *Reservation
	for i := 0; i < MaxUnknownOutcomes+1; i++ {
		last = w.unknownHold()
	}
	w.now = w.now.Add(UnknownGrace + time.Minute)
	last.Unknown(ctx)
	if got := w.scalar(`SELECT count(*) FROM usage_budget_reservations WHERE user_id = ? AND unknown = 1`, w.bob); got != MaxUnknownOutcomes {
		t.Fatalf("%d unknown outcomes of the person held, want %d", got, MaxUnknownOutcomes)
	}
	if !w.held(running) {
		t.Error("a reservation of a turn that was admitted for certain was trimmed")
	}
	if !w.held(annUnknown) {
		t.Error("another person's unknown outcome was trimmed")
	}
}

func TestAStaleHandleNeverTouchesANewerRowThatReusedItsID(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(w *world, stale *Reservation) (ws, user int64, token string){
		"another token":     func(w *world, stale *Reservation) (int64, int64, string) { return stale.workspace, stale.user, "newer" },
		"another person":    func(w *world, stale *Reservation) (int64, int64, string) { return stale.workspace, w.ann, stale.token },
		"another workspace": func(w *world, stale *Reservation) (int64, int64, string) { return w.other, stale.user, stale.token },
	}
	for name, newer := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.cap("100")
			first, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
			if err != nil {
				t.Fatal(err)
			}
			first.Release(ctx)
			ws, user, token := newer(w, first)
			w.exec(`INSERT INTO usage_budget_reservations (id, workspace_id, user_id, amount, expires_at, token) VALUES (?, ?, ?, 1, '2999-01-01T00:00:00.000Z', ?)`,
				first.id, ws, user, token)
			handle := func() *Reservation {
				return &Reservation{s: w.svc, id: first.id, workspace: first.workspace, user: first.user, token: first.token}
			}
			handle().Unknown(ctx)
			if got := w.scalar(`SELECT count(*) FROM usage_budget_reservations WHERE id = ? AND unknown = 0`, first.id); got != 1 {
				t.Error("a stale handle marked a newer row as an unknown outcome")
			}
			handle().Release(ctx)
			if got := w.scalar(`SELECT count(*) FROM usage_budget_reservations WHERE id = ?`, first.id); got != 1 {
				t.Error("a stale handle released a newer row")
			}
		})
	}
}

func TestAReleasedReservationIsNotReleasedOrMarkedTwice(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.cap("100")
	first, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	if err != nil {
		t.Fatal(err)
	}
	first.Release(ctx)
	w.exec(`INSERT INTO usage_budget_reservations (id, workspace_id, user_id, amount, expires_at) VALUES (?, ?, ?, 1, '2999-01-01T00:00:00.000Z')`, first.id, w.ws, w.bob)
	first.Release(ctx)
	first.Unknown(ctx)
	if got := w.scalar(`SELECT count(*) FROM usage_budget_reservations WHERE id = ? AND unknown = 0`, first.id); got != 1 {
		t.Error("a second release or mark touched a row that is no longer this reservation's")
	}
}

func TestAnOverviewOfMoreThanTheMemberListLimitSaysItWasCut(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if out, err := w.svc.Overview(ctx, w.ws); err != nil || out.Truncated || len(out.People) != 2 {
		t.Fatalf("a small workspace: %+v, %v", out, err)
	}
	w.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO users (email, name, password_hash) SELECT 'm' || i || '@example.com', 'M' || i, 'x' FROM n`, maxMembers)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) SELECT ?, id, 'member' FROM users WHERE email LIKE 'm%@example.com'`, w.ws)
	out, err := w.svc.Overview(ctx, w.ws)
	if err != nil || !out.Truncated || len(out.People) != maxMembers {
		t.Fatalf("overview truncated = %v with %d people, %v, want a cut list that says so", out.Truncated, len(out.People), err)
	}
	w.exec(`DELETE FROM memberships WHERE user_id IN (SELECT id FROM users WHERE email LIKE 'm%@example.com' ORDER BY id LIMIT 2)`)
	if out, err = w.svc.Overview(ctx, w.ws); err != nil || out.Truncated || len(out.People) != maxMembers {
		t.Fatalf("overview of exactly the limit: truncated = %v with %d people, %v", out.Truncated, len(out.People), err)
	}
}

func TestAnOverviewShowsAnExemptedPersonAsUnlimitedWithNoEffectiveCap(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if err := w.svc.SetCap(ctx, w.ws, w.ann, nil, "5"); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.SetUnlimited(ctx, w.ws, w.ann, w.bob); err != nil {
		t.Fatal(err)
	}
	out, err := w.svc.Overview(ctx, w.ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range out.People {
		switch p.User {
		case w.bob:
			if !p.Unlimited || p.Cap != nil || p.EffectiveCap != nil {
				t.Errorf("bob = %+v, want unlimited with no cap", p)
			}
		case w.ann:
			if p.Unlimited || p.Cap != nil || p.EffectiveCap == nil || *p.EffectiveCap != "5" {
				t.Errorf("ann = %+v, want the default", p)
			}
		}
	}
	mine, err := w.svc.Mine(ctx, w.ws, w.bob)
	if err != nil || mine.Cap != nil || mine.Remaining != nil {
		t.Errorf("bob's own view = %+v, %v, want no cap", mine, err)
	}
}

func TestATurnThatRunsTakesOverItsOwnReservation(t *testing.T) {
	w := newWorld(t)
	w.cap("5")
	ctx := context.Background()
	turn := w.turn(usage.FundingWorkspaceCLIAccount)
	turn.ID = "c1-t1"
	first, err := w.svc.Reserve(ctx, turn)
	if err != nil || first == nil {
		t.Fatalf("reserve = %+v, %v", first, err)
	}
	w.spent(w.ws, w.bob, w.svc.now().UTC().Format(dayFormat), "claude", "sonnet", usage.FundingWorkspaceCLIAccount, 50_000_000)
	other := turn
	other.ID = "c1-t2"
	if _, err := w.svc.Reserve(ctx, other); err == nil {
		t.Fatal("another turn was admitted over the cap")
	}
	none, err := w.svc.Reserve(ctx, Turn{Workspace: w.ws, User: w.bob, ID: "c1-t2", AlreadyRuns: true})
	if err != nil || none != nil {
		t.Fatalf("a turn with no reservation took over %+v, %v", none, err)
	}
	again, err := w.svc.Reserve(ctx, Turn{Workspace: w.ws, User: w.bob, ID: "c1-t1", AlreadyRuns: true})
	if err != nil || again == nil || w.reservations() != 1 {
		t.Fatalf("taking over = %+v, %v with %d reservations", again, err, w.reservations())
	}
	first.Release(ctx)
	if n := w.reservations(); n != 1 {
		t.Fatalf("the earlier holder released what the turn has now: %d left", n)
	}
	again.Release(ctx)
	if n := w.reservations(); n != 0 {
		t.Fatalf("%d reservations left", n)
	}
}

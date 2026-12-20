package usageinvoices

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/usage"
	"taskto.ai/taskto/internal/usageprices"
)

type world struct {
	t      *testing.T
	db     *sql.DB
	svc    *Service
	prices *usageprices.Service
	now    time.Time
	ws     int64
	other  int64
	ann    int64
	bob    int64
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
	w.prices = usageprices.New(d).WithClock(clock)
	w.svc = New(d, w.prices).WithClock(clock)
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
	one, two := "1", "2"
	_, err := w.prices.Replace(context.Background(), ws, w.ann, usageprices.Change{
		Currency: "USD", EffectiveFrom: "2025-01-01",
		Prices: []usageprices.Price{{Engine: "claude", Model: "sonnet", Input: &one, Output: &two}, {Engine: "codex", Model: "gpt", Input: &one, Output: &two}},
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

func (w *world) spent(ws int64, user *int64, day, engine, model, funding string, input int64) {
	w.t.Helper()
	w.exec(`INSERT INTO agent_usage_daily
		(user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
		 input_partial, output_partial, cache_read_partial, cache_write_partial, turns)
		VALUES (?, ?, ?, 'cli', ?, ?, ?, ?, 0, 0, 0, 0, 0, 0, 0, 1)`, user, ws, day, engine, model, funding, input)
}

func (w *world) spentWithNoPerson(ws int64, day, engine, model, funding string, input int64) {
	w.t.Helper()
	w.exec(`INSERT INTO agent_usage_daily
		(user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
		 input_partial, output_partial, cache_read_partial, cache_write_partial, turns)
		VALUES (NULL, ?, ?, 'embeddings', ?, ?, ?, ?, 0, 0, 0, 0, 0, 0, 0, 1)`, ws, day, engine, model, funding, input)
}

func (w *world) report(ws int64, from, to string) Report {
	w.t.Helper()
	r, err := w.svc.Report(context.Background(), ws, from, to)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *world) row(ws int64, month, engine string) Row {
	w.t.Helper()
	for _, r := range w.report(ws, month, month).Rows {
		if r.Engine == engine {
			return r
		}
	}
	w.t.Fatalf("no row for %s %s", month, engine)
	return Row{}
}

func code(t *testing.T, err error) apierr.Code {
	t.Helper()
	var api *apierr.Error
	if !errors.As(err, &api) {
		t.Fatalf("err = %v, want an api error", err)
	}
	return api.Code
}

func TestUsageOnTheLastAndFirstDayOfAdjacentUTCMonthsLandsInTheRightMonth(t *testing.T) {
	w := newWorld(t)
	w.spent(w.ws, &w.bob, "2026-11-30", "claude", "sonnet", "workspace_key", 1_000_000)
	w.spent(w.ws, &w.bob, "2026-12-01", "claude", "sonnet", "workspace_key", 3_000_000)
	w.spent(w.ws, &w.bob, "2026-12-31", "claude", "sonnet", "workspace_cli_account", 5_000_000)
	w.spent(w.ws, &w.bob, "2027-01-01", "claude", "sonnet", "workspace_key", 9_000_000)
	w.now = time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	for month, want := range map[string]string{"2026-11": "1", "2026-12": "8", "2027-01": "9"} {
		if got := w.row(w.ws, month, "claude"); got.EstimatedCost != want {
			t.Errorf("%s estimate = %s, want %s", month, got.EstimatedCost, want)
		}
	}
}

func TestOnlyWorkspaceFundedUsageIsInTheEstimateAndUnknownFundingIsShownApart(t *testing.T) {
	w := newWorld(t)
	w.spent(w.ws, &w.bob, "2026-12-05", "claude", "sonnet", "workspace_key", 2_000_000)
	w.spent(w.ws, &w.bob, "2026-12-05", "claude", "sonnet", "personal_provider", 50_000_000)
	w.spent(w.ws, &w.bob, "2026-12-05", "claude", "sonnet", "personal_cli_login", 50_000_000)
	w.spent(w.ws, &w.bob, "2026-12-05", "claude", "sonnet", "paired_computer", 50_000_000)
	w.spent(w.ws, &w.bob, "2026-12-05", "claude", "sonnet", "", 50_000_000)
	w.spentWithNoPerson(w.ws, "2026-12-06", "claude", "sonnet", "workspace_key", 1_000_000)
	w.spent(w.ws, &w.bob, "2026-12-05", "codex", "gpt", "personal_cli_login", 50_000_000)
	got := w.row(w.ws, "2026-12", "claude")
	if got.EstimatedCost != "3" || got.PricedTurns != 2 || got.UnknownFundingTurns != 1 || got.UnpricedTurns != 0 || got.LowerBound {
		t.Fatalf("row = %+v", got)
	}
	for _, r := range w.report(w.ws, "2026-12", "2026-12").Rows {
		if r.Engine == "codex" {
			t.Errorf("an engine with only own-account usage is listed: %+v", r)
		}
	}
}

func TestAnEstimateWithUnpricedTurnsIsALowerBoundNeverZeroCosted(t *testing.T) {
	w := newWorld(t)
	w.spent(w.ws, &w.bob, "2026-12-05", "claude", "sonnet", "workspace_key", 2_000_000)
	w.spent(w.ws, &w.bob, "2026-12-05", "claude", "mystery", "workspace_key", 9_000_000)
	if _, err := w.svc.Set(context.Background(), w.ws, w.ann, "2026-12", "claude", "10"); err != nil {
		t.Fatal(err)
	}
	got := w.row(w.ws, "2026-12", "claude")
	if !got.LowerBound || got.UnpricedTurns != 1 || got.PricedTurns != 1 || got.EstimatedCost != "2" || got.Difference == nil || *got.Difference != "8" {
		t.Fatalf("row = %+v", got)
	}
}

func TestTheDifferenceIsExactAndSigned(t *testing.T) {
	w := newWorld(t)
	w.spent(w.ws, &w.bob, "2026-12-05", "claude", "sonnet", "workspace_key", 2_000_001)
	row, err := w.svc.Set(context.Background(), w.ws, w.ann, "2026-12", "claude", "2.000001")
	if err != nil {
		t.Fatal(err)
	}
	if row.EstimatedCost != "2.000001" || row.Difference == nil || *row.Difference != "0" || row.Invoice == nil || row.Invoice.Amount != "2.000001" || row.Invoice.Currency != "USD" {
		t.Fatalf("row = %+v", row)
	}
	row, err = w.svc.Set(context.Background(), w.ws, w.ann, "2026-12", "claude", "0.5")
	if err != nil {
		t.Fatal(err)
	}
	if row.Difference == nil || *row.Difference != "-1.500001" {
		t.Fatalf("difference = %v", row.Difference)
	}
}

func TestAnInvoiceWithNoUsageAndUsageWithNoInvoiceAreBothListed(t *testing.T) {
	w := newWorld(t)
	w.spent(w.ws, &w.bob, "2026-12-05", "claude", "sonnet", "workspace_key", 1_000_000)
	if _, err := w.svc.Set(context.Background(), w.ws, w.ann, "2026-11", "codex", "4"); err != nil {
		t.Fatal(err)
	}
	rows := w.report(w.ws, "2026-11", "2026-12").Rows
	if len(rows) != 2 || rows[0].Month != "2026-12" || rows[0].Invoice != nil || rows[0].Difference != nil || rows[1].Engine != "codex" || *rows[1].Difference != "4" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestAnInvoiceInAnotherCurrencyShowsAMismatchAndNoDifference(t *testing.T) {
	w := newWorld(t)
	w.spent(w.ws, &w.bob, "2026-12-05", "claude", "sonnet", "workspace_key", 1_000_000)
	w.exec(`INSERT INTO usage_invoices (workspace_id, month, engine, currency, amount_micro) VALUES (?, '2026-12', 'claude', 'EUR', 5000000)`, w.ws)
	got := w.row(w.ws, "2026-12", "claude")
	if !got.CurrencyMismatch || got.Difference != nil || got.Invoice == nil || got.Invoice.Currency != "EUR" {
		t.Fatalf("row = %+v", got)
	}
}

func TestAnInvoiceNeedsAPriceTable(t *testing.T) {
	w := newWorld(t)
	third := w.scalar(`INSERT INTO workspaces (name) VALUES ('Three') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, third, w.ann)
	_, err := w.svc.Set(context.Background(), third, w.ann, "2026-12", "claude", "5")
	if got := code(t, err); got != apierr.CodeUsageInvoiceNoPrices {
		t.Fatalf("code = %s", got)
	}
	if n := w.scalar(`SELECT count(*) FROM usage_invoices`) + w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_invoice_changed'`); n != 0 {
		t.Fatalf("%d rows after a refused save", n)
	}
}

func TestInvalidInputIsRefusedAndRecordsNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for name, c := range map[string]struct {
		month, engine, amount string
		want                  apierr.Code
	}{
		"a float":          {"2026-12", "claude", "1e3", apierr.CodeUsageInvoiceAmount},
		"seven decimals":   {"2026-12", "claude", "1.0000001", apierr.CodeUsageInvoiceAmount},
		"negative":         {"2026-12", "claude", "-1", apierr.CodeUsageInvoiceAmount},
		"empty":            {"2026-12", "claude", "", apierr.CodeUsageInvoiceAmount},
		"too large":        {"2026-12", "claude", "1000001", apierr.CodeUsageInvoiceAmount},
		"the future":       {"2027-01", "claude", "1", apierr.CodeUsageInvoiceMonth},
		"before retention": {"2025-01", "claude", "1", apierr.CodeUsageInvoiceMonth},
		"a day":            {"2026-12-01", "claude", "1", apierr.CodeUsageInvoiceMonth},
		"month thirteen":   {"2026-13", "claude", "1", apierr.CodeUsageInvoiceMonth},
		"no engine":        {"2026-12", "", "1", apierr.CodeUsageInvoiceEngine},
		"a padded engine":  {"2026-12", " claude", "1", apierr.CodeUsageInvoiceEngine},
		"a long engine":    {"2026-12", strings.Repeat("e", 65), "1", apierr.CodeUsageInvoiceEngine},
		"a line break":     {"2026-12", "cl\naude", "1", apierr.CodeUsageInvoiceEngine},
	} {
		_, err := w.svc.Set(ctx, w.ws, w.ann, c.month, c.engine, c.amount)
		if err == nil || code(t, err) != c.want {
			t.Errorf("%s: err = %v, want %s", name, err, c.want)
		}
	}
	if n := w.scalar(`SELECT count(*) FROM usage_invoices`) + w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_invoice_changed'`); n != 0 {
		t.Fatalf("%d rows after refused saves", n)
	}
}

func TestTheRangeIsAtMostTwelveMonthsNotFutureNorOlderThanTheUsageKept(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for _, c := range [][2]string{{"2026-12", "2026-11"}, {"2025-12", "2026-12"}, {"2026-12", "2027-01"}, {"2025-01", "2025-02"}, {"2026-1", ""}, {"x", ""}} {
		if _, err := w.svc.Report(ctx, w.ws, c[0], c[1]); err == nil || code(t, err) != apierr.CodeUsageInvoiceRange {
			t.Errorf("%v: err = %v", c, err)
		}
	}
	r, err := w.svc.Report(ctx, w.ws, "2026-01", "2026-12")
	if err != nil || r.From != "2026-01" || r.To != "2026-12" || r.Rows == nil {
		t.Fatalf("twelve months = %+v, %v", r, err)
	}
	if r, err = w.svc.Report(ctx, w.ws, "", ""); err != nil || r.From != "2026-10" || r.To != "2026-12" {
		t.Fatalf("default range = %+v, %v", r, err)
	}
}

func TestSavingChangingAndClearingAnInvoiceIsAuditedWithoutTheAmount(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for _, amount := range []string{"123.456789", "7.5"} {
		if _, err := w.svc.Set(ctx, w.ws, w.ann, "2026-12", "provider-probe-1", amount); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.svc.Clear(ctx, w.ws, w.ann, "2026-12", "provider-probe-1"); err != nil {
		t.Fatal(err)
	}
	if got := w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_invoice_changed' AND workspace_id = ? AND actor_id = ?`, w.ws, w.ann); got != 3 {
		t.Fatalf("%d audit rows, want 3", got)
	}
	var first, last string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'usage_invoice_changed' ORDER BY id LIMIT 1`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'usage_invoice_changed' ORDER BY id DESC LIMIT 1`).Scan(&last); err != nil {
		t.Fatal(err)
	}
	if first != `{"cleared":false,"currency":"USD","month":"2026-12"}` || last != `{"cleared":true,"currency":"USD","month":"2026-12"}` {
		t.Fatalf("details = %s and %s", first, last)
	}
	audittest.NoSecrets(t, w.db, map[string]string{"an amount": "123.456789", "an engine": "provider-probe-1"})
	err := w.svc.Clear(ctx, w.ws, w.ann, "2026-12", "provider-probe-1")
	if got := code(t, err); got != apierr.CodeUsageInvoiceNotFound {
		t.Fatalf("code = %s", got)
	}
	if got := w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_invoice_changed'`); got != 3 {
		t.Fatalf("a refused clear recorded an event: %d", got)
	}
}

func TestAnInvoiceOfOneWorkspaceIsNeverSeenOrChangedFromAnother(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.spent(w.ws, &w.bob, "2026-12-05", "claude", "sonnet", "workspace_key", 1_000_000)
	if _, err := w.svc.Set(ctx, w.ws, w.ann, "2026-12", "claude", "9"); err != nil {
		t.Fatal(err)
	}
	if rows := w.report(w.other, "2026-12", "2026-12").Rows; len(rows) != 0 {
		t.Fatalf("workspace two sees %+v", rows)
	}
	if err := w.svc.Clear(ctx, w.other, w.ann, "2026-12", "claude"); err == nil || code(t, err) != apierr.CodeUsageInvoiceNotFound {
		t.Fatalf("workspace two cleared workspace one's invoice: %v", err)
	}
	if got := w.row(w.ws, "2026-12", "claude"); got.Invoice == nil || got.Invoice.Amount != "9" {
		t.Fatalf("row = %+v", got)
	}
}

func TestAWorkspaceKeepsAtMostAThousandInvoices(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for i := 0; i < MaxInvoices; i++ {
		w.exec(`INSERT INTO usage_invoices (workspace_id, month, engine, currency, amount_micro) VALUES (?, '2026-12', ?, 'USD', 1)`, w.ws, fmt.Sprintf("engine-%d", i))
	}
	_, err := w.svc.Set(ctx, w.ws, w.ann, "2026-12", "one-more", "1")
	if got := code(t, err); got != apierr.CodeUsageInvoiceLimit {
		t.Fatalf("code = %s", got)
	}
	if _, err := w.svc.Set(ctx, w.ws, w.ann, "2026-12", "engine-7", "2"); err != nil {
		t.Fatalf("changing one of the thousand: %v", err)
	}
	if _, err := w.db.Exec(`INSERT INTO usage_invoices (workspace_id, month, engine, currency, amount_micro) VALUES (?, '2026-11', 'x', 'USD', 1)`, w.ws); err == nil {
		t.Fatal("the schema accepted a 1001st invoice")
	}
	if _, err := w.svc.Set(ctx, w.other, w.ann, "2026-12", "one-more", "1"); err != nil {
		t.Fatalf("another workspace is held by the first's count: %v", err)
	}
}

func TestDeletingAWorkspaceRemovesItsInvoices(t *testing.T) {
	w := newWorld(t)
	if _, err := w.svc.Set(context.Background(), w.ws, w.ann, "2026-12", "claude", "1"); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.ws)
	if got := w.scalar(`SELECT count(*) FROM usage_invoices`); got != 0 {
		t.Fatalf("%d invoices left", got)
	}
}

func TestAnInvoiceNeverChangesWhatTheSpendingCapsAdmit(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	gate := budgets.New(w.db, w.prices).WithClock(func() time.Time { return w.now })
	if err := gate.SetCap(ctx, w.ws, w.ann, &w.bob, "3"); err != nil {
		t.Fatal(err)
	}
	w.spent(w.ws, &w.bob, "2026-12-05", "claude", "sonnet", "workspace_key", 2_000_000)
	turn := budgets.Turn{Workspace: w.ws, User: w.bob, Engine: "claude", Model: "sonnet", Funding: usage.FundingWorkspaceKey}
	admit := func() error {
		res, err := gate.Reserve(ctx, turn)
		res.Release(ctx)
		return err
	}
	before := admit()
	for _, step := range []func() error{
		func() error { _, err := w.svc.Set(ctx, w.ws, w.ann, "2026-12", "claude", "1000"); return err },
		func() error { _, err := w.svc.Set(ctx, w.ws, w.ann, "2026-12", "claude", "0"); return err },
		func() error { return w.svc.Clear(ctx, w.ws, w.ann, "2026-12", "claude") },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
		if after := admit(); (before == nil) != (after == nil) {
			t.Fatalf("admission changed from %v to %v", before, after)
		}
	}
	w.spent(w.ws, &w.bob, "2026-12-06", "claude", "sonnet", "workspace_key", 2_000_000)
	if _, err := w.svc.Set(ctx, w.ws, w.ann, "2026-12", "claude", "1000"); err != nil {
		t.Fatal(err)
	}
	if _, ok := budgets.AsExceeded(admit()); !ok {
		t.Fatal("a person over the cap was admitted after an invoice was saved")
	}
}

func TestAnAdminDemotedBeforeTheWriteChangesNoInvoice(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, err := w.svc.Set(ctx, w.ws, w.ann, "2026-12", "claude", "9"); err != nil {
		t.Fatal(err)
	}
	w.exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, w.ws, w.ann)
	if _, err := w.svc.Set(ctx, w.ws, w.ann, "2026-12", "claude", "10"); code(t, err) != apierr.CodeAdminOnly {
		t.Fatalf("a demoted admin saved an invoice: %v", err)
	}
	if err := w.svc.Clear(ctx, w.ws, w.ann, "2026-12", "claude"); code(t, err) != apierr.CodeAdminOnly {
		t.Fatalf("a demoted admin cleared an invoice: %v", err)
	}
	if err := w.svc.Clear(ctx, w.ws, w.bob, "2026-12", "claude"); code(t, err) != apierr.CodeAdminOnly {
		t.Fatalf("a member cleared an invoice: %v", err)
	}
	if got := w.row(w.ws, "2026-12", "claude"); got.Invoice == nil || got.Invoice.Amount != "9" {
		t.Fatalf("row = %+v", got)
	}
	if got := w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_invoice_changed'`); got != 1 {
		t.Fatalf("refused writes recorded events: %d", got)
	}
}

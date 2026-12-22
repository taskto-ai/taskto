package usageprices

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

type world struct {
	t   *testing.T
	db  *sql.DB
	svc *Service
	now time.Time
	ws  int64
	ann int64
	bob int64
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
	w.svc = New(d).WithClock(func() time.Time { return w.now })
	if _, err := w.svc.WithDefaults(nil); err != nil {
		t.Fatal(err)
	}
	w.ann = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('ann@example.com', 'Ann', 'x') RETURNING id`)
	w.bob = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'Bob', 'x') RETURNING id`)
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, w.ann)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.bob)
	return w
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

type use struct {
	user    int64
	source  string
	day     string
	engine  string
	model   string
	input   *int64
	output  *int64
	cacheR  *int64
	cacheW  *int64
	turns   int64
	funding string
	partial [4]bool
	noUser  bool
}

func n(v int64) *int64 { return &v }

func s(v string) *string { return &v }

func (w *world) usage(u use) {
	w.t.Helper()
	if err := w.record(u); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) record(u use) error {
	if u.engine == "" {
		u.engine = "openai"
	}
	if u.source == "" {
		u.source = "agent"
	}
	if u.turns == 0 {
		u.turns = 1
	}
	if u.user == 0 {
		u.user = w.bob
	}
	var user any = u.user
	if u.noUser {
		user = nil
	}
	_, err := w.db.Exec(`INSERT INTO agent_usage_daily
		(user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
		 input_partial, output_partial, cache_read_partial, cache_write_partial, turns)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		user, w.ws, u.day, u.source, u.engine, u.model, u.funding, u.input, u.output, u.cacheR, u.cacheW,
		u.partial[0], u.partial[1], u.partial[2], u.partial[3], u.turns)
	return err
}

func (w *world) put(version int64, effective string, prices ...Price) (Table, error) {
	return w.svc.Replace(context.Background(), w.ws, w.ann, Change{Version: version, Currency: "USD", EffectiveFrom: effective, Prices: append([]Price{}, prices...)})
}

func (w *world) estimate() Estimate {
	w.t.Helper()
	e, err := w.svc.Estimate(context.Background(), w.ws, "2026-11", "2026-12")
	if err != nil {
		w.t.Fatal(err)
	}
	return e
}

func (w *world) audits() int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_prices_changed'`)
}

func code(err error) apierr.Code {
	var api *apierr.Error
	if errors.As(err, &api) {
		return api.Code
	}
	return ""
}

func gpt(input, output string) Price {
	return Price{Engine: "openai", Model: "gpt-x", Input: s(input), Output: s(output)}
}

func personCost(t *testing.T, e Estimate, user int64, month string) Person {
	t.Helper()
	for _, p := range e.People {
		if p.User != nil && *p.User == user && p.Month == month {
			return p
		}
	}
	t.Fatalf("no row for user %d in %s: %+v", user, month, e.People)
	return Person{}
}

func TestAChangeMakesANewVersionAndPastEstimatesKeepTheirPrices(t *testing.T) {
	w := newWorld(t)
	w.now = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if _, err := w.put(0, "2026-12-01", gpt("1", "2")); err != nil {
		t.Fatal(err)
	}
	w.usage(use{day: "2026-12-05", model: "gpt-x", input: n(1_000_000), output: n(1_000_000)})
	w.usage(use{day: "2026-12-18", model: "gpt-x", input: n(1_000_000), output: n(1_000_000)})
	w.now = time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

	before := w.estimate()
	if got := personCost(t, before, w.bob, "2026-12").EstimatedCost; got != "6" {
		t.Fatalf("both days at version 1 = %s", got)
	}

	table, err := w.put(1, "2026-12-18", gpt("10", "20"))
	if err != nil || table.Version != 2 || len(table.History) != 2 {
		t.Fatalf("second version = %+v, %v", table, err)
	}
	after := w.estimate()
	if got := personCost(t, after, w.bob, "2026-12").EstimatedCost; got != "33" {
		t.Fatalf("Dec 5 at 3 and Dec 18 at 30 = %s", got)
	}

	old, err := w.svc.Table(context.Background(), w.ws, 1)
	if err != nil || old.Version != 1 || *old.Prices[0].Input != "1" || *old.Prices[0].Output != "2" {
		t.Fatalf("version 1 changed: %+v, %v", old, err)
	}
	if _, err := w.db.Exec(`UPDATE usage_prices SET input_micro = 5 WHERE workspace_id = ?`, w.ws); err == nil {
		t.Fatal("a stored price was edited in place")
	}
	if _, err := w.db.Exec(`UPDATE usage_price_versions SET effective_from = '2026-01-01' WHERE workspace_id = ?`, w.ws); err == nil {
		t.Fatal("a stored version was edited in place")
	}
	if w.audits() != 2 {
		t.Fatalf("%d audit rows for two versions", w.audits())
	}
}

func TestTheCostIsExactForLargeCounts(t *testing.T) {
	w := newWorld(t)
	if _, err := w.put(0, "2026-12-01",
		Price{Engine: "openai", Model: "gpt-x", Input: s("0.075"), Output: s("999999.999999"), CacheRead: s("0.000001"), CacheWrite: s("0")}); err != nil {
		t.Fatal(err)
	}
	w.usage(use{day: "2026-12-05", model: "gpt-x", input: n(1_000_000_007), output: n(0), cacheR: n(0), cacheW: n(5)})
	e := w.estimate()
	if got := personCost(t, e, w.bob, "2026-12").EstimatedCost; got != "75.000000525" {
		t.Fatalf("1,000,000,007 tokens at 0.075 per million = %s", got)
	}

	w.usage(use{user: w.ann, day: "2026-12-06", model: "gpt-x", input: n(0), output: n(9_000_000_000_000_000_000), cacheR: n(5_000_000_000_000_000_000), cacheW: n(0)})
	e = w.estimate()
	if got := personCost(t, e, w.ann, "2026-12").EstimatedCost; got != "8999999999996000000" {
		t.Fatalf("9e18 tokens at 999999.999999 plus 5e18 at 0.000001 = %s", got)
	}
	if e.EstimatedCost != "8999999999996000075.000000525" {
		t.Fatalf("workspace total = %s", e.EstimatedCost)
	}
	if e.UnpricedRows != 0 || e.UnpricedTurns != 0 {
		t.Fatalf("priced rows were counted as unpriced: %+v", e)
	}
}

func TestRowsWeCannotPriceAreUnpricedNeverZero(t *testing.T) {
	w := newWorld(t)
	if _, err := w.put(0, "2026-12-01",
		gpt("1", "2"),
		Price{Engine: "openai", Model: "empty"},
		Price{Engine: "openai", Model: "cached", Input: s("1"), Output: s("2"), CacheRead: s("0.1")},
	); err != nil {
		t.Fatal(err)
	}
	w.usage(use{day: "2026-12-02", model: "", input: n(100), output: n(100), turns: 2})
	w.usage(use{day: "2026-12-02", model: "mystery", input: n(100), output: n(100), turns: 3})
	w.usage(use{day: "2026-12-02", model: "empty", input: n(100), output: n(100), turns: 4})
	w.usage(use{day: "2026-12-03", model: "gpt-x", input: nil, output: n(100), turns: 5})
	w.usage(use{day: "2026-12-02", model: "gpt-x", engine: "other", input: n(100), output: n(100), turns: 6})
	w.usage(use{day: "2026-12-02", model: "cached", input: n(100), output: n(100), cacheR: nil, turns: 7})
	w.usage(use{day: "2026-12-04", model: "gpt-x", input: n(100), output: n(100), cacheW: n(50), turns: 8})
	w.usage(use{day: "2026-11-30", model: "gpt-x", input: n(100), output: n(100), turns: 9})

	e := w.estimate()
	if e.UnpricedRows != 8 || e.UnpricedTurns != 2+3+4+5+6+7+8+9 || e.PricedTurns != 0 || e.EstimatedCost != "0" {
		t.Fatalf("estimate = %+v", e)
	}
	reasons := map[Reason]int64{}
	for _, g := range e.Unpriced {
		reasons[g.Reason] += g.Rows
	}
	if reasons[UnknownModel] != 1 || reasons[UnpricedModel] != 5 || reasons[UnreportedCount] != 2 {
		t.Fatalf("reasons = %v (%+v)", reasons, e.Unpriced)
	}
	if dec := personCost(t, e, w.bob, "2026-12"); dec.UnpricedRows != 7 || dec.PricedTurns != 0 {
		t.Fatalf("december = %+v", dec)
	}
	nov := personCost(t, e, w.bob, "2026-11")
	if nov.UnpricedRows != 1 || nov.PricedTurns != 0 {
		t.Fatalf("a day before the first version was priced: %+v", nov)
	}
}

func TestOnlyTheRowsOfThisWorkspaceAreEstimated(t *testing.T) {
	w := newWorld(t)
	other := w.scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, other, w.bob)
	if _, err := w.put(0, "2026-12-01", gpt("1", "2")); err != nil {
		t.Fatal(err)
	}
	w.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, turns)
		VALUES (?, ?, '2026-12-03', 'agent', 'openai', 'gpt-x', '', 1000000, 0, 1)`, w.bob, other)
	e := w.estimate()
	if len(e.People) != 0 || e.EstimatedCost != "0" {
		t.Fatalf("another workspace's usage appears: %+v", e)
	}
	table, err := New(w.db).Table(context.Background(), other, 0)
	if err != nil || table.Version != 0 || len(table.Prices) != 0 {
		t.Fatalf("another workspace's table = %+v, %v", table, err)
	}
	if _, err := New(w.db).Table(context.Background(), other, 1); code(err) != apierr.CodeUsagePricesNotFound {
		t.Fatalf("another workspace's version 1 = %v", err)
	}
}

func TestAStaleVersionIsRefusedAndRecordsNothing(t *testing.T) {
	w := newWorld(t)
	if _, err := w.put(0, "", gpt("1", "2")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.put(0, "", gpt("3", "4")); code(err) != apierr.CodeUsagePricesChanged {
		t.Fatalf("a second first version = %v", err)
	}
	if _, err := w.put(5, "", gpt("3", "4")); code(err) != apierr.CodeUsagePricesChanged {
		t.Fatalf("a version from the future = %v", err)
	}
	if w.audits() != 1 || w.scalar(`SELECT count(*) FROM usage_price_versions`) != 1 {
		t.Fatalf("a refused change left rows: %d audits", w.audits())
	}
}

func TestInvalidChangesAreRefusedAndRecordNothing(t *testing.T) {
	w := newWorld(t)
	if _, err := w.put(0, "2026-12-18", gpt("1", "2")); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		change Change
		want   apierr.Code
	}{
		"unknown currency": {Change{Version: 1, Currency: "XXX", Prices: []Price{}}, apierr.CodeUsagePricesCurrency},
		"currency change":  {Change{Version: 1, Currency: "EUR", Prices: []Price{}}, apierr.CodeUsagePricesCurrencyFixed},
		"seven decimals":   {Change{Version: 1, Currency: "USD", Prices: []Price{gpt("0.1234567", "1")}}, apierr.CodeUsagePricesPrice},
		"negative":         {Change{Version: 1, Currency: "USD", Prices: []Price{gpt("-1", "1")}}, apierr.CodeUsagePricesPrice},
		"exponent":         {Change{Version: 1, Currency: "USD", Prices: []Price{gpt("1e3", "1")}}, apierr.CodeUsagePricesPrice},
		"too large":        {Change{Version: 1, Currency: "USD", Prices: []Price{gpt("1000000.000001", "1")}}, apierr.CodeUsagePricesPrice},
		"no model":         {Change{Version: 1, Currency: "USD", Prices: []Price{{Engine: "openai"}}}, apierr.CodeUsagePricesModel},
		"padded model":     {Change{Version: 1, Currency: "USD", Prices: []Price{{Engine: "openai", Model: " gpt"}}}, apierr.CodeUsagePricesModel},
		"duplicate":        {Change{Version: 1, Currency: "USD", Prices: []Price{gpt("1", "1"), gpt("2", "2")}}, apierr.CodeUsagePricesDuplicate},
		"in the past":      {Change{Version: 1, Currency: "USD", EffectiveFrom: "2026-12-17", Prices: []Price{}}, apierr.CodeUsagePricesEffective},
		"not a date":       {Change{Version: 1, Currency: "USD", EffectiveFrom: "tomorrow", Prices: []Price{}}, apierr.CodeUsagePricesEffective},
		"too far ahead":    {Change{Version: 1, Currency: "USD", EffectiveFrom: "2028-01-01", Prices: []Price{}}, apierr.CodeUsagePricesEffective},
	}
	for name, c := range cases {
		if _, err := w.svc.Replace(context.Background(), w.ws, w.ann, c.change); code(err) != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
	tooMany := make([]Price, MaxEntries+1)
	for i := range tooMany {
		tooMany[i] = Price{Engine: "openai", Model: "m" + strconv.Itoa(i)}
	}
	if _, err := w.svc.Replace(context.Background(), w.ws, w.ann, Change{Version: 1, Currency: "USD", Prices: tooMany}); code(err) != apierr.CodeUsagePricesLimit {
		t.Errorf("too many models: %v", err)
	}
	if w.audits() != 1 || w.scalar(`SELECT count(*) FROM usage_price_versions`) != 1 {
		t.Fatalf("a refused change left rows: %d audits", w.audits())
	}
}

func TestAFirstVersionMayBePricedBackAndALaterOneMayBeScheduled(t *testing.T) {
	w := newWorld(t)
	first, err := w.put(0, "2026-11-01", gpt("1", "2"))
	if err != nil || first.EffectiveFrom != "2026-11-01" {
		t.Fatalf("first = %+v, %v", first, err)
	}
	w.usage(use{day: "2026-11-15", model: "gpt-x", input: n(1_000_000), output: n(0)})
	if got := personCost(t, w.estimate(), w.bob, "2026-11").EstimatedCost; got != "1" {
		t.Fatalf("a back-dated first version priced November at %s", got)
	}
	if _, err := w.put(1, "2026-12-01", gpt("5", "5")); code(err) != apierr.CodeUsagePricesEffective {
		t.Fatalf("a version back-dated after the first one = %v", err)
	}
	later, err := w.put(1, "2026-12-25", gpt("5", "5"))
	if err != nil || later.EffectiveFrom != "2026-12-25" {
		t.Fatalf("later = %+v, %v", later, err)
	}
	w.usage(use{day: "2026-12-20", model: "gpt-x", input: n(1_000_000), output: n(0)})
	if got := personCost(t, w.estimate(), w.bob, "2026-12").EstimatedCost; got != "1" {
		t.Fatalf("a version that starts on Dec 25 priced Dec 20 at %s", got)
	}
}

func TestTheEstimateRangeIsChecked(t *testing.T) {
	w := newWorld(t)
	for name, r := range map[string][2]string{
		"order":      {"2026-12", "2026-11"},
		"format":     {"2026-1", "2026-12"},
		"too long":   {"2025-01", "2026-12"},
		"to garbage": {"2026-11", "soon"},
	} {
		if _, err := w.svc.Estimate(context.Background(), w.ws, r[0], r[1]); code(err) != apierr.CodeUsageRangeInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	e, err := w.svc.Estimate(context.Background(), w.ws, "", "")
	if err != nil || e.From != "2026-10" || e.To != "2026-12" {
		t.Fatalf("default range = %+v, %v", e, err)
	}
}

func TestCacheReadsAreChargedOnceWhereTheEngineCountsThemInItsInput(t *testing.T) {
	cached := Price{Engine: "", Model: "m", Input: s("1"), Output: s("0"), CacheRead: s("0.1"), CacheWrite: s("0")}
	cases := []struct {
		name   string
		source string
		engine string
		cacheR int64
		want   string
	}{
		{"antigravity counts cache reads in its input", "cli", "antigravity", 8_000_000, "2.8"},
		{"codex counts cached input in its input", "cli", "codex", 8_000_000, "2.8"},
		{"claude code counts them apart", "cli", "claude", 8_000_000, "10.8"},
		{"opencode counts them apart", "cli", "opencode", 8_000_000, "10.8"},
		{"the sidecar counts them apart even under a codex provider name", "agent", "codex", 8_000_000, "10.8"},
		{"no cache reads", "cli", "codex", 0, "10"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			price := cached
			price.Engine = c.engine
			if _, err := w.put(0, "2026-12-01", price); err != nil {
				t.Fatal(err)
			}
			w.usage(use{source: c.source, engine: c.engine, day: "2026-12-05", model: "m", input: n(10_000_000), output: n(0), cacheR: n(c.cacheR), cacheW: n(0)})
			e := w.estimate()
			if got := personCost(t, e, w.bob, "2026-12").EstimatedCost; got != c.want || e.UnpricedRows != 0 {
				t.Fatalf("cost = %s with %d unpriced, want %s", got, e.UnpricedRows, c.want)
			}
		})
	}
}

func TestCountsThatCannotBeSplitAreUnpricedNeverGuessed(t *testing.T) {
	w := newWorld(t)
	if _, err := w.put(0, "2026-12-01", Price{Engine: "codex", Model: "m", Input: s("1"), Output: s("0"), CacheRead: s("0.1")}); err != nil {
		t.Fatal(err)
	}
	w.usage(use{source: "cli", engine: "codex", day: "2026-12-02", model: "m", input: n(100), output: n(0), cacheR: n(200), turns: 2})
	w.usage(use{source: "cli", engine: "codex", day: "2026-12-03", model: "m", input: n(100), output: n(0), cacheR: n(50), turns: 3, partial: [4]bool{false, false, true, false}})
	w.usage(use{source: "cli", engine: "codex", day: "2026-12-04", model: "m", input: n(100), output: n(0), cacheR: n(50), turns: 4, partial: [4]bool{true, false, false, false}})
	e := w.estimate()
	if e.PricedRows != 0 || e.UnpricedRows != 3 || e.UnpricedTurns != 9 {
		t.Fatalf("estimate = %+v", e)
	}
	for _, g := range e.Unpriced {
		if g.Reason != UnreportedCount {
			t.Fatalf("group = %+v", g)
		}
	}
}

func TestADayWhereOnlySomeTurnsReportedACountIsPartlyUnpriced(t *testing.T) {
	w := newWorld(t)
	if _, err := w.put(0, "2026-12-01",
		Price{Engine: "openai", Model: "gpt-x", Input: s("1"), Output: s("1"), CacheWrite: s("1")},
		Price{Engine: "openai", Model: "no-write-price", Input: s("1"), Output: s("1")},
	); err != nil {
		t.Fatal(err)
	}
	w.usage(use{day: "2026-12-05", model: "gpt-x", input: n(1_000_000), output: n(0), cacheW: n(1_000_000), turns: 2, partial: [4]bool{false, false, false, true}})
	w.usage(use{day: "2026-12-06", model: "gpt-x", input: n(1_000_000), output: n(0), cacheW: n(1_000_000), turns: 2})
	w.usage(use{day: "2026-12-07", model: "no-write-price", input: n(1_000_000), output: n(0), turns: 2, partial: [4]bool{false, false, true, true}})
	e := w.estimate()
	if e.UnpricedRows != 1 || e.UnpricedTurns != 2 || e.PricedRows != 2 || e.EstimatedCost != "3" {
		t.Fatalf("estimate = %+v", e)
	}
	if len(e.Unpriced) != 1 || e.Unpriced[0].Reason != UnreportedCount {
		t.Fatalf("unpriced = %+v", e.Unpriced)
	}
}

func TestUsageWithNoUserIsItsOwnWorkspaceBucket(t *testing.T) {
	w := newWorld(t)
	w.exec(`DROP TABLE agent_usage_daily`)
	w.exec(`CREATE TABLE agent_usage_daily (
		user_id INTEGER, workspace_id INTEGER NOT NULL, day TEXT NOT NULL, source TEXT NOT NULL, engine TEXT NOT NULL,
		model TEXT NOT NULL DEFAULT '', funding TEXT NOT NULL DEFAULT '', input_tokens INTEGER, output_tokens INTEGER,
		cache_read_tokens INTEGER, cache_write_tokens INTEGER, input_partial INTEGER NOT NULL DEFAULT 0,
		output_partial INTEGER NOT NULL DEFAULT 0, cache_read_partial INTEGER NOT NULL DEFAULT 0,
		cache_write_partial INTEGER NOT NULL DEFAULT 0, turns INTEGER NOT NULL DEFAULT 0) STRICT`)
	if _, err := w.put(0, "2026-12-01", gpt("1", "2")); err != nil {
		t.Fatal(err)
	}
	w.usage(use{day: "2026-12-05", model: "gpt-x", input: n(1_000_000), output: n(0), turns: 2, noUser: true})
	w.usage(use{day: "2026-12-06", model: "gpt-x", input: n(2_000_000), output: n(0), turns: 1, noUser: true})
	w.usage(use{day: "2026-12-06", model: "mystery", input: n(1), output: n(0), turns: 5, noUser: true})
	w.usage(use{day: "2026-12-07", model: "gpt-x", input: n(1_000_000), output: n(0), turns: 1})
	e := w.estimate()
	if e.EstimatedCost != "4" || len(e.People) != 2 {
		t.Fatalf("estimate = %+v", e)
	}
	shared, named := e.People[1], e.People[0]
	if named.User == nil || *named.User != w.bob || named.EstimatedCost != "1" {
		t.Fatalf("the named person = %+v", named)
	}
	if shared.User != nil || shared.Name != "" || shared.Member || shared.EstimatedCost != "3" || shared.PricedRows != 2 || shared.PricedTurns != 3 || shared.UnpricedRows != 1 || shared.UnpricedTurns != 5 {
		t.Fatalf("the workspace bucket = %+v", shared)
	}
}

func TestAnEstimateOnlyCountsRowsPricedAndSaysWhenNothingWas(t *testing.T) {
	w := newWorld(t)
	w.usage(use{day: "2026-12-05", model: "gpt-x", input: n(10), output: n(0), turns: 2})
	e := w.estimate()
	if e.PricedRows != 0 || e.UnpricedRows != 1 || e.Currency != "" || personCost(t, e, w.bob, "2026-12").PricedRows != 0 {
		t.Fatalf("usage with no prices = %+v", e)
	}
}

type writesBeforeUsage struct {
	querier
	once  bool
	write func()
}

func (h *writesBeforeUsage) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if !h.once && strings.Contains(query, "FROM agent_usage_daily") {
		h.once = true
		h.write()
	}
	return h.querier.QueryContext(ctx, query, args...)
}

func TestTheEstimateSeesOneSnapshotOfPricesAndUsage(t *testing.T) {
	w := newWorld(t)
	if _, err := w.put(0, "2026-12-01", gpt("1", "2")); err != nil {
		t.Fatal(err)
	}
	w.usage(use{day: "2026-12-05", model: "gpt-x", input: n(1_000_000), output: n(0)})
	tx, err := w.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	hook := &writesBeforeUsage{querier: tx, write: func() {
		var err error
		dbtest.Apart(func() {
			if _, err = w.put(1, "", Price{Engine: "openai", Model: "gpt-x", Input: s("100")}); err == nil {
				err = w.record(use{day: "2026-12-20", model: "gpt-x", input: n(1_000_000), output: n(0)})
			}
		})
		if err != nil {
			t.Fatal(err)
		}
	}}
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	e, err := estimateFrom(context.Background(), hook, w.ws, from, to, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !hook.once || e.EstimatedCost != "1" || e.PricedRows != 1 || e.Currency != "USD" {
		t.Fatalf("a write between the reads showed in the estimate: %+v", e)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if after := w.estimate(); after.EstimatedCost != "101" {
		t.Fatalf("the committed write is missing from a new estimate: %+v", after)
	}
}

func TestASaveThatWaitedForTheLockUsesTheClockAfterIt(t *testing.T) {
	w := newWorld(t)
	var clock atomic.Int64
	at := func(v string) {
		tm, err := time.Parse(time.RFC3339, v)
		if err != nil {
			t.Fatal(err)
		}
		clock.Store(tm.UnixNano())
	}
	at("2026-12-18T23:59:59Z")
	svc := New(w.db).WithClock(func() time.Time { return time.Unix(0, clock.Load()).UTC() })
	if _, err := svc.Replace(context.Background(), w.ws, w.ann, Change{Currency: "USD", Prices: []Price{gpt("1", "2")}}); err != nil {
		t.Fatal(err)
	}
	blocker, err := w.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		table Table
		err   error
	}
	done := make(chan result, 1)
	go func() {
		table, err := svc.Replace(context.Background(), w.ws, w.ann, Change{Version: 1, Currency: "USD", Prices: []Price{gpt("5", "6")}})
		done <- result{table, err}
	}()
	time.Sleep(200 * time.Millisecond)
	at("2026-12-19T00:00:01Z")
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || got.table.Version != 2 || got.table.EffectiveFrom != "2026-12-19" || got.table.CreatedAt != "2026-12-19T00:00:01.000Z" {
		t.Fatalf("a save that waited past midnight = %+v, %v", got.table, got.err)
	}
}

func TestAnIncompleteSaveIsRefusedAndAnEmptyListClearsTheTable(t *testing.T) {
	w := newWorld(t)
	if _, err := w.put(0, "", gpt("1", "2")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Replace(context.Background(), w.ws, w.ann, Change{Version: 1, Currency: "USD"}); code(err) != apierr.CodeBadRequest {
		t.Fatalf("a save with no list = %v", err)
	}
	if w.audits() != 1 || w.scalar(`SELECT count(*) FROM usage_price_versions`) != 1 {
		t.Fatal("a refused save left rows")
	}
	cleared, err := w.put(1, "")
	if err != nil || cleared.Version != 2 || len(cleared.Prices) != 0 {
		t.Fatalf("an empty list = %+v, %v", cleared, err)
	}
}

func TestAFailedAuditRecordRollsTheSaveBack(t *testing.T) {
	w := newWorld(t)
	w.exec(`CREATE TRIGGER audit_refuses BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'no audit'); END`)
	if _, err := w.put(0, "", gpt("1", "2")); err == nil {
		t.Fatal("a save went through without its audit record")
	}
	if got := w.scalar(`SELECT count(*) FROM usage_price_versions`) + w.scalar(`SELECT count(*) FROM usage_prices`); got != 0 {
		t.Fatalf("%d rows left by a save whose audit failed", got)
	}
}

func TestAnEarlierDayAfterAScheduledVersionIsRefusedAndTheSameDayIsNot(t *testing.T) {
	w := newWorld(t)
	if _, err := w.put(0, "2026-12-18", gpt("1", "2")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.put(1, "2026-12-25", gpt("5", "5")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.put(2, "2026-12-20", gpt("9", "9")); code(err) != apierr.CodeUsagePricesEffective {
		t.Fatalf("a day after today and before the scheduled version = %v", err)
	}
	if _, err := w.put(2, "", gpt("9", "9")); code(err) != apierr.CodeUsagePricesEffective {
		t.Fatalf("today, before the scheduled version = %v", err)
	}
	if w.scalar(`SELECT count(*) FROM usage_price_versions`) != 2 {
		t.Fatal("a refused save left a version")
	}
	same, err := w.put(2, "2026-12-25", gpt("7", "7"))
	if err != nil || same.Version != 3 {
		t.Fatalf("the same day as the scheduled version = %+v, %v", same, err)
	}
	w.usage(use{day: "2026-12-26", model: "gpt-x", input: n(1_000_000), output: n(0)})
	if got := personCost(t, w.estimate(), w.bob, "2026-12").EstimatedCost; got != "7" {
		t.Fatalf("the latest version for the same day prices it at %s", got)
	}
}

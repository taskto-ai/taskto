package usageprices

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/cliworker"
)

const smallDefaults = `{"currency":"USD","checked":"2026-12-01","sources":{"claude":"https://example.com/prices"},
"prices":[{"engine":"claude","model":"claude-x","input":"1","output":"2","cache_read":null,"cache_write":null}]}`

func (w *world) withDefaults(raw string) {
	w.t.Helper()
	if _, err := w.svc.WithDefaults([]byte(raw)); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) claude(day string, input int64) {
	w.usage(use{day: day, engine: "claude", model: "claude-x", source: "cli", input: n(input), output: n(0)})
}

func sourcesOf(e Estimate) map[PriceSource]int64 {
	out := map[PriceSource]int64{}
	for _, g := range e.Priced {
		out[g.PriceSource] += g.Rows
	}
	return out
}

func TestTheBundledDefaultsAreValid(t *testing.T) {
	set, err := parseDefaults(bundledDefaults)
	if err != nil {
		t.Fatal(err)
	}
	if set.public.Currency != "USD" || len(set.public.Prices) == 0 {
		t.Fatalf("the bundled defaults are empty or in another currency: %+v", set.public)
	}
	checked, err := time.Parse(dayFormat, set.public.Checked)
	if err != nil || checked.After(time.Now().UTC()) {
		t.Fatalf("the checked date %q is not a day that has begun", set.public.Checked)
	}
	if len(set.entries) != len(set.public.Prices) {
		t.Fatalf("%d entries for %d listed prices: a model is listed twice", len(set.entries), len(set.public.Prices))
	}
	for _, engine := range defaultEngines {
		if !slices.ContainsFunc(set.public.Prices, func(p Price) bool { return p.Engine == engine }) {
			t.Errorf("the engine %q has no default price", engine)
		}
	}
}

func TestEveryEngineWithDefaultsIsACLIThatRecordsUsage(t *testing.T) {
	clis := []string{string(cliworker.Antigravity), string(cliworker.OpenCode)}
	for _, c := range cliworker.CLIs {
		clis = append(clis, string(c))
	}
	for _, engine := range defaultEngines {
		if !slices.Contains(clis, engine) {
			t.Errorf("%q is not the name of a CLI", engine)
		}
	}
}

func TestDefaultsThatBreakARuleAreRefused(t *testing.T) {
	var base map[string]any
	if err := json.Unmarshal([]byte(smallDefaults), &base); err != nil {
		t.Fatal(err)
	}
	price := func(over map[string]any) map[string]any {
		p := map[string]any{"engine": "claude", "model": "claude-x", "input": "1", "output": "2", "cache_read": nil, "cache_write": nil}
		for k, v := range over {
			p[k] = v
		}
		return p
	}
	cases := map[string]map[string]any{
		"a duplicate":         {"prices": []any{price(nil), price(nil)}},
		"an unknown engine":   {"prices": []any{price(map[string]any{"engine": "nowhere"})}, "sources": map[string]any{"nowhere": "https://example.com"}},
		"too many decimals":   {"prices": []any{price(map[string]any{"input": "1.0000001"})}},
		"a negative price":    {"prices": []any{price(map[string]any{"input": "-1"})}},
		"above the limit":     {"prices": []any{price(map[string]any{"input": "1000001"})}},
		"no price at all":     {"prices": []any{price(map[string]any{"input": nil, "output": nil})}},
		"no checked date":     {"checked": ""},
		"a bad checked date":  {"checked": "18/12/2026"},
		"an unknown currency": {"currency": "XXY"},
		"no source":           {"sources": map[string]any{}},
		"a source off https":  {"sources": map[string]any{"claude": "http://example.com"}},
		"an unknown field":    {"extra": true},
		"a blank model":       {"prices": []any{price(map[string]any{"model": ""})}},
	}
	for name, change := range cases {
		doc := map[string]any{}
		for k, v := range base {
			doc[k] = v
		}
		for k, v := range change {
			doc[k] = v
		}
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parseDefaults(raw); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := parseDefaults([]byte(smallDefaults)); err != nil {
		t.Fatalf("the control file was refused: %v", err)
	}
}

func TestTheEstimateUsesDefaultsUntilAnAdminsVersionIsInForceAndSaysWhich(t *testing.T) {
	w := newWorld(t)
	w.withDefaults(smallDefaults)
	w.claude("2026-11-10", 1_000_000)
	w.claude("2026-12-10", 1_000_000)
	first := w.estimate()
	if first.Currency != "USD" || first.EstimatedCost != "2" || first.DefaultRows != 2 || sourcesOf(first)[SourceDefault] != 2 || sourcesOf(first)[SourceWorkspace] != 0 {
		t.Fatalf("with no version both rows should use the defaults: %+v", first)
	}
	if _, err := w.put(0, "2026-12-01", Price{Engine: "claude", Model: "claude-x", Input: s("10"), Output: s("20")}); err != nil {
		t.Fatal(err)
	}
	mixed := w.estimate()
	if mixed.EstimatedCost != "11" || mixed.DefaultRows != 1 {
		t.Fatalf("November is before the version and December after it: %+v", mixed)
	}
	got := map[string]string{}
	for _, g := range mixed.Priced {
		got[string(g.PriceSource)] = g.EstimatedCost
	}
	if got["default"] != "1" || got["workspace"] != "10" || len(mixed.Priced) != 2 {
		t.Fatalf("each priced group names its source and its cost: %+v", mixed.Priced)
	}
}

func TestAnAdminsPriceAlwaysWinsOverTheDefault(t *testing.T) {
	w := newWorld(t)
	w.withDefaults(smallDefaults)
	w.claude("2026-12-10", 1_000_000)
	if _, err := w.put(0, "2026-11-01", Price{Engine: "claude", Model: "claude-x", Input: s("7"), Output: s("0")}); err != nil {
		t.Fatal(err)
	}
	e := w.estimate()
	if e.EstimatedCost != "7" || e.DefaultRows != 0 || sourcesOf(e)[SourceWorkspace] != 1 || sourcesOf(e)[SourceDefault] != 0 {
		t.Fatalf("the admin's price should win: %+v", e)
	}
}

func TestAnEmptyVersionClearsTheDefaultsForThoseDays(t *testing.T) {
	w := newWorld(t)
	w.withDefaults(smallDefaults)
	w.claude("2026-12-10", 1_000_000)
	if _, err := w.put(0, "2026-11-01"); err != nil {
		t.Fatal(err)
	}
	e := w.estimate()
	if e.PricedRows != 0 || e.UnpricedRows != 1 || e.DefaultRows != 0 || len(e.Priced) != 0 || e.Unpriced[0].Reason != UnpricedModel {
		t.Fatalf("a cleared table must not bring the defaults back: %+v", e)
	}
}

func TestDefaultsAreNotUsedForAWorkspaceInAnotherCurrency(t *testing.T) {
	w := newWorld(t)
	w.withDefaults(smallDefaults)
	w.claude("2026-12-10", 1_000_000)
	if _, err := w.svc.Replace(context.Background(), w.ws, w.ann, Change{Currency: "EUR", EffectiveFrom: "2026-12-15", Prices: []Price{}}); err != nil {
		t.Fatal(err)
	}
	e := w.estimate()
	if e.Currency != "EUR" || e.PricedRows != 0 || e.DefaultRows != 0 || e.UnpricedRows != 1 {
		t.Fatalf("USD defaults must not price a EUR workspace: %+v", e)
	}
}

func TestNoDefaultsMeansNoDefaultPricing(t *testing.T) {
	w := newWorld(t)
	w.claude("2026-12-10", 1_000_000)
	e := w.estimate()
	if e.Currency != "" || e.PricedRows != 0 || e.UnpricedRows != 1 || e.DefaultRows != 0 {
		t.Fatalf("with no defaults nothing is priced: %+v", e)
	}
	table, err := w.svc.Table(context.Background(), w.ws, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(table.Defaults.Prices) != 0 || table.Defaults.Prices == nil {
		t.Fatalf("no defaults should be an empty list: %+v", table.Defaults)
	}
}

func TestTheTableOffersTheDefaultsAndSavingThemIsAnOrdinaryAuditedVersion(t *testing.T) {
	w := newWorld(t)
	w.withDefaults(smallDefaults)
	table, err := w.svc.Table(context.Background(), w.ws, 0)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, table)
	if table.Version != 0 || table.Defaults.Currency != "USD" || table.Defaults.Checked != "2026-12-01" || len(table.Defaults.Prices) != 1 || len(table.Prices) != 0 {
		t.Fatalf("defaults are offered, never stored as a version: %+v", table)
	}
	before := w.audits()
	saved, err := w.svc.Replace(context.Background(), w.ws, w.ann, Change{Currency: table.Defaults.Currency, Prices: table.Defaults.Prices})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Version != 1 || len(saved.Prices) != 1 || saved.Prices[0].Model != "claude-x" || w.audits() != before+1 {
		t.Fatalf("saving the defaults should make an audited first version: %+v", saved)
	}
}

func TestTheBundledDefaultsPriceAKnownModelThroughTheService(t *testing.T) {
	w := newWorld(t)
	if _, err := w.svc.WithDefaults(bundledDefaults); err != nil {
		t.Fatal(err)
	}
	w.usage(use{day: "2026-12-10", engine: "claude", model: "claude-opus-5-5", source: "cli", input: n(1_000_000), output: n(1_000_000), cacheR: n(0), cacheW: n(0)})
	e := w.estimate()
	if e.EstimatedCost != "24" || e.DefaultRows != 1 || e.Priced[0].PriceSource != SourceDefault {
		t.Fatalf("claude-opus-5-5 is 4 in and 20 out per million tokens: %+v", e)
	}
}

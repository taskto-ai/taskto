package apps

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestSalesPipelineMovesADealAndUpdatesTheTotals(t *testing.T) {
	w := newWorld(t)
	was := currentMonth
	currentMonth = func() string { return "2026-11" }
	t.Cleanup(func() { currentMonth = was })
	s := w.crew()
	a := w.publish(w.alice, s, w.mustInstall(w.alice, s, "sales-pipeline", nil))
	for _, deal := range []map[string]any{{"title": "First", "client": "Client", "value": 100, "stage": "lead"}, {"title": "Second", "client": "Client", "value": 50, "stage": "proposal"}} {
		expect(t, w.alice.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "add_deal", deal)), http.StatusOK)
	}
	before := w.surfaceData(w.alice, s, a)
	if before["open_value"] != "150.00" || before["open_deals"] != "2" {
		t.Fatalf("before = %v", before)
	}
	id := w.items(w.alice, s, a)[0]["id"]
	move := action(a, "set_stage", map[string]any{"id": id, "stage": "won"})
	expectCode(t, w.bob.do(http.MethodPost, appPath(s, a.ID, "/actions"), move), http.StatusUnprocessableEntity, "app_field_required_when")
	expect(t, w.bob.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "save_deal", map[string]any{"id": id, "closed_on": "2026-11-20"})), http.StatusOK)
	expect(t, w.bob.do(http.MethodPost, appPath(s, a.ID, "/actions"), move), http.StatusOK)
	after := w.surfaceData(w.bob, s, a)
	if after["open_value"] != "50.00" || after["won_this_month"] != "100.00" || after["open_deals"] != "1" {
		t.Fatalf("after = %v", after)
	}
	checkSalesStageValue(t, before, "lead", 100)
	checkSalesStageValue(t, before, "won", 0)
	checkSalesStageValue(t, after, "lead", 0)
	checkSalesStageValue(t, after, "won", 100)
	widget, code := w.widgetData(w.bob, s, a, "pipeline")
	if code != http.StatusOK || widget["open_value"] != "50.00" {
		t.Fatalf("widget = %v (%d)", widget, code)
	}
	expect(t, w.mallory.do(http.MethodGet, appPath(s, a.ID, "/surface"), nil), http.StatusNotFound)
}

func TestAWonDealNeedsAClosingDate(t *testing.T) {
	w := newWorld(t)
	s := w.crew()
	a := w.publish(w.alice, s, w.mustInstall(w.alice, s, "sales-pipeline", nil))
	for _, stage := range []string{"won", "lost"} {
		rec := w.alice.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "add_deal", map[string]any{"title": "Deal", "client": "Client", "stage": stage}))
		expectCode(t, rec, http.StatusUnprocessableEntity, "app_field_required_when")
	}
}

func checkSalesStageValue(t *testing.T, surface map[string]any, stage string, want float64) {
	t.Helper()
	raw, err := json.Marshal(surface["value_by_stage"])
	if err != nil {
		t.Fatal(err)
	}
	var chart SeriesData
	if err := json.Unmarshal(raw, &chart); err != nil {
		t.Fatal(err)
	}
	if len(chart.Series) != 1 || len(chart.Series[0].Values) != len(chart.X) {
		t.Fatalf("invalid value-by-stage series: %s", raw)
	}
	for i, bucket := range chart.X {
		if bucket.Key == stage {
			got := chart.Series[0].Values[i]
			if got == nil || *got != want {
				t.Fatalf("want %v in %s bucket: %s", want, stage, raw)
			}
			return
		}
	}
	t.Fatalf("missing %s bucket: %s", stage, raw)
}

package apps

import (
	"net/http"
	"reflect"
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
	expect(t, w.bob.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "set_stage", map[string]any{"id": id, "stage": "won", "closed_on": "2026-11-20"})), http.StatusOK)
	after := w.surfaceData(w.bob, s, a)
	if after["open_value"] != "50.00" || after["won_this_month"] != "100.00" || after["open_deals"] != "1" {
		t.Fatalf("after = %v", after)
	}
	if before["value_by_stage"] == nil || reflect.DeepEqual(before["value_by_stage"], after["value_by_stage"]) {
		t.Fatalf("series did not change: %v", after["value_by_stage"])
	}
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

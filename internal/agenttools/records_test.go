package agenttools

import (
	"net/http"
	"strings"
	"testing"
)

var invoices = map[string]any{
	"fields": map[string]any{
		"number": map[string]any{"type": "string", "required": true, "max": 64},
		"total":  map[string]any{"type": "number", "min": 0},
		"paid":   map[string]any{"type": "boolean", "default": false},
		"iban":   map[string]any{"type": "string", "writeOnly": true},
	},
	"scope": "own",
}

func (w *world) declareInvoices(conv, space int64) {
	w.t.Helper()
	w.ok(conv, "declare_record_collection", map[string]any{"space_id": space, "name": "invoices", "declaration": invoices})
}

func (w *world) saveInvoice(conv, space int64, key string, fields map[string]any) map[string]any {
	w.t.Helper()
	return w.ok(conv, "create_record", map[string]any{
		"space_id": space, "collection": "invoices", "client_key": key, "fields": fields,
	})
}

func recordNumbers(page map[string]any) []string {
	var out []string
	for _, r := range page["records"].([]any) {
		out = append(out, r.(map[string]any)["data"].(map[string]any)["number"].(string))
	}
	return out
}

func TestRecordToolsAskForApprovalToWriteAndAreOfferedEverywhere(t *testing.T) {
	want := map[string]bool{
		"list_record_collections": true, "list_records": true, "get_record": true,
		"declare_record_collection": false, "create_record": false, "update_record": false, "delete_record": false,
	}
	for _, d := range Definitions() {
		readOnly, ok := want[d.Name]
		if !ok {
			continue
		}
		delete(want, d.Name)
		if d.ReadOnly != readOnly || !d.Offered(false, true) {
			t.Errorf("%s = %+v", d.Name, d)
		}
	}
	if len(want) != 0 {
		t.Fatalf("not defined: %v", want)
	}
}

func TestAConversationSavesThreeRecordsListsThemWithAFilterAndUpdatesOne(t *testing.T) {
	w := newWorld(t)
	w.declareInvoices(w.aliceConv, w.alicePrivate)
	w.saveInvoice(w.aliceConv, w.alicePrivate, "inv-1", map[string]any{"number": "2026-001", "total": 120})
	second := w.saveInvoice(w.aliceConv, w.alicePrivate, "inv-2", map[string]any{"number": "2026-002", "total": 80, "paid": true})
	w.saveInvoice(w.aliceConv, w.alicePrivate, "inv-3", map[string]any{"number": "2026-003", "total": 45.5})

	unpaid := w.ok(w.aliceConv, "list_records", map[string]any{
		"space_id": w.alicePrivate, "collection": "invoices",
		"filters": []map[string]any{{"field": "paid", "op": "=", "value": false}},
		"sort":    "total", "desc": true,
	})
	if got := strings.Join(recordNumbers(unpaid), ","); got != "2026-001,2026-003" || unpaid["count"] != float64(2) {
		t.Fatalf("unpaid = %v", unpaid)
	}

	id := second["id"]
	updated := w.ok(w.aliceConv, "update_record", map[string]any{
		"space_id": w.alicePrivate, "collection": "invoices", "id": id, "version": second["version"],
		"fields": map[string]any{"total": 85, "paid": false},
	})
	if updated["version"] != float64(2) || updated["data"].(map[string]any)["total"] != float64(85) {
		t.Fatalf("updated = %v", updated)
	}
	stale := w.status(http.StatusConflict, w.aliceConv, "update_record", map[string]any{
		"space_id": w.alicePrivate, "collection": "invoices", "id": id, "version": 1, "fields": map[string]any{"total": 1},
	})
	if stale["code"] != "record_conflict" || !strings.Contains(stale["error"].(string), `"version":2`) {
		t.Fatalf("stale update = %v", stale)
	}

	got := w.ok(w.aliceConv, "get_record", map[string]any{"space_id": w.alicePrivate, "collection": "invoices", "id": id, "history": true})
	history := got["history"].([]any)
	if len(history) != 2 {
		t.Fatalf("history = %v", history)
	}
	for _, e := range history {
		if e.(map[string]any)["via"] != "agent" || e.(map[string]any)["actor"] != float64(w.alice) {
			t.Errorf("history entry = %v", e)
		}
	}
	if all := w.ok(w.aliceConv, "list_records", map[string]any{"space_id": w.alicePrivate, "collection": "invoices"}); all["count"] != float64(3) {
		t.Fatalf("all = %v", all)
	}
}

func TestARetriedCreateStaysOneRecord(t *testing.T) {
	w := newWorld(t)
	w.declareInvoices(w.aliceConv, w.alicePrivate)
	first := w.saveInvoice(w.aliceConv, w.alicePrivate, "march-run/7", map[string]any{"number": "7"})
	again := w.saveInvoice(w.aliceConv, w.alicePrivate, "march-run/7", map[string]any{"number": "7"})
	if first["id"] != again["id"] || again["version"] != float64(1) {
		t.Fatalf("first %v, again %v", first, again)
	}
	if n := w.insert(`SELECT count(*) FROM records`); n != 1 {
		t.Fatalf("%d records", n)
	}
	missing := w.status(http.StatusBadRequest, w.aliceConv, "create_record", map[string]any{
		"space_id": w.alicePrivate, "collection": "invoices", "fields": map[string]any{"number": "8"},
	})
	if !strings.Contains(missing["error"].(string), "client_key") {
		t.Fatalf("no key = %v", missing)
	}
}

func TestRecordToolsRefuseAnotherPersonsRecords(t *testing.T) {
	w := newWorld(t)
	w.declareInvoices(w.aliceConv, w.alicePrivate)
	mine := w.saveInvoice(w.aliceConv, w.alicePrivate, "a", map[string]any{"number": "1"})
	for tool, args := range map[string]map[string]any{
		"list_record_collections":   {"space_id": w.alicePrivate},
		"list_records":              {"space_id": w.alicePrivate, "collection": "invoices"},
		"get_record":                {"space_id": w.alicePrivate, "collection": "invoices", "id": mine["id"]},
		"create_record":             {"space_id": w.alicePrivate, "collection": "invoices", "client_key": "b", "fields": map[string]any{"number": "2"}},
		"update_record":             {"space_id": w.alicePrivate, "collection": "invoices", "id": mine["id"], "version": 1, "fields": map[string]any{"number": "3"}},
		"delete_record":             {"space_id": w.alicePrivate, "collection": "invoices", "id": mine["id"], "version": 1},
		"declare_record_collection": {"space_id": w.alicePrivate, "name": "mine_now", "declaration": invoices},
	} {
		w.status(http.StatusNotFound, w.bobConv, tool, args)
		w.status(http.StatusNotFound, w.aliceConv2, tool, args)
	}
	if n := w.insert(`SELECT count(*) FROM records`); n != 1 {
		t.Fatalf("%d records", n)
	}
	if n := w.insert(`SELECT count(*) FROM record_collections`); n != 1 {
		t.Fatalf("%d collections", n)
	}
}

func TestRecordToolsKeepOwnScopeAndWriteOnlyFieldsInASharedSpace(t *testing.T) {
	w := newWorld(t)
	w.declareInvoices(w.aliceConv, w.shared)
	w.status(http.StatusForbidden, w.bobConv, "create_record", map[string]any{
		"space_id": w.shared, "collection": "invoices", "client_key": "v", "fields": map[string]any{"number": "1"},
	})
	w.exec(`UPDATE space_members SET role = 'editor' WHERE space_id = ? AND user_id = ?`, w.shared, w.bob)
	bobs := w.saveInvoice(w.bobConv, w.shared, "b", map[string]any{"number": "B-1", "iban": "DE00 1234"})
	if _, shown := bobs["data"].(map[string]any)["iban"]; shown {
		t.Fatalf("bob's agent was shown the write-only field: %v", bobs)
	}
	refused := w.status(http.StatusBadRequest, w.bobConv, "list_records", map[string]any{
		"space_id": w.shared, "collection": "invoices",
		"filters": []map[string]any{{"field": "iban", "op": "=", "value": "DE00 1234"}},
	})
	if refused["code"] != "record_invalid" || refused["params"].(map[string]any)["reason"] != "write_only" {
		t.Fatalf("filter on a write-only field = %v", refused)
	}
	w.saveInvoice(w.aliceConv, w.shared, "a", map[string]any{"number": "A-1"})
	if got := recordNumbers(w.ok(w.bobConv, "list_records", map[string]any{"space_id": w.shared, "collection": "invoices"})); strings.Join(got, ",") != "B-1" {
		t.Fatalf("bob lists %v", got)
	}
	w.status(http.StatusNotFound, w.aliceConv, "get_record", map[string]any{"space_id": w.shared, "collection": "invoices", "id": bobs["id"]})
}

func TestAPageTooLongForOneReplyIsMadeShorterAndContinues(t *testing.T) {
	w := newWorld(t)
	w.ok(w.aliceConv, "declare_record_collection", map[string]any{"space_id": w.alicePrivate, "name": "notes",
		"declaration": map[string]any{"fields": map[string]any{"text": map[string]any{"type": "string"}}, "scope": "own"}})
	for _, key := range []string{"a", "b", "c", "d"} {
		w.ok(w.aliceConv, "create_record", map[string]any{"space_id": w.alicePrivate, "collection": "notes", "client_key": key,
			"fields": map[string]any{"text": strings.Repeat(key, 30<<10)}})
	}
	seen, cursor := 0, ""
	for range 4 {
		args := map[string]any{"space_id": w.alicePrivate, "collection": "notes"}
		if cursor != "" {
			args["cursor"] = cursor
		}
		page := w.ok(w.aliceConv, "list_records", args)
		seen += len(page["records"].([]any))
		next, _ := page["next"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	if seen != 4 {
		t.Fatalf("saw %d records", seen)
	}
}

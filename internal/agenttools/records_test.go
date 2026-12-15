package agenttools

import (
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/recordstore"
	"taskto.ai/taskto/internal/search"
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
	if stale["code"] != "record_conflict" || !strings.Contains(stale["error"].(string), "version 2") {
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

func (w *world) declareNotes(conv, space, app int64, name string) map[string]any {
	w.t.Helper()
	args := map[string]any{"space_id": space, "name": name,
		"declaration": map[string]any{"fields": map[string]any{"text": map[string]any{"type": "string"}}, "scope": "own"}}
	if app != 0 {
		args["app_id"] = app
	}
	return w.ok(conv, "declare_record_collection", args)
}

func TestARecordAsLargeAsTheStoreAllowsIsSavedOnceAndReadCut(t *testing.T) {
	w := newWorld(t)
	w.declareNotes(w.aliceConv, w.alicePrivate, 0, "notes")
	create := map[string]any{"space_id": w.alicePrivate, "collection": "notes", "client_key": "big",
		"fields": map[string]any{"text": strings.Repeat("x", 65525)}}
	first := w.ok(w.aliceConv, "create_record", create)
	again := w.ok(w.aliceConv, "create_record", create)
	if first["id"] != again["id"] || first["cut"].([]any)[0] != "text" {
		t.Fatalf("first %v, again %v", first["cut"], again["id"])
	}
	if n := w.insert(`SELECT length(json_extract(data, '$.text')) FROM records`); n != 65525 {
		t.Fatalf("stored %d characters", n)
	}
	ref := map[string]any{"space_id": w.alicePrivate, "collection": "notes", "id": first["id"]}
	if got := w.ok(w.aliceConv, "get_record", ref); got["cut"].([]any)[0] != "text" || len(got["data"].(map[string]any)["text"].(string)) < 60000 {
		t.Fatalf("get cut %v", got["cut"])
	}
	page := w.ok(w.aliceConv, "list_records", map[string]any{"space_id": w.alicePrivate, "collection": "notes"})
	if rs := page["records"].([]any); len(rs) != 1 || rs[0].(map[string]any)["cut"].([]any)[0] != "text" || page["count"] != float64(1) {
		t.Fatalf("page count %v", page["count"])
	}
	updated := w.ok(w.aliceConv, "update_record", map[string]any{"space_id": w.alicePrivate, "collection": "notes",
		"id": first["id"], "version": 1, "fields": map[string]any{"text": strings.Repeat("y", 65525)}})
	if updated["version"] != float64(2) || updated["cut"] == nil {
		t.Fatalf("update version %v", updated["version"])
	}
}

func TestALongHistoryKeepsItsNewestEntriesInOneReply(t *testing.T) {
	w := newWorld(t)
	w.declareNotes(w.aliceConv, w.alicePrivate, 0, "notes")
	r := w.ok(w.aliceConv, "create_record", map[string]any{"space_id": w.alicePrivate, "collection": "notes", "client_key": "k",
		"fields": map[string]any{"text": strings.Repeat("a", 40<<10)}})
	for v := 1; v <= 5; v++ {
		w.ok(w.aliceConv, "update_record", map[string]any{"space_id": w.alicePrivate, "collection": "notes", "id": r["id"],
			"version": v, "fields": map[string]any{"text": strings.Repeat(string(rune('a'+v)), 40<<10)}})
	}
	h := w.ok(w.aliceConv, "get_record", map[string]any{"space_id": w.alicePrivate, "collection": "notes", "id": r["id"], "history": true})
	entries := h["history"].([]any)
	if h["omitted"].(float64) == 0 || len(entries)+int(h["omitted"].(float64)) != 6 {
		t.Fatalf("%d entries, %v omitted", len(entries), h["omitted"])
	}
	last := entries[len(entries)-1].(map[string]any)
	if last["version"] != float64(6) || last["cut"].([]any)[0] != "text" {
		t.Fatalf("newest entry version %v cut %v", last["version"], last["cut"])
	}
}

func TestManyCollectionsComeInPages(t *testing.T) {
	w := newWorld(t)
	fields := map[string]any{}
	for i := range 150 {
		fields[fmt.Sprintf("field_with_a_long_name_%03d", i)] = map[string]any{"type": "string", "max": 1000}
	}
	for i := range 12 {
		w.ok(w.aliceConv, "declare_record_collection", map[string]any{"space_id": w.alicePrivate, "name": fmt.Sprintf("c%02d", i),
			"declaration": map[string]any{"fields": fields, "scope": "own"}})
	}
	seen, offset := 0, 0
	for range 12 {
		out := w.ok(w.aliceConv, "list_record_collections", map[string]any{"space_id": w.alicePrivate, "offset": offset})
		seen += len(out["collections"].([]any))
		if out["truncated"] != true {
			break
		}
		offset = int(out["next_offset"].(float64))
	}
	if seen != 12 || offset == 0 {
		t.Fatalf("saw %d collections, last offset %d", seen, offset)
	}
}

func TestADeletedRecordsHistoryIsReadByItsManagersOnly(t *testing.T) {
	w := newWorld(t)
	dave := w.insert(`INSERT INTO users (email, name, password_hash) VALUES ('dave@example.com', 'Dave', 'x') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.one, dave)
	daveConv := w.conversation(w.one, dave)
	w.declareNotes(w.aliceConv, w.shared, 0, "notes")
	r := w.ok(w.aliceConv, "create_record", map[string]any{"space_id": w.shared, "collection": "notes", "client_key": "k",
		"fields": map[string]any{"text": "gone soon"}})
	ref := map[string]any{"space_id": w.shared, "collection": "notes", "id": r["id"], "version": 1}
	if out := w.ok(w.aliceConv, "delete_record", ref); out["deleted"] != r["id"] {
		t.Fatalf("delete = %v", out)
	}
	delete(ref, "version")
	w.status(http.StatusNotFound, w.aliceConv, "get_record", ref)
	if n := w.ok(w.aliceConv, "list_records", map[string]any{"space_id": w.shared, "collection": "notes"})["count"]; n != float64(0) {
		t.Fatalf("count after delete = %v", n)
	}
	ref["history"] = true
	h := w.ok(w.aliceConv, "get_record", ref)
	if entries := h["history"].([]any); len(entries) != 2 || entries[1].(map[string]any)["op"] != "delete" {
		t.Fatalf("history = %v", h)
	}
	w.status(http.StatusNotFound, daveConv, "get_record", ref)
	w.status(http.StatusForbidden, w.bobConv, "get_record", ref)
}

func TestADeclarationChangesWithItsVersion(t *testing.T) {
	w := newWorld(t)
	w.declareInvoices(w.aliceConv, w.alicePrivate)
	w.saveInvoice(w.aliceConv, w.alicePrivate, "a", map[string]any{"number": "1"})
	more := map[string]any{"fields": map[string]any{
		"number": map[string]any{"type": "string", "required": true, "max": 64}, "total": map[string]any{"type": "number", "min": 0},
		"paid": map[string]any{"type": "boolean", "default": false}, "iban": map[string]any{"type": "string", "writeOnly": true},
		"note": map[string]any{"type": "string"},
	}, "scope": "own"}
	args := map[string]any{"space_id": w.alicePrivate, "name": "invoices", "declaration": more, "version": 1}
	if out := w.ok(w.aliceConv, "declare_record_collection", args); out["version"] != float64(2) {
		t.Fatalf("change = %v", out)
	}
	if out := w.status(http.StatusConflict, w.aliceConv, "declare_record_collection", args); out["code"] != "record_collection_changed" {
		t.Fatalf("stale change = %v", out)
	}
	delete(args, "version")
	if out := w.status(http.StatusConflict, w.aliceConv, "declare_record_collection", args); out["code"] != "record_collection_exists" {
		t.Fatalf("declared twice = %v", out)
	}
	widened := w.status(http.StatusBadRequest, w.aliceConv, "declare_record_collection", map[string]any{"space_id": w.alicePrivate,
		"name": "invoices", "version": 2, "declaration": map[string]any{"fields": more["fields"], "scope": "all"}})
	if widened["params"].(map[string]any)["reason"] != "scope_widened" {
		t.Fatalf("widened = %v", widened)
	}
}

func TestAnAppsCollectionIsForThoseWhoMayUseTheApp(t *testing.T) {
	w := newWorld(t)
	app := w.insert(`INSERT INTO apps (space_id, name, definition) VALUES (?, 'App', '{}') RETURNING id`, w.shared)
	w.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, ?, 'builder'), (?, ?, 'user')`, app, w.alice, app, w.alice)
	w.declareNotes(w.aliceConv, w.shared, app, "answers")
	w.ok(w.aliceConv, "create_record", map[string]any{"space_id": w.shared, "app_id": app, "collection": "answers", "client_key": "k",
		"fields": map[string]any{"text": "yes"}})
	if n := w.ok(w.aliceConv, "list_records", map[string]any{"space_id": w.shared, "app_id": app, "collection": "answers"})["count"]; n != float64(1) {
		t.Fatalf("count = %v", n)
	}
	w.status(http.StatusNotFound, w.aliceConv, "list_records", map[string]any{"space_id": w.shared, "collection": "answers"})
	for tool, args := range map[string]map[string]any{
		"list_record_collections": {"space_id": w.shared, "app_id": app},
		"list_records":            {"space_id": w.shared, "app_id": app, "collection": "answers"},
		"create_record":           {"space_id": w.shared, "app_id": app, "collection": "answers", "client_key": "b", "fields": map[string]any{"text": "no"}},
	} {
		if out := w.status(http.StatusNotFound, w.bobConv, tool, args); out["code"] != "record_collection_not_found" {
			t.Errorf("%s = %v", tool, out)
		}
	}
}

func TestARecordToolsCreateCountsTowardTheStorageQuota(t *testing.T) {
	var q *quota.Service
	w := newWorldWith(t, search.Options{}, func(sqlDB *sql.DB, s *recordstore.Service) {
		q = quota.New(sqlDB, quota.Limits{Workspace: 1 << 20}, nil)
		s.WithQuota(q)
	})
	w.declareInvoices(w.aliceConv, w.alicePrivate)
	w.saveInvoice(w.aliceConv, w.alicePrivate, "k1", map[string]any{"number": "1"})
	q.SetLimits(quota.Limits{Workspace: w.insert(`SELECT sum(stored_bytes) FROM record_collections`) + 1})
	refused := w.status(http.StatusInsufficientStorage, w.aliceConv, "create_record", map[string]any{
		"space_id": w.alicePrivate, "collection": "invoices", "client_key": "k2", "fields": map[string]any{"number": "2"},
	})
	if refused["error"] == nil {
		t.Fatalf("a create over the quota: %v", refused)
	}
	if n := w.insert(`SELECT count(*) FROM records`); n != 1 {
		t.Fatalf("%d records after the refused create", n)
	}
}

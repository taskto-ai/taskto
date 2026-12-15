package agenttools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apps"
)

func expenses(t *testing.T) map[string]any {
	t.Helper()
	ex, err := apps.Examples()
	if err != nil {
		t.Fatal(err)
	}
	var def map[string]any
	raw, _ := json.Marshal(ex[0].Definition)
	if err := json.Unmarshal(raw, &def); err != nil {
		t.Fatal(err)
	}
	return def
}

func TestAppToolsBuildAppsForTheirUser(t *testing.T) {
	w := newWorld(t)
	ref := w.ok(w.aliceConv, "app_catalog", map[string]any{})
	if _, ok := ref["components"].(map[string]any)["Stat"]; !ok {
		t.Fatalf("app_catalog = %v", ref)
	}
	if _, ok := ref["components"].(map[string]any)["Image"]; ok {
		t.Fatal("app_catalog offers Image")
	}

	created := w.ok(w.aliceConv, "create_app", map[string]any{"space_id": w.alicePrivate, "name": "Expenses", "definition": expenses(t)})
	by := created["created_by"].(map[string]any)
	if id(by["id"]) != w.alice || by["agent"] != true || created["draft"] == nil || created["live"] != nil || created["unpublished_changes"] != true {
		t.Fatalf("create_app = %v", created)
	}
	app := id(created["id"])
	list := w.ok(w.aliceConv, "list_apps", map[string]any{"space_id": w.alicePrivate})["apps"].([]any)
	if len(list) != 1 || id(list[0].(map[string]any)["id"]) != app {
		t.Fatalf("list_apps = %v", list)
	}
	shown := w.ok(w.aliceConv, "show_app", map[string]any{"space_id": w.alicePrivate, "app_id": app})
	if shown["name"] != "Expenses" {
		t.Fatalf("show_app = %v", shown)
	}

	def := expenses(t)
	def["components"] = append(def["components"].([]any), map[string]any{"id": "x", "component": "Script"})
	out := w.status(http.StatusBadRequest, w.aliceConv, "update_app", map[string]any{"space_id": w.alicePrivate, "app_id": app, "version": 1, "definition": def})
	if !strings.Contains(out["error"].(string), `"Script" is not a component`) {
		t.Fatalf("refusal = %v", out)
	}
	updated := w.ok(w.aliceConv, "update_app", map[string]any{"space_id": w.alicePrivate, "app_id": app, "version": 1, "name": "Spending"})
	if updated["name"] != "Spending" || id(updated["version"]) != 2 {
		t.Fatalf("update_app = %v", updated)
	}
	w.status(http.StatusConflict, w.aliceConv, "update_app", map[string]any{"space_id": w.alicePrivate, "app_id": app, "version": 1, "name": "Stale"})
	iconic := w.ok(w.aliceConv, "update_app", map[string]any{"space_id": w.alicePrivate, "app_id": app, "version": 2, "icon": "🧾"})
	if iconic["icon"] != "🧾" || iconic["name"] != "Spending" || id(iconic["version"]) != 3 {
		t.Fatalf("update_app with an icon = %v", iconic)
	}
	w.status(http.StatusBadRequest, w.aliceConv, "update_app", map[string]any{"space_id": w.alicePrivate, "app_id": app, "version": 3, "icon": "abc"})
	plain := w.ok(w.aliceConv, "update_app", map[string]any{"space_id": w.alicePrivate, "app_id": app, "version": 3, "icon": ""})
	if plain["icon"] != "" || id(plain["version"]) != 4 {
		t.Fatalf("update_app clearing the icon = %v", plain)
	}
	w.exec(`INSERT INTO records (collection_id, data, declared) SELECT c.id, '{"description": "Coffee", "amount": 4.5, "dropped": "old"}', c.version FROM record_collections c WHERE c.app_id = ?1 AND c.name = 'records'`, app)
	rows := w.ok(w.aliceConv, "list_app_rows", map[string]any{"space_id": w.alicePrivate, "app_id": app})["rows"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["description"] != "Coffee" || rows[0].(map[string]any)["dropped"] != nil {
		t.Fatalf("list_app_rows = %v", rows)
	}

	for i := range 300 {
		w.exec(`INSERT INTO records (collection_id, data, declared) SELECT c.id, ?2, c.version FROM record_collections c WHERE c.app_id = ?1 AND c.name = 'records'`, app,
			fmt.Sprintf(`{"description": "row %d %s", "amount": 1}`, i, strings.Repeat("x", 400)))
	}
	seen := map[int64]bool{}
	pages := 0
	for after := int64(0); ; pages++ {
		page := w.ok(w.aliceConv, "list_app_rows", map[string]any{"space_id": w.alicePrivate, "app_id": app, "after": after})
		for _, r := range page["rows"].([]any) {
			rid := id(r.(map[string]any)["id"])
			if seen[rid] {
				t.Fatalf("row %d read twice", rid)
			}
			seen[rid] = true
		}
		next, more := page["next_after"]
		if !more {
			break
		}
		after = id(next)
		if pages == 0 {
			w.exec(`DELETE FROM records WHERE id = (SELECT min(id) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records') AND data LIKE '%"row %')`, app)
		}
	}
	if len(seen) != 301 || pages < 1 {
		t.Fatalf("read %d rows in %d extra pages, want 301 in more than one", len(seen), pages)
	}
	w.exec(`DELETE FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records') AND data LIKE '%"row %'`, app)
	w.status(http.StatusBadRequest, w.aliceConv, "list_app_rows", map[string]any{"space_id": w.alicePrivate, "app_id": app, "after": -1})

	var definition string
	if err := w.db.QueryRow(`SELECT definition FROM apps WHERE id = ?`, app).Scan(&definition); err != nil {
		t.Fatal(err)
	}
	for i := range 400 {
		w.exec(`INSERT INTO apps (space_id, name, definition) VALUES (?, ?, ?)`, w.alicePrivate,
			fmt.Sprintf("App %d %s", i, strings.Repeat("n", 150)), definition)
	}
	listed := map[int64]bool{}
	pages = 0
	for offset := 0; ; pages++ {
		page := w.ok(w.aliceConv, "list_apps", map[string]any{"space_id": w.alicePrivate, "offset": offset})
		for _, a := range page["apps"].([]any) {
			aid := id(a.(map[string]any)["id"])
			if listed[aid] {
				t.Fatalf("app %d listed twice", aid)
			}
			listed[aid] = true
		}
		next, more := page["next_offset"]
		if !more {
			break
		}
		offset = int(id(next))
	}
	if len(listed) != 401 || pages < 1 {
		t.Fatalf("listed %d apps in %d extra pages, want 401 in more than one", len(listed), pages)
	}
	w.exec(`DELETE FROM apps WHERE space_id = ? AND id != ?`, w.alicePrivate, app)

	w.ok(w.aliceConv, "update_app", map[string]any{"space_id": w.alicePrivate, "app_id": app, "version": 4, "archived": true})
	if rows := w.ok(w.aliceConv, "list_app_rows", map[string]any{"space_id": w.alicePrivate, "app_id": app})["rows"].([]any); len(rows) != 1 {
		t.Fatalf("an offline app's rows = %v", rows)
	}
	if list := w.ok(w.aliceConv, "list_apps", map[string]any{"space_id": w.alicePrivate})["apps"].([]any); len(list) != 0 {
		t.Fatalf("an offline app is listed: %v", list)
	}
	if list := w.ok(w.aliceConv, "list_apps", map[string]any{"space_id": w.alicePrivate, "archived": true})["apps"].([]any); len(list) != 1 {
		t.Fatalf("with archived: %v", list)
	}

	w.status(http.StatusBadRequest, w.aliceConv, "create_app", map[string]any{"space_id": w.alicePrivate, "name": "x", "definition": expenses(t), "owner": w.bob})
}

func TestAppToolsRespectAccess(t *testing.T) {
	w := newWorld(t)
	bobs := w.ok(w.bobConv, "create_app", map[string]any{"space_id": w.bobPrivate, "name": "Bob's", "definition": expenses(t)})
	elsewhere := w.ok(w.aliceConv2, "create_app", map[string]any{"space_id": w.alicePrivate2, "name": "Elsewhere", "definition": expenses(t)})
	team := w.ok(w.aliceConv, "create_app", map[string]any{"space_id": w.shared, "name": "Team", "definition": expenses(t)})

	missing := w.alicePrivate2 + 1000
	for _, target := range []struct {
		space, app int64
	}{{w.bobPrivate, id(bobs["id"])}, {w.alicePrivate2, id(elsewhere["id"])}, {missing, 1}} {
		for tool, args := range map[string]map[string]any{
			"list_apps":     {},
			"show_app":      {"app_id": target.app},
			"list_app_rows": {"app_id": target.app},
			"create_app":    {"name": "x", "definition": expenses(t)},
			"update_app":    {"app_id": target.app, "version": 1, "name": "taken"},
		} {
			args["space_id"] = target.space
			if out := w.status(http.StatusNotFound, w.aliceConv, tool, args); out["error"] != "not found" {
				t.Errorf("%s in space %d: %v", tool, target.space, out)
			}
		}
	}
	w.status(http.StatusNotFound, w.aliceConv, "show_app", map[string]any{"space_id": w.alicePrivate, "app_id": id(bobs["id"])})
	w.status(http.StatusNotFound, w.aliceConv, "list_app_rows", map[string]any{"space_id": w.alicePrivate, "app_id": id(bobs["id"])})
	w.status(http.StatusNotFound, w.aliceConv, "update_app", map[string]any{"space_id": w.alicePrivate, "app_id": id(bobs["id"]), "version": 1, "name": "x"})

	if shown := w.ok(w.bobConv, "show_app", map[string]any{"space_id": w.shared, "app_id": id(team["id"])}); shown["name"] != "Team" {
		t.Fatalf("show_app = %v", shown)
	}
	w.ok(w.bobConv, "list_app_rows", map[string]any{"space_id": w.shared, "app_id": id(team["id"])})
	w.status(http.StatusForbidden, w.bobConv, "update_app", map[string]any{"space_id": w.shared, "app_id": id(team["id"]), "version": 1, "archived": true})
	w.status(http.StatusForbidden, w.bobConv, "create_app", map[string]any{"space_id": w.shared, "name": "Bob's team app", "definition": expenses(t)})

	for _, check := range []struct {
		conv, space int64
		app         map[string]any
	}{{w.bobConv, w.bobPrivate, bobs}, {w.aliceConv2, w.alicePrivate2, elsewhere}, {w.aliceConv, w.shared, team}} {
		got := w.ok(check.conv, "show_app", map[string]any{"space_id": check.space, "app_id": id(check.app["id"])})
		if got["name"] != check.app["name"] || id(got["version"]) != 1 || got["archived_at"] != nil {
			t.Fatalf("changed: %v", got)
		}
	}

	w.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, w.shared, w.bob)
	w.status(http.StatusNotFound, w.bobConv, "show_app", map[string]any{"space_id": w.shared, "app_id": id(team["id"])})
	w.status(http.StatusNotFound, w.bobConv, "list_app_rows", map[string]any{"space_id": w.shared, "app_id": id(team["id"])})
}

func TestAppCatalogFits(t *testing.T) {
	w := newWorld(t)
	code, out := w.call(w.aliceConv, "app_catalog", map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("app_catalog = %d %v", code, out)
	}
	raw, _ := json.Marshal(out)
	const headroom = 4 << 10
	if len(raw) > MaxResult/2-headroom {
		t.Fatalf("app_catalog is %d bytes: keep at least %d bytes under half the result bound, and move a feature's rules into a topic", len(raw), headroom)
	}
}

func TestAppCatalogTopicsAreToolsThatFitAndAreDefined(t *testing.T) {
	w := newWorld(t)
	var schema struct {
		Properties struct {
			Topic struct {
				Enum []string `json:"enum"`
			} `json:"topic"`
		} `json:"properties"`
	}
	for _, d := range Definitions() {
		if d.Name == "app_catalog" {
			if err := json.Unmarshal(d.InputSchema, &schema); err != nil {
				t.Fatal(err)
			}
		}
	}
	names := apps.TopicNames()
	if strings.Join(schema.Properties.Topic.Enum, ",") != strings.Join(names, ",") {
		t.Fatalf("tools.json offers topics %v, the server has %v", schema.Properties.Topic.Enum, names)
	}
	for _, name := range names {
		out := w.ok(w.aliceConv, "app_catalog", map[string]any{"topic": name})
		rules, _ := out["rules"].([]any)
		if out["topic"] != name || len(rules) == 0 {
			t.Fatalf("app_catalog topic %s = %v", name, out)
		}
		raw, _ := json.Marshal(out)
		if len(raw) > MaxResult/4 {
			t.Errorf("app_catalog topic %s is %d bytes", name, len(raw))
		}
	}
	core := w.ok(w.aliceConv, "app_catalog", map[string]any{})
	if core["topic"] != nil || len(core["rules"].([]any)) == 0 {
		t.Fatalf("an omitted topic = %v", core)
	}
	for _, topic := range []any{"nothing", "", nil, 0, false, []string{"series"}, map[string]any{}, "Series"} {
		out := w.status(http.StatusBadRequest, w.aliceConv, "app_catalog", map[string]any{"topic": topic})
		if !strings.Contains(out["error"].(string), strings.Join(names, ", ")) {
			t.Fatalf("the refusal of topic %#v = %v", topic, out)
		}
	}
}

func TestAppCatalogRepliesCarryEachFactOnceWhereItBelongs(t *testing.T) {
	w := newWorld(t)
	replies := map[string]string{}
	all := map[string]int{}
	for _, topic := range append([]string{""}, apps.TopicNames()...) {
		args := map[string]any{}
		if topic != "" {
			args["topic"] = topic
		}
		out := w.ok(w.aliceConv, "app_catalog", args)
		var text strings.Builder
		for _, rule := range out["rules"].([]any) {
			text.WriteString(rule.(string))
			text.WriteString("\n")
		}
		replies[topic] = text.String()
	}
	for _, fact := range []struct{ topic, text string }{
		{"", `Text fields get a dictation button of their own; you do nothing for it.`},
		{"", `Saving a definition (create_app, update_app) saves the app's DRAFT`},
		{"", `Publishing checks the draft against the app's rows`},
		{"", `Table lists the rows as a sortable table`},
		{"", `Calendar places the rows on a month by a date`},
		{"kanban", `Kanban shows the rows as cards in columns`},
		{"", `Markdown {"text"} shows formatted text`},
		{"series", `An average with no matching rows is null.`},
		{"series", `Colours are the theme's; an app never sets them.`},
		{"effects", `once each however often a request is repeated`},
		{"effects", `reminders (optional, definition version 3, at most 3)`},
		{"effects", `It reminds no one else and never repeats.`},
		{"contributions", `so a contribution grants nothing.`},
		{"icons", `A Button (or a Modal's trigger) that shows only an icon needs "accessibility": {"label": "<what it does>"} on it.`},
		{"icons", `Only path data is accepted: it starts with M or m`},
		{"capture", `You can read their ids and metadata (list_app_rows) but cannot upload, read or attach a picture.`},
		{"capture", `A stored location or signature is evidence: the server refuses every later change or clearing of it`},
		{"capture", `You can read these values (list_app_rows) but cannot capture them.`},
	} {
		for topic, text := range replies {
			n := strings.Count(text, fact.text)
			all[fact.text] += n
			if topic == fact.topic && n != 1 {
				t.Errorf("app_catalog %q carries %q %d times, not once", topic, fact.text, n)
			}
			if topic != fact.topic && n != 0 {
				t.Errorf("app_catalog %q carries %q, which belongs to %q", topic, fact.text, fact.topic)
			}
		}
		if all[fact.text] != 1 {
			t.Errorf("%q is given %d times across the replies", fact.text, all[fact.text])
		}
	}
}

func TestAppCatalogKeepsWhatTheTopicsMoved(t *testing.T) {
	w := newWorld(t)
	ref := w.ok(w.aliceConv, "app_catalog", map[string]any{})
	core, _ := json.Marshal(ref["rules"])
	topics := ref["topics"].(map[string]any)
	if len(topics) != len(apps.TopicNames()) {
		t.Fatalf("the catalog lists topics %v", topics)
	}
	for marker, topic := range map[string]string{
		`split_by`:            "series",
		`create_card`:         "effects",
		`reminders (optional`: "effects",
		`widgets`:             "contributions",
		`svgPath`:             "icons",
		`PhotoInput`:          "capture",
		`LocationInput`:       "capture",
		`SignatureInput`:      "capture",
		`BarcodeInput`:        "capture",
		`max_files`:           "capture",
	} {
		if strings.Contains(string(core), marker) {
			t.Errorf("the core rules still carry %s, which topic %s holds", marker, topic)
		}
		out := w.ok(w.aliceConv, "app_catalog", map[string]any{"topic": topic})
		raw, _ := json.Marshal(out["rules"])
		if !strings.Contains(string(raw), marker) {
			t.Errorf("app_catalog topic %s lost %s", topic, marker)
		}
	}
}

func TestAppToolsKeepToTheirUsersRoles(t *testing.T) {
	w := newWorld(t)
	created := w.ok(w.aliceConv, "create_app", map[string]any{"space_id": w.shared, "name": "Team expenses", "definition": expenses(t)})
	app := id(created["id"])
	w.exec(`INSERT INTO records (collection_id, data, declared, created_by) SELECT c.id, '{"description": "alice-row", "amount": 1}', c.version, ?2 FROM record_collections c WHERE c.app_id = ?1 AND c.name = 'records'`, app, w.alice)
	w.exec(`INSERT INTO records (collection_id, data, declared, created_by) SELECT c.id, '{"description": "bob-row", "amount": 2}', c.version, ?2 FROM record_collections c WHERE c.app_id = ?1 AND c.name = 'records'`, app, w.bob)
	ref := map[string]any{"space_id": w.shared, "app_id": app}

	if rows := w.ok(w.aliceConv, "list_app_rows", ref)["rows"].([]any); len(rows) != 2 {
		t.Fatalf("list_app_rows = %v", rows)
	}
	shown := w.ok(w.aliceConv, "show_app", ref)
	if acc := shown["access"].(map[string]any); acc["design"] != true || acc["read_records"] != "all" {
		t.Fatalf("show_app access = %v", acc)
	}

	w.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, ?, 'user')`, app, w.alice)
	rows := w.ok(w.aliceConv, "list_app_rows", ref)["rows"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["description"] != "alice-row" {
		t.Fatalf("a user's agent reads %v", rows)
	}
	list := w.ok(w.aliceConv, "list_apps", map[string]any{"space_id": w.shared})["apps"].([]any)
	if n := list[0].(map[string]any)["rows"]; n != float64(1) {
		t.Fatalf("list_apps counts %v rows", n)
	}
	out := w.status(http.StatusForbidden, w.aliceConv, "update_app", map[string]any{"space_id": w.shared, "app_id": app, "version": 1, "name": "Mine"})
	if !strings.Contains(out["error"].(string), "role") {
		t.Fatalf("refusal = %v", out)
	}
	w.status(http.StatusForbidden, w.aliceConv, "update_app", map[string]any{"space_id": w.shared, "app_id": app, "version": 1, "archived": true})
	w.status(http.StatusForbidden, w.aliceConv, "update_app", map[string]any{"space_id": w.shared, "app_id": app, "version": 1, "definition": expenses(t)})

	def := expenses(t)
	def["roles"] = []string{"builder"}
	w.status(http.StatusBadRequest, w.aliceConv, "create_app", map[string]any{"space_id": w.shared, "name": "Sneaky", "definition": def})
	w.status(http.StatusNotFound, w.bobConv, "list_app_rows", ref)
	w.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, NULL, 'reader')`, app)
	if rows := w.ok(w.bobConv, "list_app_rows", ref)["rows"].([]any); len(rows) != 2 {
		t.Fatalf("a viewer's agent reads %v", rows)
	}
	w.status(http.StatusForbidden, w.bobConv, "update_app", map[string]any{"space_id": w.shared, "app_id": app, "version": 1, "name": "Bob's"})
	var name string
	if err := w.db.QueryRow(`SELECT name FROM apps WHERE id = ?`, app).Scan(&name); err != nil || name != "Team expenses" {
		t.Fatalf("name = %q, %v", name, err)
	}
}

func TestAgentEditsOnlyTheDraft(t *testing.T) {
	w := newWorld(t)
	for _, d := range Definitions() {
		if strings.Contains(d.Name, "rollback") || (strings.Contains(d.Name, "release") && !d.ReadOnly) {
			t.Fatalf("the agent has a tool to %s", d.Name)
		}
	}
	created := w.ok(w.aliceConv, "create_app", map[string]any{"space_id": w.alicePrivate, "name": "Expenses", "definition": expenses(t)})
	app := id(created["id"])
	ref := map[string]any{"space_id": w.alicePrivate, "app_id": app}
	w.exec(`INSERT INTO app_releases (app_id, number, definition, definition_version, requires)
		SELECT id, 1, definition, 1, json_extract(definition, '$.requires') FROM apps WHERE id = ?`, app)
	w.exec(`UPDATE apps SET live_release = 1, live_at = updated_at, draft_differs = 0 WHERE id = ?`, app)
	var published string
	if err := w.db.QueryRow(`SELECT definition FROM app_releases WHERE app_id = ?`, app).Scan(&published); err != nil {
		t.Fatal(err)
	}

	def := expenses(t)
	def["collection"].(map[string]any)["fields"] = append(def["collection"].(map[string]any)["fields"].([]any),
		map[string]any{"name": "category", "type": "string"})
	updated := w.ok(w.aliceConv, "update_app", map[string]any{"space_id": w.alicePrivate, "app_id": app, "version": 1, "definition": def})
	if updated["unpublished_changes"] != true || updated["draft"] == nil {
		t.Fatalf("update_app = %v", updated)
	}
	live := updated["live"].(map[string]any)
	if live["number"] != float64(1) || live["definition"] != nil {
		t.Fatalf("live in update_app = %v", live)
	}
	var after string
	if err := w.db.QueryRow(`SELECT definition FROM app_releases WHERE app_id = ?`, app).Scan(&after); err != nil || after != published {
		t.Fatalf("the release changed: %v", err)
	}
	shown := w.ok(w.aliceConv, "show_app", ref)
	if shown["unpublished_changes"] != true || shown["live"].(map[string]any)["number"] != float64(1) {
		t.Fatalf("show_app = %v", shown)
	}
	raw, _ := json.Marshal(shown)
	if len(raw) > MaxResult/2 {
		t.Fatalf("show_app is %d bytes: it must leave room in a reply", len(raw))
	}
}

func TestQueryAppRowsPagesFiltersAndTotals(t *testing.T) {
	w := newWorld(t)
	created := w.ok(w.aliceConv, "create_app", map[string]any{"space_id": w.shared, "name": "Team expenses", "definition": expenses(t)})
	app := id(created["id"])
	w.exec(`INSERT INTO app_releases (app_id, number, definition, definition_version, requires)
		SELECT id, 1, definition, json_extract(definition, '$.definition_version'), json_extract(definition, '$.requires') FROM apps WHERE id = ?`, app)
	w.exec(`UPDATE apps SET live_release = 1, live_at = updated_at, draft_differs = 0 WHERE id = ?`, app)
	for i := 1; i <= 9; i++ {
		owner := w.alice
		if i%3 == 0 {
			owner = w.bob
		}
		w.exec(`INSERT INTO records (collection_id, data, declared, created_by) SELECT c.id, ?2, c.version, ?3 FROM record_collections c WHERE c.app_id = ?1 AND c.name = 'records'`, app,
			fmt.Sprintf(`{"description": "Coffee %d", "amount": %d}`, i, i*10), owner)
	}
	ref := func(more map[string]any) map[string]any {
		args := map[string]any{"space_id": w.shared, "app_id": app}
		for k, v := range more {
			args[k] = v
		}
		return args
	}
	sums := []any{map[string]any{"kind": "sum", "field": "amount"}, map[string]any{"kind": "max", "field": "amount"}}

	var got []float64
	cursor := ""
	for pages := 0; ; pages++ {
		args := ref(map[string]any{"limit": 2, "sort": "amount", "dir": "desc", "aggregates": sums,
			"filters": []any{map[string]any{"field": "description", "op": "contains", "value": "coffee"}}})
		if cursor != "" {
			args["cursor"] = cursor
		}
		page := w.ok(w.aliceConv, "query_app_rows", args)
		if page["total"] != float64(9) || page["aggregates"].([]any)[0].(map[string]any)["value"] != float64(450) {
			t.Fatalf("totals of page %d = %v", pages, page)
		}
		for _, r := range page["rows"].([]any) {
			got = append(got, r.(map[string]any)["amount"].(float64))
		}
		next, more := page["next_cursor"].(string)
		if !more {
			break
		}
		cursor = next
		if pages > 9 {
			t.Fatal("paging doesn't end")
		}
	}
	if fmt.Sprint(got) != "[90 80 70 60 50 40 30 20 10]" {
		t.Fatalf("rows = %v", got)
	}
	w.status(http.StatusBadRequest, w.aliceConv, "query_app_rows", ref(map[string]any{"limit": 2, "sort": "description", "cursor": cursor}))
	w.status(http.StatusBadRequest, w.aliceConv, "query_app_rows", ref(map[string]any{"filters": []any{map[string]any{"field": "nope", "op": "eq", "value": 1}}}))
	w.status(http.StatusBadRequest, w.aliceConv, "query_app_rows", ref(map[string]any{"unknown": true}))

	w.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, ?, 'user')`, app, w.alice)
	own := w.ok(w.aliceConv, "query_app_rows", ref(map[string]any{"aggregates": sums, "limit": 200}))
	if own["total"] != float64(6) || own["aggregates"].([]any)[0].(map[string]any)["value"] != float64(270) || len(own["rows"].([]any)) != 6 {
		t.Fatalf("a user's agent gets %v", own)
	}
	w.status(http.StatusNotFound, w.bobConv, "query_app_rows", ref(nil))
}

func TestAppToolsOfferAnIconAndMakeAppsWithOne(t *testing.T) {
	for _, d := range Definitions() {
		if d.Name != "create_app" && d.Name != "update_app" {
			continue
		}
		var schema struct {
			Properties map[string]struct {
				Type      string `json:"type"`
				MaxLength int    `json:"maxLength"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(d.InputSchema, &schema); err != nil {
			t.Fatal(err)
		}
		if icon := schema.Properties["icon"]; icon.Type != "string" || icon.MaxLength != 32 {
			t.Errorf("%s offers the icon as %+v", d.Name, icon)
		}
	}

	w := newWorld(t)
	made := w.ok(w.aliceConv, "create_app", map[string]any{"space_id": w.alicePrivate, "name": "Iconic", "icon": "🧾", "definition": expenses(t)})
	if made["icon"] != "🧾" {
		t.Fatalf("create_app with an icon = %v", made)
	}
	w.status(http.StatusBadRequest, w.aliceConv, "create_app", map[string]any{"space_id": w.alicePrivate, "name": "Plain", "icon": "abc", "definition": expenses(t)})
	w.status(http.StatusNotFound, w.bobConv, "update_app", map[string]any{"space_id": w.alicePrivate, "app_id": id(made["id"]), "version": 1, "icon": "🏠"})
	if shown := w.ok(w.aliceConv, "show_app", map[string]any{"space_id": w.alicePrivate, "app_id": id(made["id"])}); shown["icon"] != "🧾" {
		t.Fatalf("another user's update changed the icon: %v", shown)
	}
}

func TestTheAgentCannotGiveAnIconWithoutTheRightToDesignTheApp(t *testing.T) {
	w := newWorld(t)
	app := id(w.ok(w.aliceConv, "create_app", map[string]any{"space_id": w.shared, "name": "Team expenses", "definition": expenses(t)})["id"])
	w.exec(`UPDATE space_members SET role = 'editor' WHERE space_id = ? AND user_id = ?`, w.shared, w.bob)
	w.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, ?, 'user'), (?, ?, 'builder')`, app, w.bob, app, w.alice)
	w.status(http.StatusForbidden, w.bobConv, "update_app", map[string]any{"space_id": w.shared, "app_id": app, "version": 1, "icon": "🧾"})
	if shown := w.ok(w.aliceConv, "show_app", map[string]any{"space_id": w.shared, "app_id": app}); shown["icon"] != "" || id(shown["version"]) != 1 {
		t.Fatalf("a refused update changed the app: %v", shown)
	}
	if set := w.ok(w.aliceConv, "update_app", map[string]any{"space_id": w.shared, "app_id": app, "version": 1, "icon": "🧾"}); set["icon"] != "🧾" {
		t.Fatalf("the designer's update = %v", set)
	}
}

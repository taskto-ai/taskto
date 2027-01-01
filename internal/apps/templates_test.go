package apps

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/datasource"
	"taskto.ai/taskto/internal/hostmetrics"
	"taskto.ai/taskto/internal/quota"
)

func templatesPath(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/app-templates", ws) }

func installPath(s access.Space, id string) string {
	return fmt.Sprintf("/api/workspaces/%d/spaces/%d/app-templates/%s/install", s.WorkspaceID, s.ID, id)
}

func (w *world) install(u *user, s access.Space, id string, body any) *httptest.ResponseRecorder {
	w.e.t.Helper()
	if body == nil {
		body = map[string]any{}
	}
	return u.do(http.MethodPost, installPath(s, id), body)
}

func (w *world) mustInstall(u *user, s access.Space, id string, body any) App {
	w.e.t.Helper()
	rec := w.install(u, s, id, body)
	expect(w.e.t, rec, http.StatusCreated)
	return decode[App](w.e.t, rec)
}

func (w *world) crew() access.Space {
	s := w.e.createShared(w.owner, w.ws, "Crew")
	w.e.addMember(w.owner, s, w.alice, access.RoleEditor)
	w.e.addMember(w.owner, s, w.bob, access.RoleEditor)
	return s
}

func (w *world) surfaceData(u *user, s access.Space, a App) map[string]any {
	w.e.t.Helper()
	rec := u.do(http.MethodGet, appPath(s, a.ID, "/surface"), nil)
	expect(w.e.t, rec, http.StatusOK)
	msgs := decode[[]struct {
		UpdateDataModel *struct {
			Path  string         `json:"path"`
			Value map[string]any `json:"value"`
		} `json:"updateDataModel"`
	}](w.e.t, rec)
	for _, m := range msgs {
		if m.UpdateDataModel != nil && m.UpdateDataModel.Path == "/" {
			return m.UpdateDataModel.Value
		}
	}
	w.e.t.Fatal("no data model in the surface")
	return nil
}

func TestBundledTemplatesAreValid(t *testing.T) {
	all, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, tpl := range all {
		ids = append(ids, tpl.ID)
		raw, err := json.Marshal(tpl.Definition)
		if err != nil || len(raw) > MaxDefinitionSize {
			t.Errorf("%s: definition is %d bytes (%v)", tpl.ID, len(raw), err)
		}
		if _, err := tpl.Definition.Check(); err != nil {
			t.Errorf("%s: %v", tpl.ID, err)
		}
		if tpl.Definition.Contributions == nil || len(tpl.Definition.Contributions.Widgets) == 0 {
			t.Errorf("%s offers no Home widget", tpl.ID)
		}
	}
	if strings.Join(ids, ",") != "daily-report,equipment-checkout,expense-tracker,inbox,inspection,invoicing,reminders,sales-pipeline,server-monitor,team-tasks,usage-dashboard" {
		t.Fatalf("templates = %v", ids)
	}
	infos, _ := TemplateInfos()
	byID := map[string]TemplateInfo{}
	for _, i := range infos {
		byID[i.ID] = i
		if _, err := appIcon(i.Icon); i.Icon == "" || err != nil {
			t.Errorf("%s: invalid default app icon %q (%v)", i.ID, i.Icon, err)
		}
	}
	if !byID["inspection"].NeedsBoard || byID["expense-tracker"].NeedsBoard || byID["equipment-checkout"].NeedsBoard {
		t.Fatalf("needs_board = %+v", byID)
	}
	if got := strings.Join(byID["inspection"].Captures, ","); got != "attachment,location,signature" {
		t.Fatalf("inspection captures = %s", got)
	}
	if got := strings.Join(byID["expense-tracker"].Captures, ","); got != "attachment" {
		t.Fatalf("expense captures = %s", got)
	}
	if got := strings.Join(byID["equipment-checkout"].Captures, ","); got != "barcode" {
		t.Fatalf("equipment captures = %s", got)
	}
}

func TestATemplateThatDoesNotCheckIsNotLoaded(t *testing.T) {
	good := `{"template_version": 1, "id": "x", "version": 1, "name": "X", "description": "d", "recommended_space": "private",
		"definition": {"components": [{"id": "root", "component": "Text", "text": "x"}], "collection": {"fields": []}, "actions": {"a": {"kind": "insert"}}}}`
	var tpl Template
	if err := json.Unmarshal([]byte(good), &tpl); err != nil || tpl.check() != nil {
		t.Fatalf("the good one: %v", err)
	}
	for name, mutate := range map[string]func(*Template){
		"a future format":      func(t *Template) { t.TemplateVersion = TemplateVersion + 1 },
		"a bad id":             func(t *Template) { t.ID = "Bad Id" },
		"no description":       func(t *Template) { t.Description = " " },
		"no space":             func(t *Template) { t.RecommendedSpace = "" },
		"an installer can't":   func(t *Template) { t.Roles = &TemplateRoles{Installer: []access.AppRole{access.AppUser}} },
		"an unknown component": func(t *Template) { t.Definition.Components[0] = json.RawMessage(`{"id":"root","component":"Iframe"}`) },
	} {
		var c Template
		_ = json.Unmarshal([]byte(good), &c)
		mutate(&c)
		if err := c.check(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseTemplateIsStrict(t *testing.T) {
	good := `{"template_version": 1, "id": "x", "version": 1, "name": "X", "description": "d", "recommended_space": "private",
		"definition": {"components": [{"id": "root", "component": "Text", "text": "x"}], "collection": {"fields": []}, "actions": {"a": {"kind": "insert"}}}}`
	if _, err := ParseTemplate([]byte(good)); err != nil {
		t.Fatalf("the good one: %v", err)
	}
	for name, raw := range map[string]string{
		"an unknown field":  strings.Replace(good, `"id": "x"`, `"id": "x", "script": "y"`, 1),
		"a second value":    good + ` {}`,
		"trailing garbage":  good + ` x`,
		"a failing check":   strings.Replace(good, `"recommended_space": "private"`, `"recommended_space": "everyone"`, 1),
		"not JSON":          `x`,
		"an empty document": ``,
	} {
		if _, err := ParseTemplate([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTemplatesAreListedToMembersOnly(t *testing.T) {
	w := newWorld(t)
	rec := w.alice.do(http.MethodGet, templatesPath(w.ws), nil)
	expect(t, rec, http.StatusOK)
	if got := decode[struct{ Templates []TemplateInfo }](t, rec).Templates; len(got) != 11 {
		t.Fatalf("templates = %+v", got)
	}
	expect(t, w.stranger.do(http.MethodGet, templatesPath(w.ws), nil), http.StatusNotFound)
	anon := &user{e: w.e}
	if rec := anon.do(http.MethodGet, templatesPath(w.ws), nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d", rec.Code)
	}
}

func TestInstallingMakesAnIndependentDraftWithNoData(t *testing.T) {
	w := newWorld(t)
	s := w.alicePrivate
	if got := w.view(w.alice, s, w.aliceApp); got.Origin != "" {
		t.Fatalf("ordinary app origin = %q", got.Origin)
	}
	a := w.mustInstall(w.alice, s, "expense-tracker", nil)
	if a.Origin != "template:expense-tracker@4" || a.Name != "Expense tracker" || a.Icon != "🧾" || a.Live != nil || a.Rows != 0 || !a.UnpublishedChanges || a.NeedsBoard {
		t.Fatalf("installed = %+v", a)
	}
	if a.Draft == nil && a.Access.Design {
		a = w.view(w.alice, s, a)
	}
	var roles int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM app_roles WHERE app_id = ?`, a.ID).Scan(&roles); err != nil || roles != 0 {
		t.Fatalf("roles in a private space: %d %v", roles, err)
	}
	expect(t, w.alice.do(http.MethodGet, appPath(s, a.ID, "/surface"), nil), http.StatusConflict)
	published := w.publish(w.alice, s, a)
	if published.Live == nil {
		t.Fatal("not live after publishing")
	}
	b := w.mustInstall(w.alice, s, "expense-tracker", map[string]any{"name": "Trip costs"})
	if b.ID == a.ID || b.Name != "Trip costs" {
		t.Fatalf("second = %+v", b)
	}
	expect(t, w.alice.do(http.MethodPatch, appPath(s, b.ID, ""), map[string]any{"version": b.Version, "name": "Renamed"}), http.StatusOK)
	if got := w.view(w.alice, s, a); got.Name != "Expense tracker" || got.Live == nil {
		t.Fatalf("the first changed with the second: %+v", got)
	}
	for table, want := range map[string]int{"records": w.tableCount("records"), "app_attachments": 0, "app_effects": 0, "app_operations": 0} {
		if got := w.tableCount(table); got != want {
			t.Errorf("%s has %d rows after installing", table, got)
		}
	}
}

func (w *world) tableCount(table string) int {
	var n int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		w.e.t.Fatal(err)
	}
	return n
}

func TestInstallRefusals(t *testing.T) {
	w := newWorld(t)
	expect(t, w.bob.do(http.MethodPost, installPath(w.shared, "expense-tracker"), map[string]any{}), http.StatusForbidden)
	expect(t, w.mallory.do(http.MethodPost, installPath(w.shared, "expense-tracker"), map[string]any{}), http.StatusNotFound)
	expect(t, w.alice.do(http.MethodPost, installPath(w.alicePrivate, "nope"), map[string]any{}), http.StatusNotFound)
	expect(t, w.stranger.do(http.MethodPost, installPath(w.otherShared, "expense-tracker"), map[string]any{}), http.StatusCreated)
	expect(t, w.alice.do(http.MethodPost, installPath(w.otherShared, "expense-tracker"), map[string]any{}), http.StatusNotFound)
	expect(t, w.bob.do(http.MethodPost, installPath(w.alicePrivate, "expense-tracker"), map[string]any{}), http.StatusNotFound)
	for _, s := range []access.Space{w.shared, w.alicePrivate} {
		for _, a := range decode[struct{ Apps []App }](t, w.alice.do(http.MethodGet, appsPath(s, ""), nil)).Apps {
			if strings.Contains(a.Name, "Expense tracker") {
				t.Errorf("an app was installed in %s: %+v", s.Name, a)
			}
		}
	}
	expectCode(t, w.alice.do(http.MethodPost, installPath(w.alicePrivate, "expense-tracker"), map[string]any{"board": map[string]any{"space_id": 1, "board_id": 1}}),
		http.StatusBadRequest, "app_template_board")
	expect(t, w.alice.do(http.MethodPost, installPath(w.alicePrivate, "expense-tracker"), map[string]any{"definition": map[string]any{}}), http.StatusBadRequest)
}

func TestAnExpensePhotoIsPrivateToItsOwner(t *testing.T) {
	w := newWorld(t)
	s := w.crew()
	a := w.mustInstall(w.alice, s, "expense-tracker", nil)
	grants := decode[struct{ Grants []access.AppGrant }](t, w.alice.do(http.MethodGet, appPath(s, a.ID, "/roles"), nil)).Grants
	if len(grants) != 2 || *grants[0].UserID != w.alice.id || grants[1].UserID != nil ||
		fmt.Sprint(grants[0].Roles) != "[builder publisher user]" || fmt.Sprint(grants[1].Roles) != "[user]" {
		t.Fatalf("grants = %+v", grants)
	}
	a = w.publish(w.alice, s, w.view(w.alice, s, a))

	spend := func(u *user, description string, amount float64) (photo string) {
		photo = w.upload(u, s, a, "receipt", testPNG(t, 120, 80), 4000)
		rec := u.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "add_expense", map[string]any{
			"description": description, "amount": amount, "spent_on": "2026-11-02", "category": "food", "receipt": []any{photo}}))
		expect(t, rec, http.StatusOK)
		return photo
	}
	alicePhoto := spend(w.alice, "Team lunch", 40)
	bobPhoto := spend(w.bob, "Taxi", 15.5)

	expect(t, w.fetch(w.alice, s, a, alicePhoto, false), http.StatusOK)
	expect(t, w.fetch(w.alice, s, a, alicePhoto, true), http.StatusOK)
	expect(t, w.fetch(w.bob, s, a, bobPhoto, false), http.StatusOK)
	for _, thumb := range []bool{false, true} {
		if rec := w.fetch(w.bob, s, a, alicePhoto, thumb); rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "PNG") {
			t.Errorf("bob read alice's receipt (thumbnail %v): %d", thumb, rec.Code)
		}
		if rec := w.fetch(w.alice, s, a, bobPhoto, thumb); rec.Code == http.StatusOK {
			t.Errorf("alice read bob's receipt (thumbnail %v): %d", thumb, rec.Code)
		}
	}
	if items := w.items(w.bob, s, a); len(items) != 1 || items[0]["description"] != "Taxi" {
		t.Fatalf("bob's items = %v", items)
	}
	if items := w.items(w.alice, s, a); len(items) != 1 || items[0]["description"] != "Team lunch" {
		t.Fatalf("alice's items = %v", items)
	}
	expect(t, w.fetch(w.mallory, s, a, alicePhoto, false), http.StatusNotFound)
	if got := w.surfaceData(w.bob, s, a)["total"]; got != "15.50" {
		t.Fatalf("bob's total = %v", got)
	}
}

func TestTheMonthlySumCountsTheCurrentMonthOnly(t *testing.T) {
	w := newWorld(t)
	pinClock(t, time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC))
	s := w.alicePrivate
	a := w.publish(w.alice, s, w.mustInstall(w.alice, s, "expense-tracker", nil))
	for _, e := range []struct {
		date   string
		amount float64
	}{{"2026-11-02", 10}, {"2026-10-31", 5}, {"2026-11-30", 2.5}, {"2025-11-15", 100}} {
		expect(t, w.alice.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "add_expense", map[string]any{
			"description": "x", "amount": e.amount, "spent_on": e.date, "category": "other"})), http.StatusOK)
	}
	data := w.surfaceData(w.alice, s, a)
	if data["month_total"] != "12.50" || data["total"] != "117.50" {
		t.Fatalf("summaries = %v", data)
	}
	widget, code := w.widgetData(w.alice, s, a, "spending")
	if code != http.StatusOK || widget["month_total"] != "12.50" {
		t.Fatalf("widget = %v (%d)", widget, code)
	}
	d := example(t)
	d.Summaries = map[string]Summary{"bad": {Kind: "sum", Field: "amount", MonthOf: "description"}}
	if _, err := d.Check(); err == nil {
		t.Fatal("month_of over a text field was accepted")
	}
}

func TestEquipmentOwnRecordVisibility(t *testing.T) {
	w := newWorld(t)
	s := w.crew()
	a := w.mustInstall(w.alice, s, "equipment-checkout", nil)
	a = w.publish(w.alice, s, w.view(w.alice, s, a))
	checkOut := func(u *user, tag string) *httptest.ResponseRecorder {
		return u.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "check_out", map[string]any{
			"equipment": tag, "borrower": "Someone", "checked_out_on": "2026-11-20", "condition": "good", "status": "out"}))
	}
	expect(t, checkOut(w.alice, "TAG-0001"), http.StatusOK)
	expect(t, checkOut(w.bob, "TAG-0002"), http.StatusOK)
	expect(t, checkOut(w.bob, "TAG-0003"), http.StatusOK)

	if items := w.items(w.bob, s, a); len(items) != 2 {
		t.Fatalf("bob reads %d records, want his 2", len(items))
	}
	if items := w.items(w.alice, s, a); len(items) != 3 {
		t.Fatalf("the data manager reads %d records, want 3", len(items))
	}
	if got := w.surfaceData(w.bob, s, a)["out"]; got != "2" {
		t.Fatalf("bob's count = %v", got)
	}
	if got := w.surfaceData(w.alice, s, a)["out"]; got != "3" {
		t.Fatalf("alice's count = %v", got)
	}
	if got := w.view(w.bob, s, a); got.Rows != 2 || got.Access.ReadRecords != access.ScopeOwn || got.Access.Design || got.Access.Publish {
		t.Fatalf("bob's view = %+v", got.Access)
	}
	if got := w.view(w.alice, s, a); got.Rows != 3 || got.Access.ReadRecords != access.ScopeAll {
		t.Fatalf("alice's view = %+v", got.Access)
	}
	q := decode[QueryResult](t, w.bob.do(http.MethodGet, appPath(s, a.ID, "/records/query"), nil))
	if len(q.Records) != 2 || q.Total != 2 {
		t.Fatalf("bob.s query = %+v", q)
	}
	bob := w.view(w.bob, s, a)
	expect(t, w.bob.do(http.MethodPatch, appPath(s, a.ID, ""), map[string]any{"version": bob.Version, "name": "Mine"}), http.StatusForbidden)
	expect(t, w.bob.do(http.MethodGet, appPath(s, a.ID, "/roles"), nil), http.StatusForbidden)

	aliceItem := w.items(w.alice, s, a)[0]["id"]
	bobItem := w.items(w.bob, s, a)[0]["id"]
	ret := func(u *user, id any, ctx map[string]any) *httptest.ResponseRecorder {
		c := map[string]any{"id": id, "status": "returned"}
		for k, v := range ctx {
			c[k] = v
		}
		return u.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "return_item", c))
	}
	if rec := ret(w.bob, bobItem, nil); rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusBadRequest {
		t.Fatalf("returning with no date: %d %s", rec.Code, rec.Body)
	}
	if rec := ret(w.bob, aliceItem, map[string]any{"returned_on": "2026-11-21"}); rec.Code == http.StatusOK {
		t.Fatalf("bob returned alice's item: %s", rec.Body)
	}
	expect(t, ret(w.bob, bobItem, map[string]any{"returned_on": "2026-11-21"}), http.StatusOK)
	if got := w.surfaceData(w.bob, s, a)["out"]; got != "1" {
		t.Fatalf("bob's count after returning = %v", got)
	}
	bobOther := w.items(w.alice, s, a)[2]["id"]
	expect(t, ret(w.alice, bobOther, map[string]any{"returned_on": "2026-11-22"}), http.StatusOK)
	if got := w.surfaceData(w.bob, s, a)["out"]; got != "0" {
		t.Fatalf("bob's count after the data manager returned his item = %v", got)
	}
	if got := w.surfaceData(w.alice, s, a)["out"]; got != "1" {
		t.Fatalf("alice's count = %v", got)
	}
	expect(t, ret(w.alice, aliceItem, map[string]any{"returned_on": "2026-11-22"}), http.StatusOK)
}

func TestInspectionNeedsABoardTheInstallerMayWrite(t *testing.T) {
	f := newFX(t)
	s := f.shared
	before := len(decode[struct{ Apps []App }](t, f.alice.do(http.MethodGet, appsPath(s, ""), nil)).Apps)
	expectCode(t, f.install(f.alice, s, "inspection", nil), http.StatusBadRequest, "app_template_board")
	expectCode(t, f.install(f.alice, s, "inspection", map[string]any{"board": map[string]any{"space_id": f.maint.ID, "board_id": f.board + 99}}),
		http.StatusBadRequest, "app_effect_target")
	expectCode(t, f.install(f.alice, s, "inspection", map[string]any{"board": map[string]any{"space_id": f.alicePrivate.ID + 99, "board_id": 1}}),
		http.StatusBadRequest, "app_effect_target")
	expectCode(t, f.install(f.alice, s, "inspection", map[string]any{"board": map[string]any{"space_id": f.otherShared.ID, "board_id": 1}}),
		http.StatusBadRequest, "app_effect_target")
	ops := f.e.createShared(f.owner, f.ws, "Ops")
	f.e.addMember(f.owner, ops, f.alice, access.RoleViewer)
	var opsBoard int64
	if err := f.e.db.QueryRow(`INSERT INTO boards (space_id, kind, name, created_by, updated_by) VALUES (?, 'team', 'Ops', ?, ?) RETURNING id`,
		ops.ID, f.owner.id, f.owner.id).Scan(&opsBoard); err != nil {
		t.Fatal(err)
	}
	expectCode(t, f.install(f.alice, s, "inspection", map[string]any{"board": map[string]any{"space_id": ops.ID, "board_id": opsBoard}}),
		http.StatusBadRequest, "app_effect_target")
	if after := len(decode[struct{ Apps []App }](t, f.alice.do(http.MethodGet, appsPath(s, ""), nil)).Apps); after != before {
		t.Fatalf("a refused install left %d apps behind", after-before)
	}
	expect(t, f.install(f.alice, s, "inspection", map[string]any{"board": map[string]any{"space_id": f.maint.ID}}), http.StatusBadRequest)
}

func (f *fx) inspect(u *user, a App, operation, site, result string, extra map[string]any) *httptest.ResponseRecorder {
	f.e.t.Helper()
	ctx := map[string]any{"site": site, "result": result}
	for k, v := range extra {
		ctx[k] = v
	}
	act := action(a, "submit_inspection", ctx)
	act.Operation = operation
	return u.do(http.MethodPost, appPath(f.shared, a.ID, "/actions"), act)
}

func TestAFailedInspectionMakesOneCardAndMovesTheWidget(t *testing.T) {
	f := newFX(t)
	s := f.shared
	app := f.mustInstall(f.alice, s, "inspection", map[string]any{"board": map[string]any{"space_id": f.maint.ID, "board_id": f.board}})
	if !app.Access.Publish {
		t.Fatalf("access = %+v", app.Access)
	}
	if app.NeedsBoard {
		t.Fatal("a board was chosen, and the app still says it needs one")
	}
	app = f.publish(f.alice, s, f.view(f.alice, s, app))
	cardsBefore := len(f.cards())
	data := func() map[string]any {
		d, code := f.widgetData(f.alice, s, app, "failures")
		if code != http.StatusOK {
			t.Fatalf("widget = %d", code)
		}
		return d
	}
	if d := data(); d["open_failures"] != "0" || d["total"] != "0" {
		t.Fatalf("widget before = %v", d)
	}
	capture := func(name string) map[string]any {
		return map[string]any{"place": where(nil), "signed": f.upload(f.alice, s, app, "signed", testPNG(t, 300, 100), 6000), "notes": name}
	}

	expect(t, f.inspect(f.alice, app, "op-pass-0001", "North gate", "pass", capture("")), http.StatusOK)
	bad := capture("")
	delete(bad, "notes")
	if rec := f.inspect(f.alice, app, "op-fail-0000", "East gate", "fail", bad); rec.Code == http.StatusOK {
		t.Fatalf("a failure without notes was accepted: %s", rec.Body)
	}
	f.work()
	if got := len(f.cards()); got != cardsBefore {
		t.Fatalf("cards = %d after a pass and a refusal", got)
	}
	if d := data(); d["open_failures"] != "0" || d["total"] != "1" {
		t.Fatalf("widget after a pass = %v", d)
	}

	failure := capture("Latch is broken")
	for i := 0; i < 3; i++ {
		expect(t, f.inspect(f.alice, app, "op-fail-0001", "East gate", "fail", failure), http.StatusOK)
	}
	f.work()
	f.work()
	cards := f.cards()
	if len(cards) != cardsBefore+1 {
		t.Fatalf("cards = %+v, want one more than before", cards)
	}
	if last := cards[len(cards)-1]; !strings.HasPrefix(last.Title, "Failed inspection: East gate (#") || last.Column != "todo" {
		t.Fatalf("card = %+v", last)
	}
	if d := data(); d["open_failures"] != "1" || d["total"] != "2" {
		t.Fatalf("widget after a failure = %v", d)
	}
	expect(t, f.inspect(f.alice, app, "op-fail-0002", "West gate", "fail", capture("Cracked")), http.StatusOK)
	f.work()
	if got := len(f.cards()); got != cardsBefore+2 {
		t.Fatalf("cards = %d", got)
	}
	if d := data(); d["open_failures"] != "2" {
		t.Fatalf("widget = %v", d)
	}
	id := f.items(f.alice, s, app)[2]["id"]
	expect(t, f.alice.do(http.MethodPost, appPath(s, app.ID, "/actions"), action(app, "close_inspection", map[string]any{"id": id, "status": "closed"})), http.StatusOK)
	f.work()
	if d := data(); d["open_failures"] != "1" {
		t.Fatalf("widget after fixing = %v", d)
	}
	if got := len(f.cards()); got != cardsBefore+2 {
		t.Fatalf("cards = %d after fixing", got)
	}
	if n := f.count(`SELECT count(*) FROM app_effects WHERE app_id = ?`, app.ID); n != 2 {
		t.Fatalf("effects of the app = %d", n)
	}
}

func TestACopyWithoutABoardCannotBePublishedUntilOneIsChosen(t *testing.T) {
	f := newFX(t)
	f.e.addMember(f.owner, f.shared, f.mallory, access.RoleEditor)
	var mine int64
	if err := f.e.db.QueryRow(`INSERT INTO boards (space_id, kind, name, created_by, updated_by) VALUES (?, 'team', 'Mine', ?, ?) RETURNING id`,
		f.shared.ID, f.owner.id, f.owner.id).Scan(&mine); err != nil {
		t.Fatal(err)
	}
	f.mustSubmit(f.alice, "op-fail-0001", "East gate", "fail")
	f.work()
	var recordsBefore, filesBefore, historyBefore, effectsBefore int
	_ = f.e.db.QueryRow(`SELECT count(*) FROM records WHERE collection_id IN (SELECT id FROM record_collections WHERE app_id IS NOT NULL AND name = 'records')`).Scan(&recordsBefore)
	_ = f.e.db.QueryRow(`SELECT count(*) FROM record_history`).Scan(&historyBefore)
	_ = f.e.db.QueryRow(`SELECT count(*) FROM app_attachments`).Scan(&filesBefore)
	_ = f.e.db.QueryRow(`SELECT count(*) FROM app_effects`).Scan(&effectsBefore)

	if _, err := f.e.db.Exec(`UPDATE apps SET icon = '🧾' WHERE id = ?`, f.app.ID); err != nil {
		t.Fatal(err)
	}
	rec := f.mallory.do(http.MethodPost, appPath(f.shared, f.app.ID, "/duplicate"), map[string]any{"name": "My inspections"})
	expect(t, rec, http.StatusCreated)
	if strings.Contains(rec.Body.String(), "East gate") || strings.Contains(rec.Body.String(), "leaking") {
		t.Fatalf("the copy carries a record: %s", rec.Body)
	}
	copyApp := decode[App](t, rec)
	if copyApp.ID == f.app.ID || copyApp.Name != "My inspections" || copyApp.Icon != "🧾" || copyApp.Live != nil || copyApp.Rows != 0 || !copyApp.NeedsBoard {
		t.Fatalf("copy = %+v", copyApp)
	}
	for table, want := range map[string]int{"records": recordsBefore, "record_history": historyBefore, "app_attachments": filesBefore, "app_effects": effectsBefore} {
		if got := f.tableCount(table); got != want {
			t.Errorf("%s: %d rows after copying, was %d", table, got, want)
		}
	}
	if n := f.count(`SELECT count(*) FROM app_roles WHERE app_id = ` + fmt.Sprint(copyApp.ID)); n != 0 {
		t.Fatalf("the copy holds %d role rows", n)
	}
	got := f.view(f.mallory, f.shared, copyApp)
	raw, _ := json.Marshal(got.Draft)
	if strings.Contains(string(raw), fmt.Sprintf(`"space_id":%d`, f.maint.ID)) || strings.Contains(string(raw), fmt.Sprintf(`"board_id":%d`, f.board)) {
		t.Fatalf("the copy still names the original's targets: %s", raw)
	}
	if !strings.Contains(string(raw), "Fix {{site}}") || !strings.Contains(string(raw), `"create_card"`) {
		t.Fatalf("the copy lost its effects: %s", raw)
	}

	expectCode(t, f.mallory.do(http.MethodPost, appPath(f.shared, copyApp.ID, "/publish"), map[string]any{"version": got.Version, "acknowledge": []SchemaChange{}}),
		http.StatusBadRequest, "app_effect_target_unset")
	choose := func(space, board int64) *httptest.ResponseRecorder {
		return f.mallory.do(http.MethodPost, appPath(f.shared, copyApp.ID, "/effect-board"),
			map[string]any{"version": got.Version, "space_id": space, "board_id": board})
	}
	expectCode(t, choose(f.maint.ID, f.board), http.StatusBadRequest, "app_effect_target")
	chosen := choose(f.shared.ID, mine)
	expect(t, chosen, http.StatusOK)
	next := decode[App](t, chosen)
	if next.NeedsBoard || next.Version <= got.Version {
		t.Fatalf("after choosing = %+v", next)
	}
	expect(t, f.mallory.do(http.MethodPost, appPath(f.shared, copyApp.ID, "/effect-board"),
		map[string]any{"version": next.Version, "space_id": f.shared.ID, "board_id": mine}), http.StatusBadRequest)
	expect(t, f.mallory.do(http.MethodPost, appPath(f.shared, copyApp.ID, "/publish"), map[string]any{"version": next.Version, "acknowledge": []SchemaChange{}}), http.StatusOK)

	if src := f.view(f.alice, f.shared, f.app); src.Version != f.app.Version+0 && src.Rows != 1 {
		t.Fatalf("source = %+v", src)
	}
	bobCopy := f.view(f.alice, f.shared, copyApp)
	expect(t, f.bob.do(http.MethodPost, appPath(f.shared, copyApp.ID, "/effect-board"), map[string]any{"version": bobCopy.Version, "space_id": f.shared.ID, "board_id": mine}), http.StatusForbidden)
}

func TestDuplicatingLeaksNothingTheCopierCannotRead(t *testing.T) {
	f := newFX(t)
	s := f.shared
	f.e.addMember(f.owner, s, f.mallory, access.RoleEditor)
	f.mustSubmit(f.alice, "op-fail-0001", "East gate", "fail")
	f.mustSetRolesFor()
	expect(t, f.mallory.do(http.MethodPost, appPath(s, f.app.ID, "/duplicate"), map[string]any{}), http.StatusNotFound)
	outsider := f.stranger
	expect(t, outsider.do(http.MethodPost, appPath(s, f.app.ID, "/duplicate"), map[string]any{}), http.StatusNotFound)
	expect(t, f.mallory.do(http.MethodPost, appPath(in(f.other, s), f.app.ID, "/duplicate"), map[string]any{}), http.StatusNotFound)

	crew := f.e.createShared(f.owner, f.ws, "Elsewhere")
	f.e.addMember(f.owner, crew, f.bob, access.RoleEditor)
	rec := f.bob.do(http.MethodPost, appPath(s, f.app.ID, "/duplicate"), map[string]any{"space_id": crew.ID})
	expect(t, rec, http.StatusCreated)
	if strings.Contains(rec.Body.String(), "East gate") {
		t.Fatalf("a record is in the copy: %s", rec.Body)
	}
	copyApp := decode[App](t, rec)
	if copyApp.SpaceID != crew.ID || copyApp.Rows != 0 || copyApp.Live != nil {
		t.Fatalf("copy = %+v", copyApp)
	}
	if n := f.count(fmt.Sprintf(`SELECT count(*) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = %d AND name = 'records')`, copyApp.ID)); n != 0 {
		t.Fatalf("copy has %d rows", n)
	}
	if copyApp.Access.Restricted {
		t.Fatalf("the copy kept the source's restrictions: %+v", copyApp.Access)
	}
	expect(t, f.bob.do(http.MethodPost, appPath(s, f.app.ID, "/duplicate"), map[string]any{"source": "draft", "space_id": crew.ID}), http.StatusForbidden)
	expect(t, f.bob.do(http.MethodPost, appPath(s, f.app.ID, "/duplicate"), map[string]any{"source": "later", "space_id": crew.ID}), http.StatusBadRequest)
	expect(t, f.bob.do(http.MethodPost, appPath(s, f.app.ID, "/duplicate"), map[string]any{"space_id": f.alicePrivate.ID}), http.StatusNotFound)
	expect(t, f.bob.do(http.MethodPost, appPath(s, f.app.ID, "/duplicate"), map[string]any{"space_id": f.maint.ID}), http.StatusForbidden)
	draft := f.draft(f.alice, s, "Draft only")
	expect(t, f.bob.do(http.MethodPost, appPath(s, draft.ID, "/duplicate"), map[string]any{"space_id": crew.ID}), http.StatusConflict)
	expect(t, f.bob.do(http.MethodPost, appPath(s, f.app.ID, "/duplicate"), map[string]any{}), http.StatusForbidden)
	if n := f.count(fmt.Sprintf(`SELECT count(*) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = %d AND name = 'records')`, f.app.ID)); n != 1 {
		t.Fatalf("the source has %d rows", n)
	}
}

func (f *fx) mustSetRolesFor() {
	f.w().mustSetRoles(f.alice, f.shared, f.app,
		grant(f.alice.id, access.AppBuilder, access.AppPublisher, access.AppDataManager),
		grant(f.bob.id, access.AppUser))
}

func TestDuplicatingAnAppWithAPhotoCopiesNoPhoto(t *testing.T) {
	w := newWorld(t)
	s := w.crew()
	a := w.publish(w.alice, s, w.mustInstall(w.alice, s, "expense-tracker", nil))
	photo := w.upload(w.alice, s, a, "receipt", testPNG(t, 100, 100), 4000)
	expect(t, w.alice.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "add_expense", map[string]any{
		"description": "Secret gift", "amount": 99, "spent_on": "2026-11-02", "category": "other", "receipt": []any{photo}})), http.StatusOK)
	files := w.files(s, a)

	rec := w.bob.do(http.MethodPost, appPath(s, a.ID, "/duplicate"), map[string]any{"space_id": w.bobPrivate.ID})
	expect(t, rec, http.StatusCreated)
	copyApp := decode[App](t, rec)
	if strings.Contains(rec.Body.String(), "Secret gift") || strings.Contains(rec.Body.String(), photo) {
		t.Fatalf("the copy carries the record: %s", rec.Body)
	}
	if copyApp.Rows != 0 || len(w.files(w.bobPrivate, copyApp)) != 0 {
		t.Fatalf("copy = %+v, files %v", copyApp, w.files(w.bobPrivate, copyApp))
	}
	copyApp = w.publish(w.bob, w.bobPrivate, w.view(w.bob, w.bobPrivate, copyApp))
	if rec := w.fetch(w.bob, w.bobPrivate, copyApp, photo, false); rec.Code == http.StatusOK {
		t.Fatalf("the copy served the original's photo: %d", rec.Code)
	}
	if rec := w.fetch(w.bob, s, a, photo, false); rec.Code == http.StatusOK {
		t.Fatalf("bob read alice's photo: %d", rec.Code)
	}
	if got := w.files(s, a); fmt.Sprint(got) != fmt.Sprint(files) {
		t.Fatalf("the source's files changed: %v -> %v", files, got)
	}
	expect(t, w.bob.do(http.MethodPost, appPath(w.bobPrivate, copyApp.ID, "/actions"), action(copyApp, "add_expense", map[string]any{
		"description": "Mine", "amount": 1, "spent_on": "2026-11-03", "category": "food"})), http.StatusOK)
	if items := w.items(w.alice, s, a); len(items) != 1 {
		t.Fatalf("the source has %d records", len(items))
	}
}

func TestASharedInstallIsNeverLeftWithoutSomeoneToManageItsRoles(t *testing.T) {
	w := newWorld(t)
	s := w.crew()
	a := w.publish(w.alice, s, w.mustInstall(w.alice, s, "equipment-checkout", nil))
	if got := w.view(w.owner, s, a); got.Access.ManageRoles || got.Access.ReadRecords == access.ScopeAll {
		t.Fatalf("the admin's access while alice builds the app = %+v", got.Access)
	}
	expect(t, w.owner.do(http.MethodPut, appPath(s, a.ID, "/roles"), map[string]any{"grants": []map[string]any{
		{"user_id": w.owner.id, "roles": []string{"data_manager"}},
		{"user_id": nil, "roles": []string{"user"}},
	}}), http.StatusForbidden)

	if _, err := w.e.db.Exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, s.ID, w.alice.id); err != nil {
		t.Fatal(err)
	}
	if got := w.view(w.bob, s, a); got.Access.ManageRoles || got.Access.ReadRecords != access.ScopeOwn {
		t.Fatalf("bob's access = %+v", got.Access)
	}
	expect(t, w.owner.do(http.MethodGet, appPath(s, a.ID, "/roles"), nil), http.StatusOK)
	if got := w.view(w.owner, s, a); !got.Access.ManageRoles || got.Access.Design || got.Access.Publish || got.Access.ReadRecords == access.ScopeAll {
		t.Fatalf("the admin's access to a stranded app = %+v", got.Access)
	}
	expect(t, w.owner.do(http.MethodPut, appPath(s, a.ID, "/roles"), map[string]any{"grants": []map[string]any{
		{"user_id": w.bob.id, "roles": []string{"builder", "data_manager"}},
		{"user_id": nil, "roles": []string{"user"}},
	}}), http.StatusOK)
	if got := w.view(w.bob, s, a); !got.Access.ManageRoles || got.Access.ReadRecords != access.ScopeAll {
		t.Fatalf("bob's access after the grant = %+v", got.Access)
	}
	if got := w.view(w.owner, s, a); got.Access.ManageRoles {
		t.Fatalf("the admin keeps managing roles after handing the app over: %+v", got.Access)
	}
}

func TestOnlyAnAdministratorKeepsTheRightToManageRoles(t *testing.T) {
	w := newWorld(t)
	s := w.crew()
	a := w.publish(w.alice, s, w.mustInstall(w.alice, s, "equipment-checkout", nil))
	expect(t, w.bob.do(http.MethodPut, appPath(s, a.ID, "/roles"), map[string]any{"grants": []map[string]any{
		{"user_id": w.bob.id, "roles": []string{"data_manager"}}}}), http.StatusForbidden)
}

func TestAMonthlySumIgnoresValuesThatAreNotDates(t *testing.T) {
	w := newWorld(t)
	pinClock(t, time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC))
	s := w.alicePrivate
	a := w.publish(w.alice, s, w.mustInstall(w.alice, s, "expense-tracker", nil))
	expect(t, w.alice.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "add_expense", map[string]any{
		"description": "x", "amount": 10, "spent_on": "2026-11-02", "category": "other"})), http.StatusOK)
	for _, bad := range []string{`2026-11-31`, `2026-11-xx`, `2026-11-`} {
		if err := insertAppRecord(w.e.db, a.ID, `{"description":"old","amount":1000,"spent_on":"`+bad+`","category":"other"}`, w.alice.id, w.alice.id, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := w.surfaceData(w.alice, s, a)["month_total"]; got != "10.00" {
		t.Fatalf("month_total = %v, want only the row with a real date", got)
	}
}

func TestAMonthlySummaryRequiresTheCapability(t *testing.T) {
	all, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	var d Definition
	for _, tpl := range all {
		if tpl.ID == "expense-tracker" {
			d = tpl.Definition
		}
	}
	got, err := d.Check()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got.Requires, SummaryMonthCapability) || !slices.Contains(Capabilities(), SummaryMonthCapability) {
		t.Fatalf("requires = %v", got.Requires)
	}
	d, err = cloneDefinition(d)
	if err != nil {
		t.Fatal(err)
	}
	for name, sum := range d.Summaries {
		sum.MonthOf = ""
		d.Summaries[name] = sum
	}
	if got, err = d.Check(); err != nil || slices.Contains(got.Requires, SummaryMonthCapability) {
		t.Fatalf("summaries over every row need no new capability: %v %v", got.Requires, err)
	}
}

func TestTheInspectionTemplateWorksInThePreview(t *testing.T) {
	f := newFX(t)
	s := f.shared
	app := f.mustInstall(f.alice, s, "inspection", map[string]any{"board": map[string]any{"space_id": f.maint.ID, "board_id": f.board}})
	start := f.mustPreview(f.alice, s, app, PreviewRequest{})
	step := func(result, notes string) PreviewReply {
		ctx := map[string]any{"site": "East gate", "result": result, "place": where(nil)}
		if notes != "" {
			ctx["notes"] = notes
		}
		return f.mustPreview(f.alice, s, app, PreviewRequest{Rows: start.Rows, Action: &ClientAction{
			Name: "submit_inspection", SurfaceID: SurfaceID(app.ID), SourceComponentID: "submit", Context: ctx}})
	}
	if pass := step("pass", ""); len(pass.Effects) != 0 || len(pass.Rows) != len(start.Rows)+1 {
		t.Fatalf("a pass in the preview = %d effects, %d rows", len(pass.Effects), len(pass.Rows))
	}
	fail := step("fail", "Latch is broken")
	if len(fail.Effects) != 1 || fail.Effects[0].Kind != EffectCreateCard || fail.Effects[0].Error != nil ||
		fail.Effects[0].Status != StateSimulated || !strings.HasPrefix(fail.Effects[0].Detail.Title, "Failed inspection: East gate (#") {
		t.Fatalf("a failure in the preview = %+v", fail.Effects)
	}
	rec := f.alice.do(http.MethodPost, appPath(s, app.ID, "/actions/preview"), map[string]any{
		"name": "submit_inspection", "surfaceId": SurfaceID(app.ID), "sourceComponentId": "submit",
		"context": map[string]any{"site": "East gate", "result": "fail", "notes": "Latch is broken", "place": where(nil)}})
	expect(t, rec, http.StatusOK)
	if p := decode[Preview](t, rec); len(p.Effects) != 1 || p.Effects[0].Error != nil {
		t.Fatalf("simulated = %+v", p)
	}
	f.work()
	if n := f.count(`SELECT count(*) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, app.ID) + f.count(`SELECT count(*) FROM app_effects WHERE app_id = ?`, app.ID); n != 0 {
		t.Fatalf("a preview made %d rows", n)
	}
}

func TestAReturnInThePreviewNeverReadsTheAppsRows(t *testing.T) {
	w := newWorld(t)
	s := w.crew()
	app := w.mustInstall(w.alice, s, "equipment-checkout", nil)
	start := w.mustPreview(w.alice, s, app, PreviewRequest{})
	if len(start.Rows) == 0 {
		t.Fatal("the preview has no sample rows")
	}
	ret := map[string]any{"name": "return_item", "surfaceId": SurfaceID(app.ID), "sourceComponentId": "return",
		"context": map[string]any{"id": start.Rows[0].ID, "status": "returned", "returned_on": "2026-11-21"}}
	rec := w.alice.do(http.MethodPost, appPath(s, app.ID, "/actions/preview"), ret)
	expect(t, rec, http.StatusOK)
	if p := decode[Preview](t, rec); len(p.Effects) != 0 {
		t.Fatalf("effects = %+v", p.Effects)
	}
	var n int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, app.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the app holds %d rows (%v)", n, err)
	}
}

func TestAnAppNeverAimsAtAnotherWorkspace(t *testing.T) {
	f := newFX(t)
	if _, err := f.e.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, f.other, f.alice.id); err != nil {
		t.Fatal(err)
	}
	f.e.addMember(f.stranger, f.otherShared, f.alice, access.RoleEditor)
	var abroad int64
	if err := f.e.db.QueryRow(`INSERT INTO boards (space_id, kind, name, created_by, updated_by) VALUES (?, 'team', 'Theirs', ?, ?) RETURNING id`,
		f.otherShared.ID, f.stranger.id, f.stranger.id).Scan(&abroad); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.e.s.access.CanWrite(f.ctx(), f.alice.id, f.otherShared.ID); err != nil || !ok {
		t.Fatalf("alice can't write the other workspace's space: %v %v", ok, err)
	}
	aimed, err := cloneDefinition(f.inspections())
	if err != nil {
		t.Fatal(err)
	}
	for name, act := range aimed.Actions {
		for i := range act.Effects {
			if act.Effects[i].Kind == EffectCreateCard {
				act.Effects[i].SpaceID, act.Effects[i].BoardID = f.otherShared.ID, abroad
			}
		}
		aimed.Actions[name] = act
	}

	expectCode(t, f.alice.do(http.MethodPost, appsPath(f.shared, ""), map[string]any{"name": "Abroad", "definition": aimed}),
		http.StatusBadRequest, "app_effect_target")
	home := f.mustInstall(f.alice, f.shared, "inspection", map[string]any{"board": map[string]any{"space_id": f.maint.ID, "board_id": f.board}})
	expectCode(t, f.alice.do(http.MethodPatch, appPath(f.shared, home.ID, ""), map[string]any{"version": home.Version, "definition": aimed}),
		http.StatusBadRequest, "app_effect_target")
	expectCode(t, f.install(f.alice, f.shared, "inspection", map[string]any{"board": map[string]any{"space_id": f.otherShared.ID, "board_id": abroad}}),
		http.StatusBadRequest, "app_effect_target")

	if err := f.e.s.clearForeignTargets(f.ctx(), f.shared.WorkspaceID, Actor{UserID: f.alice.id}, &aimed); err != nil {
		t.Fatal(err)
	}
	if left := aimed.unsetTargets(); len(left) == 0 {
		t.Fatal("the copy kept a target in another workspace")
	}
	kept, err := cloneDefinition(f.inspections())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.e.s.clearForeignTargets(f.ctx(), f.shared.WorkspaceID, Actor{UserID: f.alice.id}, &kept); err != nil {
		t.Fatal(err)
	}
	if len(kept.unsetTargets()) != 0 {
		t.Fatal("a target the copier may write was cleared")
	}
	for _, act := range aimed.Actions {
		for _, e := range act.Effects {
			if e.SpaceID == f.otherShared.ID {
				t.Fatalf("an effect still names the other workspace's space: %+v", e)
			}
		}
	}
}

func TestTemplatesShowAChoiceByItsLabel(t *testing.T) {
	all, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range all {
		choices := map[string]Field{}
		for _, f := range tpl.Definition.Collection.Fields {
			if f.Type == TypeChoice {
				choices[f.Name] = f
				for _, o := range f.Options {
					if _, ok := f.OptionLabels[o]; !ok {
						t.Errorf("%s: option %q of %s has no label", tpl.ID, o, f.Name)
					}
				}
			}
		}
		for _, screen := range tpl.Definition.Screens {
			for _, raw := range screen.Components {
				var c map[string]any
				if err := json.Unmarshal(raw, &c); err != nil {
					t.Fatal(err)
				}
				if c["component"] != "Text" && c["component"] != "Stat" {
					continue
				}
				for _, prop := range []string{"text", "value"} {
					b, _ := c[prop].(map[string]any)
					path, _ := b["path"].(string)
					name := strings.TrimPrefix(strings.TrimPrefix(path, "/"+RecordKey+"/"), "/")
					if _, isChoice := choices[name]; isChoice {
						t.Errorf("%s: %s shows the stored text of the choice %s: bind to _labels/%s", tpl.ID, c["id"], name, name)
					}
				}
			}
		}
	}
}

func TestTheExpenseDetailShowsTheCategoryByItsLabel(t *testing.T) {
	w := newWorld(t)
	s := w.alicePrivate
	a := w.publish(w.alice, s, w.mustInstall(w.alice, s, "expense-tracker", nil))
	expect(t, w.alice.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "add_expense", map[string]any{
		"description": "Lunch", "amount": 12, "spent_on": "2026-11-02", "category": "food"})), http.StatusOK)
	items := w.items(w.alice, s, a)
	if len(items) != 1 || items[0]["category"] != "food" {
		t.Fatalf("items = %v", items)
	}
	if labels, _ := items[0][LabelsKey].(map[string]any); labels["category"] != "Food" {
		t.Fatalf("item labels = %v", items[0][LabelsKey])
	}
	rec := w.alice.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "open_expense", map[string]any{"id": items[0]["id"]}))
	expect(t, rec, http.StatusOK)
	if body := rec.Body.String(); !strings.Contains(body, `"_labels":{"category":"Food"}`) {
		t.Fatalf("the record opened has no label: %s", body)
	}
}

func TestTheUsageDashboardNeedsApprovalAndShowsOwnNumbers(t *testing.T) {
	w := newWorld(t)
	w.e.s.WithPlatform(Platform{Sources: datasource.Sources{Storage: func(_ context.Context, _, userID int64) (quota.SpaceUsage, bool, error) {
		return quota.SpaceUsage{Total: userID * megabyte, Limit: 100 * megabyte}, true, nil
	}}})
	tpl := bundledTemplate(t, "usage-dashboard")
	if tpl.RecommendedSpace != "private" || tpl.Roles != nil {
		t.Fatalf("space %s, roles %+v", tpl.RecommendedSpace, tpl.Roles)
	}
	storage, ai := tpl.Definition.DataSources["storage"], tpl.Definition.DataSources["ai"]
	if storage.Kind != "storage_usage" || !slices.Equal(storage.Read, []string{"used_mb", "quota_mb", "used_percent"}) {
		t.Fatalf("storage = %+v", storage)
	}
	if ai.Kind != "ai_usage" || !slices.Equal(ai.Read, []string{"tokens_by_day", "tokens_today", "tokens_30_days", "limit_5h_percent", "limit_week_percent", "limit_resets_at"}) {
		t.Fatalf("ai = %+v", ai)
	}
	widget := tpl.Definition.Contributions.Widgets[0]
	if widget.Kind != WidgetKindScreen || widget.Screen != "dashboard" || tpl.Definition.Contributions.Pin == nil {
		t.Fatalf("contributions = %+v", tpl.Definition.Contributions)
	}
	if !usageChartBound(t, tpl.Definition) {
		t.Fatal("the dashboard has no area chart over the viewer's tokens by day")
	}

	alice := w.mustInstall(w.alice, w.alicePrivate, "usage-dashboard", nil)
	if w.tableCount("app_data_source_approvals") != 0 {
		t.Fatal("installing recorded an approval")
	}
	if slots := usageSlots(t, w.alice, w.alicePrivate, alice); len(slots) != 2 || slots["storage"] != ApprovalNone || slots["ai"] != ApprovalNone {
		t.Fatalf("slots after install = %v", slots)
	}
	expectCode(t, publishDraft(t, w.alice, w.alicePrivate, alice), http.StatusConflict, "app_data_source_unapproved")
	approveUsageSlot(t, w, w.alice, w.alicePrivate, alice, "storage")
	expectCode(t, publishDraft(t, w.alice, w.alicePrivate, alice), http.StatusConflict, "app_data_source_unapproved")
	approveUsageSlot(t, w, w.alice, w.alicePrivate, alice, "ai")
	expect(t, publishDraft(t, w.alice, w.alicePrivate, alice), http.StatusOK)
	if got := usedMB(t, w.alice, w.alicePrivate, alice); got != float64(w.alice.id) {
		t.Fatalf("the first install shows used_mb %v, want %v", got, w.alice.id)
	}

	bob := w.mustInstall(w.bob, w.bobPrivate, "usage-dashboard", nil)
	if slots := usageSlots(t, w.bob, w.bobPrivate, bob); slots["storage"] != ApprovalNone || slots["ai"] != ApprovalNone {
		t.Fatalf("the second install inherited an approval: %v", slots)
	}
	expectCode(t, publishDraft(t, w.bob, w.bobPrivate, bob), http.StatusConflict, "app_data_source_unapproved")
	approveUsageSlot(t, w, w.bob, w.bobPrivate, bob, "")
	expect(t, publishDraft(t, w.bob, w.bobPrivate, bob), http.StatusOK)
	if got := usedMB(t, w.bob, w.bobPrivate, bob); got != float64(w.bob.id) {
		t.Fatalf("the second install shows used_mb %v, want %v", got, w.bob.id)
	}
}

func bundledTemplate(t *testing.T, id string) Template {
	t.Helper()
	all, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range all {
		if tpl.ID == id {
			return tpl
		}
	}
	t.Fatalf("no %s template", id)
	return Template{}
}

func usageChartBound(t *testing.T, def Definition) bool {
	t.Helper()
	for _, screen := range def.Screens {
		for _, raw := range screen.Components {
			var c struct {
				Component string `json:"component"`
				Variant   string `json:"variant"`
				Stacked   bool   `json:"stacked"`
				Data      struct {
					Path string `json:"path"`
				} `json:"data"`
			}
			if err := json.Unmarshal(raw, &c); err != nil {
				t.Fatal(err)
			}
			if c.Component == "Chart" && c.Variant == "area" && c.Stacked && c.Data.Path == "/_sources/ai/tokens_by_day" {
				return true
			}
		}
	}
	return false
}

func usageSlots(t *testing.T, u *user, s access.Space, a App) map[string]string {
	t.Helper()
	rec := u.do(http.MethodGet, appPath(s, a.ID, "/data-sources"), nil)
	expect(t, rec, http.StatusOK)
	out := map[string]string{}
	for _, slot := range decode[DataSourceStatus](t, rec).Slots {
		out[slot.Slot] = slot.Status
	}
	return out
}

func approveUsageSlot(t *testing.T, w *world, u *user, s access.Space, a App, only string) {
	t.Helper()
	rec := u.do(http.MethodGet, appPath(s, a.ID, "/data-sources"), nil)
	expect(t, rec, http.StatusOK)
	for _, slot := range decode[DataSourceStatus](t, rec).Slots {
		if slot.Status == ApprovalApproved || (only != "" && slot.Slot != only) {
			continue
		}
		asked := u.do(http.MethodPost, appPath(s, a.ID, "/data-sources/"+slot.Slot+"/request"), map[string]any{"contract_hash": slot.ContractHash})
		expect(t, asked, http.StatusOK)
		expect(t, w.owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/data-source-approvals/%d/approve", w.ws, decode[DataSourceApproval](t, asked).ID), map[string]any{}), http.StatusOK)
	}
}

func publishDraft(t *testing.T, u *user, s access.Space, a App) *httptest.ResponseRecorder {
	t.Helper()
	cur := decode[App](t, u.do(http.MethodGet, appPath(s, a.ID, ""), nil))
	return u.do(http.MethodPost, appPath(s, a.ID, "/publish"), map[string]any{"version": cur.Version, "acknowledge": []SchemaChange{}})
}

func usedMB(t *testing.T, u *user, s access.Space, a App) float64 {
	t.Helper()
	rec := u.do(http.MethodGet, appPath(s, a.ID, "/surface"), nil)
	expect(t, rec, http.StatusOK)
	slot, ok := sourcesOf(t, decode[[]map[string]any](t, rec))["storage"].(map[string]any)
	if !ok {
		t.Fatalf("no storage slot in %s", rec.Body)
	}
	n, ok := slot["used_mb"].(float64)
	if !ok {
		t.Fatalf("used_mb = %#v", slot["used_mb"])
	}
	return n
}

func serverMonitor(t *testing.T) Template {
	t.Helper()
	all, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range all {
		if tpl.ID == "server-monitor" {
			return tpl
		}
	}
	t.Fatal("no server-monitor template")
	return Template{}
}

func TestTheServerMonitorIsTheOperatorsOnly(t *testing.T) {
	tpl := serverMonitor(t)
	if tpl.RecommendedSpace != "private" || tpl.Roles != nil {
		t.Fatalf("space %s, roles %+v", tpl.RecommendedSpace, tpl.Roles)
	}
	if !strings.Contains(strings.ToLower(tpl.Description), "operator") {
		t.Fatalf("description = %q", tpl.Description)
	}
	slot := tpl.Definition.DataSources["host"]
	wantRead := []string{
		"cpu_last_hour", "cpu_percent", "disk_total_bytes", "disk_used_bytes", "load_1m",
		"memory_last_hour", "memory_total_bytes", "memory_used_bytes", "network_last_hour",
	}
	if slot.Kind != "host_metrics" || !slices.Equal(slices.Sorted(slices.Values(slot.Read)), wantRead) {
		t.Fatalf("host slot = %+v", slot)
	}
	if len(tpl.Definition.Screens) != 1 || tpl.Definition.Entry != "monitor" || tpl.Definition.Screens[0].Name != "monitor" {
		t.Fatalf("screens = %+v, entry %s", tpl.Definition.Screens, tpl.Definition.Entry)
	}
	pinned := map[string]bool{}
	for _, raw := range tpl.Definition.Screens[0].Components {
		var c struct {
			ID        string `json:"id"`
			Component string `json:"component"`
			Variant   string `json:"variant"`
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		pinned[c.ID] = true
		switch c.ID {
		case "monitor-cpu-chart", "monitor-network-chart":
			if c.Component != "Chart" || c.Variant != "line" {
				t.Fatalf("%s = %s %s", c.ID, c.Component, c.Variant)
			}
		case "monitor-memory-chart":
			if c.Component != "Chart" || c.Variant != "area" {
				t.Fatalf("memory chart = %s %s", c.Component, c.Variant)
			}
		case "monitor-note":
			if c.Component != "Markdown" {
				t.Fatalf("note = %s", c.Component)
			}
		}
	}
	for _, id := range []string{
		"monitor-cpu", "monitor-memory-used", "monitor-memory-total", "monitor-disk-used", "monitor-disk-total", "monitor-load",
		"monitor-cpu-chart", "monitor-memory-chart", "monitor-network-chart", "monitor-note", "monitor-incidents", "monitor-save",
	} {
		if !pinned[id] {
			t.Errorf("missing pinned id %s", id)
		}
	}
	w := tpl.Definition.Contributions.Widgets
	if len(w) != 1 || w[0].ID != "monitor" || w[0].Kind != WidgetKindScreen || w[0].Screen != "monitor" ||
		tpl.Definition.Contributions.Pin == nil || tpl.Definition.Contributions.Pin.Screen != "monitor" {
		t.Fatalf("contributions = %+v", tpl.Definition.Contributions)
	}
	if _, ok := tpl.Definition.Actions["log_incident"]; !ok || tpl.Definition.Actions["log_incident"].Kind != ActionInsert {
		t.Fatalf("actions = %+v", tpl.Definition.Actions)
	}

	x := newHostWorld(t)
	at := time.Date(2026, 11, 30, 12, 1, 0, 0, time.UTC)
	sample := hostmetrics.Sample{
		At: at, MemUsedBytes: 4 << 30, MemTotalBytes: 16 << 30, Load1: 0.42,
		HasCPU: true, CPUPercent: 12.5, HasNet: true, NetRxPerSec: 1000, NetTxPerSec: 200,
	}
	x.e.s.WithPlatform(Platform{Sources: datasource.Sources{}.WithHost(
		func(context.Context) (hostmetrics.Snapshot, error) {
			return hostmetrics.Snapshot{Latest: sample, HasLatest: true, History: []hostmetrics.Sample{sample}, Disk: hostmetrics.Disk{UsedBytes: 30 << 30, TotalBytes: 120 << 30}, HasDisk: true}, nil
		},
		auth.OperatorCheck(x.e.db),
	)})

	listed := decode[struct{ Templates []TemplateInfo }](t, x.alice.do(http.MethodGet, templatesPath(x.ws), nil)).Templates
	seen := false
	for _, info := range listed {
		if info.ID == "server-monitor" {
			seen = true
		}
	}
	if !seen {
		t.Fatal("a member was not shown the server monitor")
	}

	priv := x.e.private(x.owner, x.ws)
	app := x.mustInstall(x.owner, priv, "server-monitor", nil)
	req := x.requestMonitor(x.owner, priv, app)
	expect(t, x.decide(x.owner, x.ws, req.ID, "approve"), http.StatusOK)
	app = x.world.publish(x.owner, priv, x.view(x.owner, priv, app))
	slotValues := x.monitorSlot(x.owner, priv, app)
	if slotValues["cpu_percent"] != 12.5 || slotValues["memory_used_bytes"] != float64(4<<30) || slotValues["memory_total_bytes"] != float64(16<<30) ||
		slotValues["disk_used_bytes"] != float64(30<<30) || slotValues["disk_total_bytes"] != float64(120<<30) || slotValues["load_1m"] != 0.42 || slotValues[UnavailableKey] != nil {
		t.Fatalf("the operator got %v", slotValues)
	}
	network, _ := slotValues["network_last_hour"].(map[string]any)
	lines, _ := network["series"].([]any)
	if len(lines) != 2 {
		t.Fatalf("network series = %v", network)
	}
	expect(t, x.owner.do(http.MethodPost, appPath(priv, app.ID, "/actions"), action(app, "log_incident", map[string]any{
		"what": "Disk filled", "on": "2026-11-30", "notes": "Cleared old logs",
	})), http.StatusOK)
	if items := x.items(x.owner, priv, app); len(items) != 1 || items[0]["what"] != "Disk filled" {
		t.Fatalf("incidents = %v", items)
	}

	rec := x.owner.do(http.MethodPost, appPath(priv, app.ID, "/duplicate"), map[string]any{"space_id": x.shared.ID, "name": "Shared monitor"})
	expect(t, rec, http.StatusCreated)
	shared := decode[App](t, rec)
	sharedReq := x.requestMonitor(x.owner, x.shared, shared)
	expect(t, x.decide(x.owner, x.ws, sharedReq.ID, "approve"), http.StatusOK)
	shared = x.world.publish(x.owner, x.shared, x.view(x.owner, x.shared, shared))
	if got := x.monitorSlot(x.bob, x.shared, shared); got[UnavailableKey] != true || got["cpu_percent"] != nil || len(got) != 1 {
		t.Fatalf("a member of the shared copy got %v", got)
	}
	if got := x.monitorSlot(x.owner, x.shared, shared); got["cpu_percent"] != 12.5 {
		t.Fatalf("the operator's shared copy got %v", got)
	}

	other := x.mustInstall(x.stranger, x.otherShared, "server-monitor", nil)
	otherReq := x.requestMonitor(x.stranger, x.otherShared, other)
	expectCode(t, x.decide(x.stranger, x.other, otherReq.ID, "approve"), http.StatusForbidden, string(apierr.CodeOperatorOnly))
	cur := x.view(x.stranger, x.otherShared, other)
	expectCode(t, x.stranger.do(http.MethodPost, appPath(x.otherShared, other.ID, "/publish"), map[string]any{"version": cur.Version, "acknowledge": []SchemaChange{}}),
		http.StatusConflict, string(apierr.CodeAppDataSourceUnapproved))
}

func (x *hostWorld) requestMonitor(u *user, s access.Space, a App) DataSourceApproval {
	x.e.t.Helper()
	rec := u.do(http.MethodGet, appPath(s, a.ID, "/data-sources"), nil)
	expect(x.e.t, rec, http.StatusOK)
	hash := decode[DataSourceStatus](x.e.t, rec).Slots[0].ContractHash
	rec = u.do(http.MethodPost, appPath(s, a.ID, "/data-sources/host/request"), map[string]any{"contract_hash": hash})
	expect(x.e.t, rec, http.StatusOK)
	return decode[DataSourceApproval](x.e.t, rec)
}

func (x *hostWorld) monitorSlot(u *user, s access.Space, a App) map[string]any {
	x.e.t.Helper()
	rec := u.do(http.MethodGet, appPath(s, a.ID, "/surface"), nil)
	expect(x.e.t, rec, http.StatusOK)
	slot, ok := sourcesOf(x.e.t, decode[[]map[string]any](x.e.t, rec))["host"].(map[string]any)
	if !ok {
		x.e.t.Fatalf("no host slot in %s", rec.Body.String())
	}
	return slot
}

func TestTheRemindersTemplateSchedulesAndCancels(t *testing.T) {
	f := newRemindFX(t)
	f.app = f.mustInstall(f.alice, f.shared, "reminders", nil)
	f.app = f.publish(f.alice, f.shared, f.app)
	f.zone(f.alice, "America/Toronto")
	id := f.insert(f.alice, map[string]any{"title": "Call", "on": "2030-01-03", "at": "10:30"})
	f.wantJob(f.alice, id, "remind", utc(2030, time.January, 3, 15, 30))
	expect(t, f.alice.do(http.MethodPost, appPath(f.shared, f.app.ID, "/actions"), action(f.app, "save", map[string]any{"id": id, "at": "11:30"})), http.StatusOK)
	f.wantJob(f.alice, id, "remind", utc(2030, time.January, 3, 16, 30))
	expect(t, f.alice.do(http.MethodPost, appPath(f.shared, f.app.ID, "/actions"), action(f.app, "mark_done", map[string]any{"id": id, "done": true})), http.StatusOK)
	f.wantNoJob(f.alice, id, "remind")
}

func TestRemindersAreEachPersonsOwn(t *testing.T) {
	f := newRemindFX(t)
	f.app = f.mustInstall(f.alice, f.shared, "reminders", nil)
	f.app = f.publish(f.alice, f.shared, f.app)
	id := f.insert(f.alice, map[string]any{"title": "Private", "on": "2030-01-03"})
	f.wantJob(f.alice, id, "remind", utc(2030, time.January, 3, 9, 0))
	f.wantNoJob(f.bob, id, "remind")
	if got := f.items(f.bob, f.shared, f.app); len(got) != 0 {
		t.Fatalf("bob sees alice's reminders: %v", got)
	}
}

func TestADayOfSummaryCountsTodayOnly(t *testing.T) {
	pinClock(t, time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC))
	c := Collection{Fields: []Field{{Name: "day", Type: TypeDate}, {Name: "amount", Type: TypeNumber}}}
	rows := []Row{{Data: map[string]any{"day": "2026-11-23", "amount": 3.0}}, {Data: map[string]any{"day": "2026-11-22", "amount": 4.0}}, {Data: map[string]any{"day": "bad", "amount": 5.0}}}
	if got := summarize(Summary{Kind: "count", DayOf: "day"}, c, rows, utcCalendar()); got != "1" {
		t.Fatalf("count = %s", got)
	}
	if got := summarize(Summary{Kind: "sum", Field: "amount", DayOf: "day"}, c, rows, utcCalendar()); got != "3.00" {
		t.Fatalf("sum = %s", got)
	}
	d := example(t)
	d.Summaries = map[string]Summary{"today": {Kind: "count", DayOf: "spent_on"}}
	if _, err := d.Check(); err == nil {
		t.Fatal("nonexistent date field accepted")
	}
	d.Summaries = map[string]Summary{"today": {Kind: "count", DayOf: "description"}}
	if _, err := d.Check(); err == nil {
		t.Fatal("text field accepted")
	}
}

func TestDayOfAndMonthOfTogetherAreRefused(t *testing.T) {
	d := example(t)
	d.Collection.Fields = append(d.Collection.Fields, Field{Name: "day", Type: TypeDate})
	d.Summaries = map[string]Summary{"today": {Kind: "count", DayOf: "day", MonthOf: "day"}}
	if _, err := d.Check(); err == nil {
		t.Fatal("both filters accepted")
	}
	d.Summaries = map[string]Summary{"today": {Kind: "count", DayOf: "day"}}
	got, err := d.Check()
	if err != nil || !slices.Contains(got.Requires, SummaryDayCapability) || !slices.Contains(Capabilities(), SummaryDayCapability) {
		t.Fatalf("requires = %v, error = %v", got.Requires, err)
	}
}

func TestTeamTasksMoveOnTheBoard(t *testing.T) {
	w := newWorld(t)
	pinClock(t, time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
	s := w.crew()
	a := w.publish(w.alice, s, w.mustInstall(w.alice, s, "team-tasks", nil))
	for _, v := range []map[string]any{{"title": "Today", "status": "todo", "due_on": "2026-11-30"}, {"title": "Later", "status": "doing", "due_on": "2026-12-01"}} {
		expect(t, w.bob.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "add_task", v)), http.StatusOK)
	}
	if data := w.surfaceData(w.bob, s, a); data["open"] != "2" || data["due_today"] != "1" {
		t.Fatalf("summaries: %v", data)
	}
	id := w.items(w.bob, s, a)[0]["id"]
	expect(t, w.bob.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "set_status", map[string]any{"id": id, "status": "done"})), http.StatusOK)
	if data := w.surfaceData(w.bob, s, a); data["open"] != "1" || data["due_today"] != "0" {
		t.Fatalf("after move: %v", data)
	}
	widget, code := w.widgetData(w.bob, s, a, "tasks")
	if code != http.StatusOK || widget["open"] != "1" {
		t.Fatalf("widget: %v (%d)", widget, code)
	}
}

func TestDailyReportsAreReadByAllAndEditedByTheirAuthor(t *testing.T) {
	w := newWorld(t)
	pinClock(t, time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
	s := w.crew()
	w.e.addMember(w.owner, s, w.mallory, access.RoleEditor)
	a := w.publish(w.alice, s, w.mustInstall(w.alice, s, "daily-report", nil))
	for _, v := range []struct {
		u         *user
		name, day string
	}{{w.bob, "Bob", "2026-11-30"}, {w.mallory, "Mallory", "2026-11-29"}} {
		expect(t, v.u.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "add_report", map[string]any{"author": v.name, "day": v.day, "done": "Work"})), http.StatusOK)
	}
	for _, u := range []*user{w.bob, w.mallory} {
		if items := w.items(u, s, a); len(items) != 2 {
			t.Fatalf("items: %v", items)
		}
	}
	items := w.items(w.bob, s, a)
	var bobID, malloryID any
	for _, item := range items {
		if item["author"] == "Bob" {
			bobID = item["id"]
		} else {
			malloryID = item["id"]
		}
	}
	update := func(id any) *httptest.ResponseRecorder {
		return w.bob.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "update_report", map[string]any{"id": id, "done": "Updated"}))
	}
	expectCode(t, update(malloryID), http.StatusUnprocessableEntity, "app_row_not_found")
	rec := update(bobID)
	expect(t, rec, http.StatusOK)
	assertToday := func(value any) {
		t.Helper()
		rows, _ := value.([]any)
		if len(rows) != 1 {
			t.Fatalf("today's rows: %v", rows)
		}
		row, _ := rows[0].(map[string]any)
		if row["author"] != "Bob" || row["done"] != "Updated" {
			t.Fatalf("today's row: %v", row)
		}
	}
	refreshed := false
	for _, m := range decode[[]map[string]any](t, rec) {
		if change, _ := m["updateDataModel"].(map[string]any); change["path"] == "/"+TodayItemsKey {
			assertToday(change["value"])
			refreshed = true
			break
		}
	}
	if !refreshed {
		t.Fatal("action did not refresh today's rows")
	}
	data := w.surfaceData(w.bob, s, a)
	if data["reports_today"] != "1" {
		t.Fatalf("summaries: %v", data)
	}
	assertToday(data[TodayItemsKey])
	raw, err := json.Marshal(data["reports_by_day"])
	if err != nil {
		t.Fatal(err)
	}
	var chart SeriesData
	if err := json.Unmarshal(raw, &chart); err != nil {
		t.Fatal(err)
	}
	if len(chart.X) != 14 || len(chart.Series) != 1 || len(chart.Series[0].Values) != 14 {
		t.Fatalf("chart: %s", raw)
	}
	for i, day := range []string{"2026-11-29", "2026-11-30"} {
		bucket := 12 + i
		if value := chart.Series[0].Values[bucket]; chart.X[bucket].Key != day || value == nil || *value != 1 {
			t.Fatalf("missing report at %s: %s", day, raw)
		}
	}
	screenWidget, code := w.widgetData(w.bob, s, a, "today")
	if code != http.StatusOK {
		t.Fatalf("screen widget: %d", code)
	}
	assertToday(screenWidget[TodayItemsKey])
	w.setOffline(w.owner, s, true)
	rec = w.download(w.bob, s, a)
	expect(t, rec, http.StatusOK)
	offline := decode[OfflineApp](t, rec)
	if offline.Definition.ItemsDayOf != "day" || !slices.Contains(offline.Definition.Requires, ItemsDayCapability) {
		t.Fatalf("offline definition is missing today's list: %+v", offline.Definition)
	}
	widget, code := w.widgetData(w.bob, s, a, "reports")
	if code != http.StatusOK || widget["reports_today"] != "1" {
		t.Fatalf("widget: %v (%d)", widget, code)
	}
}

func TestItemsDayOfRequiresADateField(t *testing.T) {
	d := example(t)
	for _, field := range []string{"missing", "description"} {
		d.ItemsDayOf = field
		if _, err := d.Check(); err == nil {
			t.Fatalf("items_day_of accepted %q", field)
		}
	}
}

type entryNode struct {
	ID        string   `json:"id"`
	Component string   `json:"component"`
	Variant   string   `json:"variant"`
	Children  []string `json:"children"`
}

func entryNodes(t *testing.T, tpl Template) (map[string]entryNode, entryNode) {
	t.Helper()
	def := tpl.Definition
	screen := def.Screens[0]
	if def.Entry != "" {
		for _, s := range def.Screens {
			if s.Name == def.Entry {
				screen = s
			}
		}
	}
	nodes := map[string]entryNode{}
	for _, raw := range screen.Components {
		var n entryNode
		if err := json.Unmarshal(raw, &n); err != nil {
			continue
		}
		nodes[n.ID] = n
	}
	return nodes, nodes[screen.Root]
}

func TestTemplatesOpenWithContentNotTheirOwnName(t *testing.T) {
	all, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range all {
		nodes, root := entryNodes(t, tpl)
		if len(root.Children) == 0 {
			t.Fatalf("%s: the entry screen has no children", tpl.ID)
		}
		first := nodes[root.Children[0]]
		if first.Component == "Icon" || (first.Component == "Text" && first.Variant == "h2") {
			t.Errorf("%s: the entry screen starts with %s %q, which the page's header already draws", tpl.ID, first.Component, first.ID)
		}
		if first.Component == "Row" {
			for _, id := range first.Children {
				if c := nodes[id].Component; c == "Icon" || (c == "Text" && nodes[id].Variant == "h2") {
					t.Errorf("%s: the entry screen starts with a row holding %s %q, which the page's header already draws", tpl.ID, c, id)
				}
			}
		}
	}
}

func TestTemplatesWithViewsKeepTheirButtonsInOneRow(t *testing.T) {
	all, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"sales-pipeline": {"new_deal", "to_table", "to_calendar"},
		"reminders":      {"new", "to_calendar"},
	}
	variants := map[string]string{"new_deal": "primary", "new": "primary", "to_table": "borderless", "to_calendar": "borderless"}
	for _, tpl := range all {
		events, ok := want[tpl.ID]
		if !ok {
			continue
		}
		screen := tpl.Definition.Screens[0]
		var rows []struct {
			Component string   `json:"component"`
			Children  []string `json:"children"`
		}
		buttons := map[string]string{}
		looks := map[string]string{}
		for _, raw := range screen.Components {
			var n struct {
				ID        string   `json:"id"`
				Component string   `json:"component"`
				Children  []string `json:"children"`
				Variant   string   `json:"variant"`
				Action    struct {
					Event struct {
						Name string `json:"name"`
					} `json:"event"`
				} `json:"action"`
			}
			if json.Unmarshal(raw, &n) != nil {
				continue
			}
			if n.Component == "Button" {
				buttons[n.ID] = n.Action.Event.Name
				looks[n.Action.Event.Name] = n.Variant
			}
			if n.Component == "Row" {
				rows = append(rows, struct {
					Component string   `json:"component"`
					Children  []string `json:"children"`
				}{n.Component, n.Children})
			}
		}
		for _, name := range events {
			if looks[name] != variants[name] {
				t.Errorf("%s: button %s has variant %q, want %q", tpl.ID, name, looks[name], variants[name])
			}
		}
		found := false
		for _, row := range rows {
			var names []string
			for _, id := range row.Children {
				if name, ok := buttons[id]; ok {
					names = append(names, name)
				}
			}
			if slices.Equal(names, events) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: no row holds the buttons %v, in that order", tpl.ID, events)
		}
	}
}

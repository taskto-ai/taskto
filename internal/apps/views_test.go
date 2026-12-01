package apps

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

const goodTable = `{"id":"tasks-table","component":"Table","items":{"path":"/items"},"label":"Tasks",` +
	`"columns":[{"field":"title","label":"Title"},{"field":"category","label":"Category"},{"field":"due_date","label":"Due"},{"field":"done","label":"Done"}],` +
	`"open":"open_task","sort":"due_date","dir":"desc"}`

func withTable(t *testing.T, table string, change func(*Definition)) (Definition, error) {
	t.Helper()
	d := planner(t)
	d.Screens = slices.Clone(d.Screens)
	d.Screens[0].Components = append(slices.Clone(d.Screens[0].Components), json.RawMessage(table))
	d.Collection.Fields = slices.Clone(d.Collection.Fields)
	d.Actions = maps2(d.Actions)
	if change != nil {
		change(&d)
	}
	return d.Check()
}

func TestATableOverTheRowsIsAccepted(t *testing.T) {
	checked, err := withTable(t, goodTable, nil)
	if err != nil {
		t.Fatalf("a table: %v", err)
	}
	if !slices.Contains(checked.Requires, "component.Table") {
		t.Fatalf("requires %v lacks component.Table", checked.Requires)
	}
	minimal := `{"id":"tasks-table","component":"Table","items":{"path":"/items"},"label":"Tasks","columns":[{"field":"title","label":"Title"}]}`
	if _, err := withTable(t, minimal, nil); err != nil {
		t.Fatalf("a table with one column and nothing else: %v", err)
	}
}

func TestCheckRefusesBadTables(t *testing.T) {
	many := make([]string, 13)
	for i := range many {
		many[i] = `{"field":"title","label":"Title"}`
	}
	table := func(columns, extra string) string {
		return `{"id":"tasks-table","component":"Table","items":{"path":"/items"},"label":"Tasks","columns":` + columns + extra + `}`
	}
	one := `[{"field":"title","label":"Title"}]`
	bad := map[string]struct {
		table  string
		change func(*Definition)
		want   string
	}{
		"an unknown column field": {table(`[{"field":"nope","label":"Nope"}]`, ""), nil, `"nope" is not a field`},
		"a photo field as a column": {table(`[{"field":"photo","label":"Photo"}]`, ""), func(d *Definition) {
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "photo", Type: TypeAttachment})
		}, "attachment field"},
		"a location field as a column": {table(`[{"field":"where","label":"Where"}]`, ""), func(d *Definition) {
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "where", Type: TypeLocation})
		}, "location field"},
		"a signature field as a column": {table(`[{"field":"sign","label":"Sign"}]`, ""), func(d *Definition) {
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "sign", Type: TypeSignature})
		}, "signature field"},
		"13 columns":                 {table("["+strings.Join(many, ",")+"]", ""), nil, "1 to 12 columns"},
		"no columns":                 {table("[]", ""), nil, "1 to 12 columns"},
		"a column without a field":   {table(`[{"label":"Title"}]`, ""), nil, `needs "field"`},
		"a column without a label":   {table(`[{"field":"title"}]`, ""), nil, `needs "label"`},
		"a column with another key":  {table(`[{"field":"title","label":"T","width":3}]`, ""), nil, `unknown key "width"`},
		"columns that aren't a list": {table(`{"field":"title","label":"T"}`, ""), nil, "1 to 12 columns"},
		"open naming an insert":      {table(one, `,"open":"add_task"`), nil, "action \"add_task\" is insert"},
		"open naming no action":      {table(one, `,"open":"wipe"`), nil, `"wipe" is not one of the app's actions`},
		"open naming a navigate to a screen with no record": {table(one, `,"open":"new_task"`), nil,
			"doesn't show a record"},
		"open that isn't text":     {table(one, `,"open":3`), nil, "name of one of the app's actions"},
		"sort by an unknown field": {table(one, `,"sort":"nope"`), nil, `"nope" is not a field`},
		"sort by a photo field": {table(one, `,"sort":"photo"`), func(d *Definition) {
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "photo", Type: TypeAttachment})
		}, "attachment field"},
		"a dir of its own":      {table(one, `,"dir":"sideways"`), nil, "must be one of asc, desc"},
		"items of another path": {strings.Replace(table(one, ""), `"/items"`, `"/draft"`, 1), nil, `items must be {"path": "/items"}`},
		"items as a list":       {strings.Replace(table(one, ""), `{"path":"/items"}`, `[1,2]`, 1), nil, `items must be {"path": "/items"}`},
		"no caption":            {strings.Replace(table(one, ""), `"label":"Tasks",`, "", 1), nil, `Table needs "label"`},
		"no items":              {strings.Replace(table(one, ""), `"items":{"path":"/items"},`, "", 1), nil, `Table needs "items"`},
		"a prop of its own":     {table(one, `,"pageSize":10`), nil, `Table has no prop "pageSize"`},
		"items with another key": {strings.Replace(table(one, ""), `{"path":"/items"}`, `{"path":"/items","limit":5}`, 1), nil,
			`must be a data binding`},
		"no columns key":       {strings.Replace(table(one, ""), `"columns":`+one+`}`, `"dir":"asc"}`, 1), nil, `Table needs "columns"`},
		"sort that isn't text": {table(one, `,"sort":3`), nil, "name of a field of the collection"},
	}
	for name, tt := range bad {
		t.Run(name, func(t *testing.T) {
			if _, err := withTable(t, tt.table, tt.change); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want ErrInvalid containing %q", err, tt.want)
			}
		})
	}
}

func TestATableCanSortAndShowEveryPlainFieldType(t *testing.T) {
	for _, typ := range columnTypes {
		t.Run(typ, func(t *testing.T) {
			field := Field{Name: "extra", Type: typ}
			if typ == TypeChoice {
				field.Options = []string{"a"}
			}
			table := `{"id":"tasks-table","component":"Table","items":{"path":"/items"},"label":"Tasks","columns":[{"field":"extra","label":"E"}],"sort":"extra"}`
			_, err := withTable(t, table, func(d *Definition) {
				d.Collection.Fields = append(d.Collection.Fields, field)
			})
			if err != nil {
				t.Fatalf("a %s column: %v", typ, err)
			}
		})
	}
}

func TestACatalogReferenceDocumentsTheTable(t *testing.T) {
	ref, err := Reference()
	if err != nil {
		t.Fatal(err)
	}
	table, ok := ref.Components["Table"]
	if !ok {
		t.Fatal("app_catalog has no Table")
	}
	for prop, want := range map[string]string{
		"columns": "1 to 12",
		"open":    "of navigate",
		"sort":    "of string, number, date, time, choice, boolean, barcode",
	} {
		if !strings.Contains(table[prop], want) {
			t.Errorf("Table.%s = %q, want it to say %q", prop, table[prop], want)
		}
	}
	if !strings.Contains(table["items"], "required") {
		t.Errorf("Table.items = %q", table["items"])
	}
	found := false
	for _, rule := range ref.Rules {
		found = found || strings.HasPrefix(rule, "Table lists the rows")
	}
	if !found {
		t.Fatal("app_catalog's rules don't describe the Table")
	}
}

func TestTheSurfaceTellsEachColumnItsFieldTypeAndTheDefinitionStaysAsAuthored(t *testing.T) {
	checked, err := withTable(t, goodTable, nil)
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := json.Marshal(checked.Screens[0].Components)
	if strings.Contains(string(stored), `"type"`) {
		t.Fatalf("the stored definition holds a column type: %s", stored)
	}
	var table struct {
		Component string `json:"component"`
		Columns   []struct {
			Field string `json:"field"`
			Type  string `json:"type"`
		} `json:"columns"`
		Open string `json:"open"`
		Dir  string `json:"dir"`
	}
	found := false
	for _, raw := range checked.surfaceComponents() {
		var head struct {
			Component string `json:"component"`
		}
		if err := json.Unmarshal(raw, &head); err != nil || head.Component != "Table" {
			continue
		}
		found = true
		if err := json.Unmarshal(raw, &table); err != nil {
			t.Fatal(err)
		}
	}
	if !found {
		t.Fatal("the surface has no Table")
	}
	want := map[string]string{"title": TypeString, "category": TypeChoice, "due_date": TypeDate, "done": TypeBoolean}
	if len(table.Columns) != len(want) || table.Open != "open_task" || table.Dir != "desc" {
		t.Fatalf("table = %+v", table)
	}
	for _, c := range table.Columns {
		if c.Type != want[c.Field] {
			t.Errorf("column %s has type %q, want %q", c.Field, c.Type, want[c.Field])
		}
	}
}

func TestAScreenlessAppTellsEachColumnItsFieldTypeToo(t *testing.T) {
	table := `{"id":"root","component":"Table","items":{"path":"/items"},"label":"Tasks","columns":[{"field":"title","label":"T"},{"field":"done","label":"D"}]}`
	checked, err := Definition{
		Components: []json.RawMessage{json.RawMessage(table)},
		Collection: Collection{Fields: []Field{{Name: "title", Type: TypeString}, {Name: "done", Type: TypeBoolean}}},
		Actions:    map[string]Action{"add": {Kind: ActionInsert}},
	}.Check()
	if err != nil {
		t.Fatal(err)
	}
	if checked.hasScreens() {
		t.Fatal("the definition has screens")
	}
	got := checked.surfaceComponents()
	if len(got) != 1 {
		t.Fatalf("surface has %d components", len(got))
	}
	var surface struct {
		Columns []struct {
			Field string `json:"field"`
			Type  string `json:"type"`
		} `json:"columns"`
	}
	if err := json.Unmarshal(got[0], &surface); err != nil {
		t.Fatal(err)
	}
	if len(surface.Columns) != 2 || surface.Columns[0].Type != TypeString || surface.Columns[1].Type != TypeBoolean {
		t.Fatalf("columns = %+v", surface.Columns)
	}
	stored, _ := json.Marshal(checked.Components)
	if strings.Contains(string(stored), `"type"`) {
		t.Fatalf("the stored definition holds a column type: %s", stored)
	}
}

const goodCalendar = `{"id":"tasks-cal","component":"Calendar","items":{"path":"/items"},"label":"Tasks",` +
	`"date":"due_date","time":"due_time","title":"title","open":"open_task"}`

func TestACalendarOverTheRowsIsAccepted(t *testing.T) {
	checked, err := withTable(t, goodCalendar, nil)
	if err != nil {
		t.Fatalf("a calendar: %v", err)
	}
	if !slices.Contains(checked.Requires, "component.Calendar") {
		t.Fatalf("requires %v lacks component.Calendar", checked.Requires)
	}
	minimal := `{"id":"tasks-cal","component":"Calendar","items":{"path":"/items"},"label":"Tasks","date":"due_date","title":"title"}`
	if _, err := withTable(t, minimal, nil); err != nil {
		t.Fatalf("a calendar with a date and a title: %v", err)
	}
	for _, title := range []string{TypeString, TypeBarcode, TypeChoice, TypeNumber} {
		t.Run(title, func(t *testing.T) {
			field := Field{Name: "heading", Type: title}
			if title == TypeChoice {
				field.Options = []string{"a"}
			}
			cal := `{"id":"tasks-cal","component":"Calendar","items":{"path":"/items"},"label":"Tasks","date":"due_date","title":"heading"}`
			if _, err := withTable(t, cal, func(d *Definition) {
				d.Collection.Fields = append(d.Collection.Fields, field)
			}); err != nil {
				t.Fatalf("a %s title: %v", title, err)
			}
		})
	}
}

func TestCheckRefusesBadCalendars(t *testing.T) {
	bad := map[string]struct {
		cal  string
		want string
	}{
		"a date that is not a date": {strings.Replace(goodCalendar, `"date":"due_date"`, `"date":"title"`, 1), `field "title" is a string field`},
		"a time that is not a time": {strings.Replace(goodCalendar, `"time":"due_time"`, `"time":"due_date"`, 1), `field "due_date" is a date field`},
		"a title of another type":   {strings.Replace(goodCalendar, `"title":"title"`, `"title":"done"`, 1), `field "done" is a boolean field`},
		"open to a screen with no record": {strings.Replace(goodCalendar, `"open":"open_task"`, `"open":"new_task"`, 1),
			"doesn't show a record"},
		"open naming an insert": {strings.Replace(goodCalendar, `"open":"open_task"`, `"open":"add_task"`, 1), "use one of navigate"},
		"items of another path": {strings.Replace(goodCalendar, `"/items"`, `"/draft"`, 1), `items must be {"path": "/items"}`},
		"no date":               {strings.Replace(goodCalendar, `"date":"due_date",`, "", 1), `Calendar needs "date"`},
		"no title":              {strings.Replace(goodCalendar, `,"title":"title"`, "", 1), `Calendar needs "title"`},
	}
	for name, tt := range bad {
		t.Run(name, func(t *testing.T) {
			if _, err := withTable(t, tt.cal, nil); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want ErrInvalid containing %q", err, tt.want)
			}
		})
	}
}

func TestACatalogReferenceDocumentsTheCalendar(t *testing.T) {
	ref, err := Reference()
	if err != nil {
		t.Fatal(err)
	}
	cal, ok := ref.Components["Calendar"]
	if !ok {
		t.Fatal("app_catalog has no Calendar")
	}
	for prop, want := range map[string]string{
		"date":  "date",
		"time":  "time",
		"title": "string, barcode, choice, number",
		"open":  "navigate",
	} {
		if !strings.Contains(cal[prop], want) {
			t.Errorf("Calendar.%s = %q, want it to say %q", prop, cal[prop], want)
		}
	}
	if !strings.Contains(cal["date"], "required") || strings.Contains(cal["time"], "required") {
		t.Errorf("date = %q, time = %q", cal["date"], cal["time"])
	}
	found := false
	for _, rule := range ref.Rules {
		found = found || strings.HasPrefix(rule, "Calendar places the rows")
	}
	if !found {
		t.Fatal("app_catalog's rules don't describe the Calendar")
	}
}

const goodKanban = `{"id":"board","component":"Kanban","items":{"path":"/items"},"field":"category","title":"title","label":"Tasks",` +
	`"move":"complete_task","open":"open_task","details":[{"field":"due_date","label":"Due"},{"field":"done","label":"Done"}]}`

func withKanban(t *testing.T, board string, change func(*Definition)) (Definition, error) {
	t.Helper()
	return withTable(t, board, change)
}

func TestAKanbanOverAChoiceFieldIsAccepted(t *testing.T) {
	checked, err := withKanban(t, goodKanban, nil)
	if err != nil {
		t.Fatalf("a kanban: %v", err)
	}
	if !slices.Contains(checked.Requires, "component.Kanban") {
		t.Fatalf("requires %v lacks component.Kanban", checked.Requires)
	}
	minimal := `{"id":"board","component":"Kanban","items":{"path":"/items"},"field":"category","title":"title","label":"Tasks"}`
	if _, err := withKanban(t, minimal, nil); err != nil {
		t.Fatalf("a kanban with no move: %v", err)
	}
}

func TestCheckRefusesBadKanbans(t *testing.T) {
	board := func(extra string) string {
		return `{"id":"board","component":"Kanban","items":{"path":"/items"},"field":"category","title":"title","label":"Tasks"` + extra + `}`
	}
	four := `[{"field":"title","label":"T"},{"field":"title","label":"T"},{"field":"title","label":"T"},{"field":"title","label":"T"}]`
	bad := map[string]struct {
		board  string
		change func(*Definition)
		want   string
	}{
		"a field that is not a choice": {`{"id":"board","component":"Kanban","items":{"path":"/items"},"field":"title","title":"title","label":"Tasks"}`, nil, "string field"},
		"move naming an insert":        {board(`,"move":"add_task"`), nil, `action "add_task" is insert`},
		"move naming a navigate":       {board(`,"move":"open_task"`), nil, `action "open_task" is navigate`},
		"move that creates a payment link": {board(`,"move":"complete_task"`), func(d *Definition) {
			d.Actions["complete_task"] = Action{Kind: ActionUpdate, Effects: []Effect{{Kind: EffectCreatePaymentLink}}}
		}, "payment link"},
		"4 details": {board(`,"details":` + four), nil, "at most 3 details"},
	}
	for name, tt := range bad {
		t.Run(name, func(t *testing.T) {
			if _, err := withKanban(t, tt.board, tt.change); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want ErrInvalid containing %q", err, tt.want)
			}
		})
	}
}

func TestFieldsModelListsChoiceOptionsInOrder(t *testing.T) {
	got := Definition{Collection: Collection{Fields: []Field{
		{Name: "title", Type: TypeString},
		{Name: "status", Type: TypeChoice, Required: true, Options: []string{"open", "done"}, OptionLabels: map[string]string{"open": "Open"}},
	}}}.fieldsModel()
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"status":{"editable":false,"options":[{"label":"Open","value":"open"},{"label":"done","value":"done"}],"required":true}}`
	if string(raw) != want {
		t.Fatalf("fields = %s", raw)
	}
}

func TestTheSurfaceTypesAKanbansDetailsAndTheDefinitionStaysAsAuthored(t *testing.T) {
	checked, err := withKanban(t, goodKanban, nil)
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := json.Marshal(checked.Screens[0].Components)
	if strings.Contains(string(stored), `"type"`) {
		t.Fatalf("the stored definition holds a detail type: %s", stored)
	}
	var board struct {
		Details []struct {
			Field string `json:"field"`
			Type  string `json:"type"`
		} `json:"details"`
	}
	found := false
	for _, raw := range checked.surfaceComponents() {
		var head struct {
			Component string `json:"component"`
		}
		if json.Unmarshal(raw, &head) != nil || head.Component != "Kanban" {
			continue
		}
		found = true
		if err := json.Unmarshal(raw, &board); err != nil {
			t.Fatal(err)
		}
	}
	if !found || len(board.Details) != 2 || board.Details[0].Type != TypeDate || board.Details[1].Type != TypeBoolean {
		t.Fatalf("details = %+v, found %v", board.Details, found)
	}
}

func TestACatalogReferenceDocumentsTheKanban(t *testing.T) {
	ref, err := Reference()
	if err != nil {
		t.Fatal(err)
	}
	board, ok := ref.Components["Kanban"]
	if !ok {
		t.Fatal("app_catalog has no Kanban")
	}
	for prop, want := range map[string]string{
		"field":   "of choice",
		"move":    "of update",
		"open":    "of navigate",
		"title":   "of string, barcode, choice, number, date",
		"details": "1 to 3",
	} {
		if !strings.Contains(board[prop], want) {
			t.Errorf("Kanban.%s = %q, want it to say %q", prop, board[prop], want)
		}
	}
	found := false
	topic, _ := ReferenceTopic("kanban")
	for _, rule := range topic.Rules {
		found = found || strings.HasPrefix(rule, "Kanban shows the rows")
	}
	if !found {
		t.Fatal("app_catalog's rules don't describe the Kanban")
	}
}

func TestAKanbanMoveFollowsTheAppsRoles(t *testing.T) {
	w := newWorld(t)
	s := w.crew()
	a := w.publish(w.alice, s, w.view(w.alice, s, w.mustInstall(w.alice, s, "equipment-checkout", nil)))
	checkOut := func(u *user, tag string) {
		t.Helper()
		expect(t, u.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "check_out", map[string]any{
			"equipment": tag, "borrower": "Someone", "checked_out_on": "2026-11-20", "condition": "good", "status": "out",
		})), http.StatusOK)
	}
	checkOut(w.alice, "TAG-0001")
	checkOut(w.bob, "TAG-0002")
	var aliceID, bobID int64
	for _, it := range w.items(w.alice, s, a) {
		id := int64(it["id"].(float64))
		switch it["equipment"] {
		case "TAG-0001":
			aliceID = id
		case "TAG-0002":
			bobID = id
		}
	}
	if aliceID == 0 || bobID == 0 {
		t.Fatalf("records alice %d bob %d", aliceID, bobID)
	}
	rec := w.bob.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "return_item", map[string]any{
		"id": aliceID, "status": "returned", "returned_on": "2026-11-21",
	}))
	expectCode(t, rec, http.StatusUnprocessableEntity, "app_row_not_found")
	for _, it := range w.items(w.alice, s, a) {
		if int64(it["id"].(float64)) == aliceID && it["status"] != "out" {
			t.Fatalf("alice's record changed: %v", it)
		}
	}
	expect(t, w.bob.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "return_item", map[string]any{
		"id": bobID, "status": "returned", "returned_on": "2026-11-21",
	})), http.StatusOK)
	h := decode[History](t, w.history(w.bob, s, a, bobID))
	if got := operations(h); got != "2:update 1:insert" || h.History[0].Action != "return_item" || h.History[0].Data["status"] != "returned" {
		t.Fatalf("history = %s %+v", operations(h), h.History)
	}
	w.e.addMember(w.owner, s, w.mallory, access.RoleEditor)
	w.mustSetRoles(w.alice, s, a,
		grant(w.alice.id, access.AppBuilder, access.AppPublisher, access.AppDataManager),
		grant(w.bob.id, access.AppUser),
		grant(w.mallory.id, access.AppReader))
	expectForbidden(t, w.mallory.do(http.MethodPost, appPath(s, a.ID, "/actions"), action(a, "return_item", map[string]any{
		"id": aliceID, "status": "returned", "returned_on": "2026-11-21",
	})), "modify_records")
}

func TestATableWithTwelveColumnsIsAccepted(t *testing.T) {
	twelve := make([]string, 12)
	for i := range twelve {
		twelve[i] = `{"field":"title","label":"Title"}`
	}
	table := `{"id":"tasks-table","component":"Table","items":{"path":"/items"},"label":"Tasks","columns":[` + strings.Join(twelve, ",") + `]}`
	if _, err := withTable(t, table, nil); err != nil {
		t.Fatalf("12 columns: %v", err)
	}
}

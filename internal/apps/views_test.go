package apps

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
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

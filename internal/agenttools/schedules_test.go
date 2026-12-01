package agenttools

import (
	"encoding/json"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/schedule"
)

func jsonFields(typ reflect.Type) []string {
	var fields []string
	for i := 0; i < typ.NumField(); i++ {
		fields = append(fields, strings.Split(typ.Field(i).Tag.Get("json"), ",")[0])
	}
	sort.Strings(fields)
	return fields
}

func keys(m map[string]json.RawMessage) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestTheAppToolSchemasDeclareEveryScheduleFieldAndNoOther(t *testing.T) {
	seen := 0
	for _, d := range Definitions() {
		if d.Name != "create_app" && d.Name != "update_app" {
			continue
		}
		seen++
		var schema struct {
			Properties struct {
				Definition struct {
					Properties struct {
						Schedules struct {
							AdditionalProperties struct {
								Properties           map[string]json.RawMessage `json:"properties"`
								Required             []string                   `json:"required"`
								AdditionalProperties *bool                      `json:"additionalProperties"`
							} `json:"additionalProperties"`
						} `json:"schedules"`
					} `json:"properties"`
				} `json:"definition"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(d.InputSchema, &schema); err != nil {
			t.Fatalf("%s: %v", d.Name, err)
		}
		item := schema.Properties.Definition.Properties.Schedules.AdditionalProperties
		if item.AdditionalProperties == nil || *item.AdditionalProperties {
			t.Errorf("%s: a schedule may carry fields the schema doesn't declare", d.Name)
		}
		if got, want := keys(item.Properties), jsonFields(reflect.TypeOf(apps.Schedule{})); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the schema's schedule fields are %v, the server reads %v", d.Name, got, want)
		}
		if !reflect.DeepEqual(item.Required, []string{"action", "calendar"}) {
			t.Errorf("%s: required = %v, want the action and the calendar", d.Name, item.Required)
		}
		var calendar struct {
			Properties           map[string]json.RawMessage `json:"properties"`
			Required             []string                   `json:"required"`
			AdditionalProperties *bool                      `json:"additionalProperties"`
		}
		if err := json.Unmarshal(item.Properties["calendar"], &calendar); err != nil {
			t.Fatalf("%s: %v", d.Name, err)
		}
		if calendar.AdditionalProperties == nil || *calendar.AdditionalProperties || !reflect.DeepEqual(calendar.Required, []string{"time_zone"}) {
			t.Errorf("%s: the calendar must name its zone and carry nothing undeclared: %+v", d.Name, calendar)
		}
		if got, want := keys(calendar.Properties), jsonFields(reflect.TypeOf(schedule.Calendar{})); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the schema's calendar fields are %v, the server reads %v", d.Name, got, want)
		}
	}
	if seen != 2 {
		t.Fatalf("found %d of create_app and update_app in tools.json", seen)
	}
}

func scheduled(t *testing.T) map[string]any {
	t.Helper()
	def := expenses(t)
	def["schedules"] = map[string]any{"weekday_lunch": map[string]any{
		"action":   "add_expense",
		"calendar": map[string]any{"days": []string{"mon", "tue", "wed", "thu", "fri"}, "at": "09:00", "time_zone": "Europe/Lisbon"},
		"values":   map[string]any{"description": "Lunch", "amount": 12},
	}}
	return def
}

func TestAnAppWithAScheduleIsSavedByTheAppTools(t *testing.T) {
	w := newWorld(t)
	created := w.ok(w.aliceConv, "create_app", map[string]any{"space_id": w.alicePrivate, "name": "Lunches", "definition": scheduled(t)})
	draft, _ := created["draft"].(map[string]any)
	got, _ := draft["schedules"].(map[string]any)["weekday_lunch"].(map[string]any)
	if got["action"] != "add_expense" || got["calendar"].(map[string]any)["at"] != "09:00" || id(draft["definition_version"]) != apps.DefinitionVersion {
		t.Fatalf("create_app = %v", created)
	}
	var requires []string
	for _, r := range draft["requires"].([]any) {
		requires = append(requires, r.(string))
	}
	if !contains(requires, "app.schedules") {
		t.Fatalf("requires = %v, want app.schedules", requires)
	}

	changed := scheduled(t)
	changed["schedules"].(map[string]any)["weekday_lunch"].(map[string]any)["calendar"] = map[string]any{"every_minutes": 120, "time_zone": "UTC"}
	updated := w.ok(w.aliceConv, "update_app", map[string]any{"space_id": w.alicePrivate, "app_id": id(created["id"]), "version": 1, "definition": changed})
	every := updated["draft"].(map[string]any)["schedules"].(map[string]any)["weekday_lunch"].(map[string]any)["calendar"].(map[string]any)
	if id(every["every_minutes"]) != 120 {
		t.Fatalf("update_app = %v", updated)
	}
}

func TestAScheduleOfAnActionThatInsertsNothingIsRefusedByTheAppTools(t *testing.T) {
	w := newWorld(t)
	def := scheduled(t)
	def["schedules"].(map[string]any)["weekday_lunch"].(map[string]any)["action"] = "nope"
	out := w.status(http.StatusBadRequest, w.aliceConv, "create_app", map[string]any{"space_id": w.alicePrivate, "name": "Lunches", "definition": def})
	if !strings.Contains(out["error"].(string), "action must name an insert action") {
		t.Fatalf("refusal = %v", out)
	}
}

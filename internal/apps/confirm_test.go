package apps

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"testing"
)

func confirmedIn(t *testing.T, msgs []Message) any {
	t.Helper()
	got, _ := confirmEntry(t, msgs)
	return got
}

func confirmEntry(t *testing.T, msgs []Message) (any, bool) {
	t.Helper()
	for _, m := range msgs {
		update, ok := m["updateDataModel"].(map[string]any)
		if !ok || update["path"] != "/" {
			continue
		}
		value, _ := update["value"].(map[string]any)
		got, present := value[ConfirmKey]
		return got, present
	}
	t.Fatal("no data model in the messages")
	return nil, false
}

func jsonMessages(t *testing.T, msgs []Message) []Message {
	t.Helper()
	var out []Message
	if err := json.Unmarshal([]byte(mustJSON(t, msgs)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestEverySurfaceNamesTheActionsThatDeleteSoTheScreenAsksFirst(t *testing.T) {
	def := example(t)
	want := []any{"delete_expense"}
	rows := []Row{{ID: 1, Revision: 1, Data: map[string]any{"description": "Coffee", "amount": 4.5}}}

	if got := confirmedIn(t, jsonMessages(t, Surface(surfaceID, def, rows, utcCalendar()))); !reflect.DeepEqual(got, want) {
		t.Fatalf("the surface names %v, want %v", got, want)
	}
	if got := confirmedIn(t, jsonMessages(t, Refreshed(surfaceID, def, rows, false, utcCalendar()))); !reflect.DeepEqual(got, want) {
		t.Fatalf("a refresh names %v, want %v", got, want)
	}

	planner := plannerDefinition(t)
	tasks := Widget{ID: "tasks", Title: "Tasks", Kind: WidgetKindScreen, Screen: "tasks", Size: WidgetLarge}
	if got := confirmedIn(t, jsonMessages(t, WidgetSurface(surfaceID, planner, tasks, nil, utcCalendar()))); !reflect.DeepEqual(got, []any{"delete_task"}) {
		t.Fatalf("a screen widget names %v", got)
	}
}

func TestAScreenWithNoDeleteActionNamesNone(t *testing.T) {
	def := example(t)
	delete(def.Actions, "delete_expense")
	if got, present := confirmEntry(t, jsonMessages(t, Surface(surfaceID, def, nil, utcCalendar()))); present {
		t.Fatalf("an app that deletes nothing names %v", got)
	}
}

func TestTheNamesOfTheDeleteActionsAreSorted(t *testing.T) {
	def := example(t)
	for _, name := range []string{"remove_g", "remove_c", "remove_a", "remove_f", "remove_b", "remove_e", "remove_d"} {
		def.Actions[name] = Action{Kind: ActionDelete}
	}
	want := []any{"delete_expense", "remove_a", "remove_b", "remove_c", "remove_d", "remove_e", "remove_f", "remove_g"}
	for range 5 {
		if got := confirmedIn(t, jsonMessages(t, Surface(surfaceID, def, nil, utcCalendar()))); !reflect.DeepEqual(got, want) {
			t.Fatalf("the surface names %v, want %v", got, want)
		}
	}
}

func TestTheLiveDownloadedAndPreviewedScreensNameTheActionsThatDelete(t *testing.T) {
	w := newWorld(t)
	want := []any{"delete_expense"}

	live := decode[[]Message](t, w.alice.do(http.MethodGet, appPath(w.alicePrivate, w.aliceApp.ID, "/surface"), nil))
	if got := confirmedIn(t, live); !reflect.DeepEqual(got, want) {
		t.Fatalf("the live screen names %v", got)
	}

	rec := w.download(w.alice, w.alicePrivate, w.aliceApp)
	expect(t, rec, http.StatusOK)
	if got := confirmedIn(t, decode[OfflineApp](t, rec).Messages); !reflect.DeepEqual(got, want) {
		t.Fatalf("the offline copy names %v", got)
	}

	reply := w.mustPreview(w.alice, w.alicePrivate, w.aliceApp, PreviewRequest{})
	if got := confirmedIn(t, reply.Messages); !reflect.DeepEqual(got, want) {
		t.Fatalf("the preview names %v (%s)", got, fmt.Sprint(reply.Messages))
	}
}

package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/schedule"
)

func proposal(title string) map[string]any {
	return map[string]any{
		"title": title, "prompt": "Summarize my overdue cards.", "notify": "agent",
		"calendar": map[string]any{"days": []string{"mon", "tue", "wed", "thu", "fri"}, "at": "08:00"},
	}
}

func routineOf(t *testing.T, out map[string]any) map[string]any {
	t.Helper()
	r, ok := out["routine"].(map[string]any)
	if !ok {
		t.Fatalf("no routine in %v", out)
	}
	return r
}

func (w *world) running(user, workspace int64, title string) routines.Routine {
	w.t.Helper()
	r, err := w.routines.Create(context.Background(), workspace, user, routines.Input{
		Title: title, Prompt: "Do it.", Notify: routines.NotifyAlways,
		Calendar: schedule.Calendar{At: "07:00", Zone: "UTC"},
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *world) stored(id int64) (paused bool, title string) {
	w.t.Helper()
	var at *string
	if err := w.db.QueryRow(`SELECT paused_at, title FROM routines WHERE id = ?`, id).Scan(&at, &title); err != nil {
		w.t.Fatal(err)
	}
	return at != nil, title
}

func (w *world) reader(provider, modelID string, err error) {
	w.tools.SetModelReader(func(ctx context.Context, agentConversation int64) (string, string, error) {
		return provider, modelID, err
	})
}

func TestAProposedRoutineIsPausedAndTheConversationOwnersAlone(t *testing.T) {
	w := newWorld(t)
	w.exec(`UPDATE users SET time_zone = 'Europe/Lisbon' WHERE id = ?`, w.alice)
	out := w.ok(w.aliceConv, "propose_routine", proposal("Overdue"))
	r := routineOf(t, out)
	if out["needs_confirmation"] != true || r["paused_at"] == nil || r["next_run_at"] != nil {
		t.Fatalf("propose_routine = %v, want paused and needing confirmation", out)
	}
	if id(r["workspace_id"]) != w.one {
		t.Fatalf("workspace = %v, want the conversation's", r["workspace_id"])
	}
	if zone := r["calendar"].(map[string]any)["time_zone"]; zone != "Europe/Lisbon" {
		t.Fatalf("time zone = %v, want the caller's", zone)
	}
	var owner int64
	if err := w.db.QueryRow(`SELECT owner_id FROM routines WHERE id = ?`, id(r["id"])).Scan(&owner); err != nil || owner != w.alice {
		t.Fatalf("owner = %d (%v), want alice", owner, err)
	}
	if paused, _ := w.stored(id(r["id"])); !paused {
		t.Fatal("the stored routine is running")
	}

	explicit := proposal("In Tokyo")
	explicit["calendar"].(map[string]any)["time_zone"] = "Asia/Tokyo"
	if zone := routineOf(t, w.ok(w.aliceConv, "propose_routine", explicit))["calendar"].(map[string]any)["time_zone"]; zone != "Asia/Tokyo" {
		t.Fatalf("an explicit time zone = %v", zone)
	}
	bad := proposal("Nowhere")
	bad["calendar"].(map[string]any)["time_zone"] = "Not/AZone"
	if out := w.status(http.StatusBadRequest, w.aliceConv, "propose_routine", bad); out["code"] != "routine_calendar" {
		t.Fatalf("a bad zone = %v", out)
	}
	w.status(http.StatusBadRequest, w.aliceConv, "propose_routine", map[string]any{"title": "x", "prompt": "y", "notify": "agent"})
}

func TestEveryEntryPointMakesAPausedRoutineForItsCaller(t *testing.T) {
	w := newWorld(t)
	w.reader("openai", "gpt", nil)
	ctx := context.Background()
	for name, caller := range map[string]Caller{
		"a conversation":    {Workspace: w.one, User: w.alice, Conversation: w.aliceConv},
		"an access token":   {Workspace: w.one, User: w.alice, Token: "token"},
		"another workspace": {Workspace: w.two, User: w.alice, Conversation: w.aliceConv2},
	} {
		raw, _ := json.Marshal(proposal(name))
		out, err := w.tools.Call(ctx, caller, "propose_routine", raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got struct {
			Routine routines.Routine `json:"routine"`
			Needs   bool             `json:"needs_confirmation"`
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		if got.Routine.PausedAt == nil || !got.Needs || got.Routine.WorkspaceID != caller.Workspace {
			t.Fatalf("%s: %+v", name, got)
		}
		if paused, _ := w.stored(got.Routine.ID); !paused {
			t.Fatalf("%s: stored running", name)
		}
	}
}

func TestAProposalRunsOnTheConversationsModelWhenARoutineMayUseIt(t *testing.T) {
	w := newWorld(t)
	provider := func(name string) routines.Model {
		return routineModel(t, routineOf(t, w.ok(w.aliceConv, "propose_routine", proposal(name))))
	}
	w.reader("openai", "gpt-x", nil)
	if m := provider("a"); m != (routines.Model{Provider: "openai", ModelID: "gpt-x"}) {
		t.Fatalf("a model provider's conversation: %+v", m)
	}
	w.reader("cli-claude", "default", nil)
	if m := provider("b"); m != (routines.Model{}) {
		t.Fatalf("a CLI conversation: %+v, want the default", m)
	}
	w.reader("u"+itoa(w.bob)+"-mine", "m", nil)
	if m := provider("c"); m != (routines.Model{}) {
		t.Fatalf("another person's provider: %+v, want the default", m)
	}
	w.reader("", "", nil)
	if m := provider("d"); m != (routines.Model{}) {
		t.Fatalf("no model: %+v", m)
	}
	w.reader("", "", errors.New("runtime down"))
	if m := provider("e"); m != (routines.Model{}) {
		t.Fatalf("a runtime that fails: %+v, want the default", m)
	}
	w.reader("u"+itoa(w.alice)+"-mine", "m", nil)
	if m := provider("f"); m.Provider != "u"+itoa(w.alice)+"-mine" {
		t.Fatalf("the caller's own provider: %+v", m)
	}
	w.reader("openai", "gpt-x", nil)
	raw, _ := json.Marshal(proposal("token"))
	out, err := w.tools.Call(context.Background(), Caller{Workspace: w.one, User: w.alice, Token: "t"}, "propose_routine", raw)
	if err != nil || strings.Contains(string(out), "gpt-x") {
		t.Fatalf("an access token has no conversation to take a model from: %s %v", out, err)
	}
}

func routineModel(t *testing.T, r map[string]any) routines.Model {
	t.Helper()
	m := r["model"].(map[string]any)
	return routines.Model{Provider: m["provider"].(string), ModelID: m["model_id"].(string)}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestAnotherUsersRoutineIsNotFoundToEveryRoutineTool(t *testing.T) {
	w := newWorld(t)
	mine := w.running(w.alice, w.one, "Alice's")
	for tool, args := range map[string]map[string]any{
		"update_routine": {"routine_id": mine.ID, "title": "Bob's now"},
		"pause_routine":  {"routine_id": mine.ID},
	} {
		if out := w.status(http.StatusNotFound, w.bobConv, tool, args); out["code"] != "routine_not_found" {
			t.Fatalf("%s by another member = %v", tool, out)
		}
		if out := w.status(http.StatusNotFound, w.aliceConv2, tool, args); out["code"] != "routine_not_found" {
			t.Fatalf("%s from another workspace = %v", tool, out)
		}
	}
	if paused, title := w.stored(mine.ID); paused || title != "Alice's" {
		t.Fatalf("after the refusals: paused=%v title=%q, want untouched", paused, title)
	}
	for conv, want := range map[int64]int{w.bobConv: 0, w.aliceConv2: 0, w.aliceConv: 1} {
		if got := w.ok(conv, "list_routines", map[string]any{})["routines"].([]any); len(got) != want {
			t.Fatalf("list_routines for conversation %d = %d routines, want %d", conv, len(got), want)
		}
	}
}

func TestUpdatingARunningRoutinePausesItAgain(t *testing.T) {
	w := newWorld(t)
	r := w.running(w.alice, w.one, "Running")
	if r.PausedAt != nil {
		t.Fatal("setup: the routine should be running")
	}
	out := w.ok(w.aliceConv, "update_routine", map[string]any{
		"routine_id": r.ID, "prompt": "Something else entirely.", "calendar": map[string]any{"at": "09:30"},
	})
	got := routineOf(t, out)
	if out["needs_confirmation"] != true || got["paused"] != true || got["prompt"] != "Something else entirely." {
		t.Fatalf("update_routine = %v", out)
	}
	if zone := got["calendar"].(map[string]any)["time_zone"]; zone != "UTC" {
		t.Fatalf("a calendar change without a zone = %v, want the caller's", zone)
	}
	if paused, _ := w.stored(r.ID); !paused {
		t.Fatal("the stored routine is still running")
	}
}

func TestATitleOnlyUpdateAndAPauseNeverCarryTheStoredPrompt(t *testing.T) {
	w := newWorld(t)
	r := w.running(w.alice, w.one, "Running")
	renamed := routineOf(t, w.ok(w.aliceConv, "update_routine", map[string]any{"routine_id": r.ID, "title": "Renamed"}))
	if _, has := renamed["prompt"]; has {
		t.Fatalf("a title-only update returned the stored prompt: %v", renamed)
	}
	if renamed["id"] != float64(r.ID) || renamed["title"] != "Renamed" || renamed["paused"] != true || renamed["version"] == nil {
		t.Fatalf("a title-only update = %v, want id, title, paused and version", renamed)
	}
	paused := routineOf(t, w.ok(w.aliceConv, "pause_routine", map[string]any{"routine_id": r.ID}))
	for _, field := range []string{"prompt", "calendar", "notify", "model"} {
		if _, has := paused[field]; has {
			t.Fatalf("pause_routine returned %s: %v", field, paused)
		}
	}
	if paused["version"] != renamed["version"] {
		t.Fatalf("pausing a paused routine moved its version: %v then %v", renamed["version"], paused["version"])
	}
}

func TestAConversationModelTheRoutineRefusesFallsBackToTheDefault(t *testing.T) {
	w := newWorld(t)
	w.reader("openai", strings.Repeat("m", 201), nil)
	out := w.ok(w.aliceConv, "propose_routine", proposal("long id"))
	if m := routineModel(t, routineOf(t, out)); m != (routines.Model{}) {
		t.Fatalf("a model id over the routine's limit = %+v, want the default", m)
	}
	w.reader("openai", strings.Repeat("m", 200), nil)
	if m := routineModel(t, routineOf(t, w.ok(w.aliceConv, "propose_routine", proposal("limit id")))); m.ModelID != strings.Repeat("m", 200) {
		t.Fatalf("a model id at the limit = %+v, want it kept", m)
	}
}

func TestAnUpdateThatChangesNothingDoesNotPause(t *testing.T) {
	w := newWorld(t)
	r := w.running(w.alice, w.one, "Running")
	w.status(http.StatusBadRequest, w.aliceConv, "update_routine", map[string]any{"routine_id": r.ID})
	w.status(http.StatusBadRequest, w.aliceConv, "update_routine", map[string]any{"title": "no id"})
	w.status(http.StatusBadRequest, w.aliceConv, "update_routine", map[string]any{"routine_id": r.ID, "title": ""})
	if paused, _ := w.stored(r.ID); paused {
		t.Fatal("a refused update paused the routine")
	}
}

func TestPausingARoutineIsRepeatable(t *testing.T) {
	w := newWorld(t)
	r := w.running(w.alice, w.one, "Running")
	for i := 0; i < 2; i++ {
		out := routineOf(t, w.ok(w.aliceConv, "pause_routine", map[string]any{"routine_id": r.ID}))
		if out["paused"] != true {
			t.Fatalf("pause %d = %v", i, out)
		}
	}
	if paused, _ := w.stored(r.ID); !paused {
		t.Fatal("the routine is running after pause_routine")
	}
}

func TestNoRoutineToolCanTurnARoutineOnOrDeleteOne(t *testing.T) {
	w := newWorld(t)
	names := map[string]bool{}
	for _, d := range Definitions() {
		if !strings.Contains(d.Name, "routine") {
			continue
		}
		names[d.Name] = true
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(d.InputSchema, &schema); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"paused", "model", "enabled", "resume", "delete"} {
			if _, ok := schema.Properties[field]; ok {
				t.Errorf("%s takes %q", d.Name, field)
			}
		}
		if (d.Name == "list_routines") != d.ReadOnly {
			t.Errorf("%s read_only = %v", d.Name, d.ReadOnly)
		}
	}
	if len(names) != 5 || !names["routine_notify"] || !names["list_routines"] || !names["propose_routine"] || !names["update_routine"] || !names["pause_routine"] {
		t.Fatalf("routine tools = %v, want exactly list, propose, update and pause", names)
	}

	r := w.running(w.alice, w.one, "Running")
	w.ok(w.aliceConv, "pause_routine", map[string]any{"routine_id": r.ID})
	for tool, args := range map[string]map[string]any{
		"pause_routine":  {"routine_id": r.ID, "paused": false},
		"update_routine": {"routine_id": r.ID, "title": "x", "paused": false},
		"propose_routine": func() map[string]any {
			p := proposal("x")
			p["paused"] = false
			return p
		}(),
	} {
		w.status(http.StatusBadRequest, w.aliceConv, tool, args)
	}
	for _, tool := range []string{"resume_routine", "turn_on_routine", "delete_routine"} {
		w.status(http.StatusNotFound, w.aliceConv, tool, map[string]any{"routine_id": r.ID})
	}
	if paused, _ := w.stored(r.ID); !paused {
		t.Fatal("a routine tool turned a routine on")
	}
}

func TestTheTwentyFirstProposalIsRefusedWithItsCode(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < routines.MaxPerPerson; i++ {
		w.ok(w.aliceConv, "propose_routine", proposal("n"))
	}
	if out := w.status(http.StatusConflict, w.aliceConv, "propose_routine", proposal("one too many")); out["code"] != "routine_limit" {
		t.Fatalf("21st = %v", out)
	}
}

func TestTheRoutineListStaysSmallWhateverThePromptsHold(t *testing.T) {
	w := newWorld(t)
	long := strings.Repeat("é", routines.MaxPrompt)
	for i := 0; i < routines.MaxPerPerson; i++ {
		args := proposal("big")
		args["prompt"] = long
		w.ok(w.aliceConv, "propose_routine", args)
	}
	code, out := w.call(w.aliceConv, "list_routines", map[string]any{})
	if code != http.StatusOK || len(out["routines"].([]any)) != routines.MaxPerPerson {
		t.Fatalf("list_routines = %d", code)
	}
	for _, r := range out["routines"].([]any) {
		if _, has := r.(map[string]any)["prompt"]; has {
			t.Fatal("the list carries a prompt")
		}
	}
}

func TestRoutineNotifyBindsTheOpenRunToItsOwnersConversation(t *testing.T) {
	w := newWorld(t)
	r := w.running(w.alice, w.one, "Notice")
	var run, conv int64
	if err := w.db.QueryRow(`INSERT INTO routine_runs (routine_id, occurrence, state) VALUES (?, 'test-notice', 'starting') RETURNING id`, r.ID).Scan(&run); err != nil {
		t.Fatal(err)
	}
	if err := w.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, origin, origin_kind, origin_routine_id) VALUES (?, ?, 9999, 'routine', ?, 'routine', ?) RETURNING id`, w.one, w.alice, "routine-run:"+fmt.Sprint(run), r.ID).Scan(&conv); err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(`{"message":"Look here"}`)
	for _, c := range []Caller{{Workspace: w.one, User: w.alice, Conversation: w.aliceConv}, {Workspace: w.one, User: w.bob, Conversation: conv}, {Workspace: w.two, User: w.alice, Conversation: conv}, {Workspace: w.one, User: w.alice, Conversation: conv, Token: "token"}} {
		if _, err := w.tools.Call(context.Background(), c, "routine_notify", args); err == nil {
			t.Fatalf("accepted caller %+v", c)
		}
	}
	c := Caller{Workspace: w.one, User: w.alice, Conversation: conv}
	tooLong, _ := json.Marshal(map[string]string{"message": strings.Repeat("x", 501)})
	if _, err := w.tools.Call(context.Background(), c, "routine_notify", tooLong); err == nil {
		t.Fatal("accepted a message over 500 characters")
	}
	if _, err := w.tools.Call(context.Background(), c, "routine_notify", args); err != nil {
		t.Fatal(err)
	}
	var requested bool
	var note string
	if err := w.db.QueryRow(`SELECT notify_requested, note FROM routine_runs WHERE id = ?`, run).Scan(&requested, &note); err != nil || !requested || note != "Look here" {
		t.Fatalf("request %v %q %v", requested, note, err)
	}
	w.exec(`UPDATE routine_runs SET state = 'done' WHERE id = ?`, run)
	if _, err := w.tools.Call(context.Background(), c, "routine_notify", args); err == nil {
		t.Fatal("accepted a finished run")
	}
}

func TestRoutineToolsKeepDatesOutsideTheCalendarAndWaitForConfirmation(t *testing.T) {
	w := newWorld(t)
	w.routines.WithClock(func() time.Time { return time.Date(2027, 1, 1, 6, 0, 0, 0, time.UTC) })
	w.exec(`UPDATE users SET time_zone = 'Europe/Lisbon' WHERE id = ?`, w.alice)
	in := proposal("Friday")
	in["once_on"] = "2027-01-08"
	in["calendar"] = map[string]any{"at": "09:00"}
	out := w.ok(w.aliceConv, "propose_routine", in)
	r := routineOf(t, out)
	if out["needs_confirmation"] != true || r["paused_at"] == nil || r["once_on"] != in["once_on"] || r["calendar"].(map[string]any)["time_zone"] != "Europe/Lisbon" {
		t.Fatal(out)
	}
	args := map[string]any{"routine_id": r["id"], "once_on": "", "end_date": "2027-03-31"}
	w.status(404, w.bobConv, "update_routine", args)
	out = w.ok(w.aliceConv, "update_routine", args)
	got := routineOf(t, out)
	if out["needs_confirmation"] != true || got["paused"] != true || got["end_date"] != args["end_date"] || got["once_on"] != "" || got["prompt"] != nil {
		t.Fatal(out)
	}
	listed := w.ok(w.aliceConv, "list_routines", map[string]any{})["routines"].([]any)[0].(map[string]any)
	if listed["end_date"] != args["end_date"] || listed["once_on"] != nil || listed["prompt"] != nil {
		t.Fatal(listed)
	}
	w.status(400, w.aliceConv, "update_routine", map[string]any{"routine_id": r["id"], "end_date": "2026-12-29"})
	w.ok(w.aliceConv, "update_routine", map[string]any{"routine_id": r["id"], "end_date": ""})
}

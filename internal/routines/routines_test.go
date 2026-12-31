package routines

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/schedule"
)

type world struct {
	t     *testing.T
	db    *sql.DB
	svc   *Service
	now   time.Time
	ws    int64
	other int64
	ann   int64
	bob   int64
	dave  int64
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: d, now: time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)}
	w.svc = New(d).WithClock(func() time.Time { return w.now })
	w.svc.SetPolicy(agentpolicy.New(d))
	w.ann = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('ann@example.com', 'N', 'x') RETURNING id`)
	w.bob = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'N', 'x') RETURNING id`)
	w.dave = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('dave@example.com', 'N', 'x') RETURNING id`)
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	w.other = w.scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin'), (?, ?, 'member'), (?, ?, 'admin')`,
		w.ws, w.ann, w.ws, w.bob, w.other, w.dave)
	return w
}

func (w *world) scalar(q string, args ...any) int64 {
	w.t.Helper()
	var v int64
	if err := w.db.QueryRow(q, args...).Scan(&v); err != nil {
		w.t.Fatal(err)
	}
	return v
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.db.Exec(q, args...); err != nil {
		w.t.Fatal(err)
	}
}

func weekdays8() schedule.Calendar {
	return schedule.Calendar{Days: []string{"mon", "tue", "wed", "thu", "fri"}, At: "08:00", Zone: "America/Sao_Paulo"}
}

func input(title string) Input {
	return Input{Title: title, Prompt: "Summarize what changed on my boards.", Calendar: weekdays8(), Notify: NotifyAgent}
}

func (w *world) create(user int64, title string) Routine {
	w.t.Helper()
	r, err := w.svc.Create(context.Background(), w.ws, user, input(title))
	if err != nil {
		w.t.Fatalf("create %s: %v", title, err)
	}
	return r
}

func code(err error) apierr.Code {
	var api *apierr.Error
	if errors.As(err, &api) {
		return api.Code
	}
	return ""
}

func TestACreatedRoutineKeepsItsNormalCalendarAndShowsTheNextRun(t *testing.T) {
	w := newWorld(t)
	in := input("Morning summary")
	in.Calendar = schedule.Calendar{Days: []string{"FRI", "mon", "mon"}, At: "08:00", Zone: "America/Sao_Paulo"}
	r, err := w.svc.Create(context.Background(), w.ws, w.ann, in)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.Calendar.Days, ","); got != "mon,fri" {
		t.Fatalf("calendar days = %s, want mon,fri", got)
	}
	if r.NextRunAt == nil || *r.NextRunAt != "2026-12-04T11:00:00.000Z" {
		t.Fatalf("next run = %v, want 2026-12-04T11:00:00.000Z (08:00 in Sao Paulo on the Friday)", r.NextRunAt)
	}
}

func TestTheNextRunSkipsToTheNextAllowedDay(t *testing.T) {
	w := newWorld(t)
	in := input("Fridays")
	in.Calendar = schedule.Calendar{Days: []string{"fri"}, At: "08:00", Zone: "UTC"}
	r, err := w.svc.Create(context.Background(), w.ws, w.ann, in)
	if err != nil {
		t.Fatal(err)
	}
	if r.NextRunAt == nil || *r.NextRunAt != "2026-12-04T08:00:00.000Z" {
		t.Fatalf("next run = %v, want the Friday", r.NextRunAt)
	}
}

func TestAPausedRoutineHasNoNextRunAndResumingBringsItBack(t *testing.T) {
	w := newWorld(t)
	r := w.create(w.ann, "Pausable")
	yes, no := true, false
	paused, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Paused: &yes})
	if err != nil {
		t.Fatal(err)
	}
	if paused.PausedAt == nil || paused.NextRunAt != nil {
		t.Fatalf("paused = %+v", paused)
	}
	resumed, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Paused: &no})
	if err != nil {
		t.Fatal(err)
	}
	if resumed.PausedAt != nil || resumed.NextRunAt == nil {
		t.Fatalf("resumed = %+v", resumed)
	}
}

func TestInvalidInputIsRefusedWithItsOwnCode(t *testing.T) {
	w := newWorld(t)
	cases := map[string]struct {
		mod  func(*Input)
		want apierr.Code
	}{
		"blank title":        {func(in *Input) { in.Title = "   " }, apierr.CodeRoutineTitleLength},
		"long title":         {func(in *Input) { in.Title = strings.Repeat("a", MaxTitle+1) }, apierr.CodeRoutineTitleLength},
		"blank prompt":       {func(in *Input) { in.Prompt = " \n" }, apierr.CodeRoutinePromptLength},
		"long prompt":        {func(in *Input) { in.Prompt = strings.Repeat("é", MaxPrompt+1) }, apierr.CodeRoutinePromptLength},
		"no zone":            {func(in *Input) { in.Calendar.Zone = "" }, apierr.CodeRoutineCalendar},
		"unknown zone":       {func(in *Input) { in.Calendar.Zone = "Mars/Base" }, apierr.CodeRoutineCalendar},
		"time and interval":  {func(in *Input) { in.Calendar.EveryMin = 120 }, apierr.CodeRoutineCalendar},
		"neither":            {func(in *Input) { in.Calendar.At = "" }, apierr.CodeRoutineCalendar},
		"bad day":            {func(in *Input) { in.Calendar.Days = []string{"funday"} }, apierr.CodeRoutineCalendar},
		"too frequent":       {func(in *Input) { in.Calendar = schedule.Calendar{EveryMin: 5, Zone: "UTC"} }, apierr.CodeRoutineCalendar},
		"no notify":          {func(in *Input) { in.Notify = "" }, apierr.CodeRoutineNotifyMode},
		"unknown notify":     {func(in *Input) { in.Notify = "sometimes" }, apierr.CodeRoutineNotifyMode},
		"half a model":       {func(in *Input) { in.Model = Model{Provider: "acme"} }, apierr.CodeRoutineModelUnknown},
		"half a model again": {func(in *Input) { in.Model = Model{ModelID: "big"} }, apierr.CodeRoutineModelUnknown},
		"a CLI model":        {func(in *Input) { in.Model = Model{Provider: "cli-claude", ModelID: "default"} }, apierr.CodeRoutineModelCLI},
	}
	for name, c := range cases {
		in := input("Case")
		c.mod(&in)
		if _, err := w.svc.Create(context.Background(), w.ws, w.ann, in); code(err) != c.want {
			t.Errorf("%s: err = %v (%s), want %s", name, err, code(err), c.want)
		}
	}
	if n := w.scalar(`SELECT count(*) FROM routines`); n != 0 {
		t.Fatalf("%d routines were stored by refused requests", n)
	}
}

func TestAnotherPersonsPersonalProviderIsRefusedAndTheirsIsAccepted(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	in := input("Models")
	in.Model = Model{Provider: "u" + itoa(w.bob) + "-acme", ModelID: "big"}
	if _, err := w.svc.Create(ctx, w.ws, w.ann, in); code(err) != apierr.CodeRoutineModelUnknown {
		t.Fatalf("ann with bob's provider: %v", err)
	}
	if _, err := w.svc.Create(ctx, w.ws, w.bob, in); err != nil {
		t.Fatalf("bob with his own provider: %v", err)
	}
	in.Model = Model{Provider: "ws" + itoa(w.other) + "-shared", ModelID: "big"}
	if _, err := w.svc.Create(ctx, w.ws, w.ann, in); code(err) != apierr.CodeRoutineModelUnknown {
		t.Fatalf("a provider of another workspace: %v", err)
	}
	in.Model = Model{Provider: "ws" + itoa(w.ws) + "-shared", ModelID: "big"}
	if _, err := w.svc.Create(ctx, w.ws, w.ann, in); err != nil {
		t.Fatalf("a provider of this workspace: %v", err)
	}
}

func TestAnUpdateChecksTheModelAgainAndChangesNothingWhenRefused(t *testing.T) {
	w := newWorld(t)
	r := w.create(w.ann, "Models")
	ctx := context.Background()
	title := "Changed"
	for name, m := range map[string]Model{
		"cli":     {Provider: "cli-codex", ModelID: "default"},
		"foreign": {Provider: "u" + itoa(w.bob) + "-acme", ModelID: "big"},
	} {
		if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Title: &title, Model: &m}); err == nil {
			t.Fatalf("%s model accepted", name)
		}
	}
	got, err := w.svc.Get(ctx, w.ws, w.ann, r.ID)
	if err != nil || got.Title != "Models" || got.Model != (Model{}) {
		t.Fatalf("after refused updates = %+v, %v", got, err)
	}
	clear := Model{}
	if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Model: &clear}); err != nil {
		t.Fatalf("clearing the model: %v", err)
	}
}

func TestAnEmptyUpdateIsRefused(t *testing.T) {
	w := newWorld(t)
	r := w.create(w.ann, "Same")
	if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{}); code(err) != apierr.CodeBadRequest {
		t.Fatalf("err = %v", err)
	}
}

func TestThePersonLimitIsTwentyPerWorkspaceAndAnotherPersonIsNotCounted(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < MaxPerPerson; i++ {
		w.create(w.ann, "R"+itoa(int64(i)))
	}
	if _, err := w.svc.Create(context.Background(), w.ws, w.ann, input("21st")); code(err) != apierr.CodeRoutineLimit {
		t.Fatalf("21st: %v", err)
	}
	w.create(w.bob, "Bob's first")
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.other, w.ann)
	if _, err := w.svc.Create(context.Background(), w.other, w.ann, input("In the other workspace")); err != nil {
		t.Fatalf("a first routine in another workspace: %v", err)
	}
	r := w.create(w.bob, "Bob's second")
	if err := w.svc.Delete(context.Background(), w.ws, w.bob, r.ID); err != nil {
		t.Fatal(err)
	}
}

func TestTwoCreatesAtTheLimitMakeOneRoutine(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < MaxPerPerson-1; i++ {
		w.create(w.ann, "R"+itoa(int64(i)))
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = w.svc.Create(context.Background(), w.ws, w.ann, input("Racing"))
		}()
	}
	wg.Wait()
	made := 0
	for _, err := range errs {
		switch {
		case err == nil:
			made++
		case code(err) != apierr.CodeRoutineLimit:
			t.Fatalf("err = %v", err)
		}
	}
	if n := w.scalar(`SELECT count(*) FROM routines WHERE owner_id = ?`, w.ann); made != 1 || n != MaxPerPerson {
		t.Fatalf("made %d, stored %d", made, n)
	}
}

func TestARoutineIsInvisibleToEveryoneButItsOwnerOnEveryMethod(t *testing.T) {
	w := newWorld(t)
	r := w.create(w.ann, "Private")
	ctx := context.Background()
	title := "Taken"
	cases := map[string]struct {
		workspace, user int64
	}{
		"another member":           {w.ws, w.bob},
		"a member of another work": {w.other, w.dave},
		"the owner, wrong work":    {w.other, w.ann},
		"nobody":                   {w.ws, 0},
	}
	for name, c := range cases {
		if _, err := w.svc.Get(ctx, c.workspace, c.user, r.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s get: %v", name, err)
		}
		if _, err := w.svc.Update(ctx, c.workspace, c.user, r.ID, Patch{Title: &title}); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s update: %v", name, err)
		}
		if _, err := w.svc.Update(ctx, c.workspace, c.user, r.ID, Patch{}); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s empty update: %v", name, err)
		}
		if err := w.svc.Owns(ctx, c.workspace, c.user, r.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s owns: %v", name, err)
		}
		if _, err := w.svc.Runs(ctx, c.workspace, c.user, r.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s runs: %v", name, err)
		}
		if err := w.svc.Delete(ctx, c.workspace, c.user, r.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s delete: %v", name, err)
		}
		if list, err := w.svc.List(ctx, c.workspace, c.user); err != nil || len(list) != 0 {
			t.Errorf("%s list: %v %v", name, list, err)
		}
	}
	if err := w.svc.Owns(ctx, w.ws, w.ann, r.ID); err != nil {
		t.Fatalf("the owner owns it: %v", err)
	}
	if got, err := w.svc.Get(ctx, w.ws, w.ann, r.ID); err != nil || got.Title != "Private" {
		t.Fatalf("the owner's routine changed: %+v %v", got, err)
	}
}

func TestACreateByANonMemberIsNotFoundAndStoresNothing(t *testing.T) {
	w := newWorld(t)
	if _, err := w.svc.Create(context.Background(), w.other, w.ann, input("Not a member")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if n := w.scalar(`SELECT count(*) FROM routines`); n != 0 {
		t.Fatalf("%d routines stored", n)
	}
}

func TestADisabledOwnersRoutinesAreNotShownOrChanged(t *testing.T) {
	w := newWorld(t)
	r := w.create(w.bob, "Bob's")
	ctx := context.Background()
	w.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.bob)
	if _, err := w.svc.Get(ctx, w.ws, w.bob, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	if _, err := w.svc.Create(ctx, w.ws, w.bob, input("New")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("create: %v", err)
	}
	if err := w.svc.Owns(ctx, w.ws, w.bob, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("owns: %v", err)
	}
	w.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, w.bob)
	if _, err := w.svc.Get(ctx, w.ws, w.bob, r.ID); err != nil {
		t.Fatalf("enabled again: %v", err)
	}
	if err := w.svc.Owns(ctx, w.ws, w.bob, r.ID); err != nil {
		t.Fatalf("owns when enabled again: %v", err)
	}
}

func TestARemovedMembersRoutinesAreDeletedWithTheirRuns(t *testing.T) {
	w := newWorld(t)
	r := w.create(w.bob, "Bob's")
	w.exec(`INSERT INTO routine_runs (routine_id, occurrence, state) VALUES (?, 'o1', 'done')`, r.ID)
	kept := w.create(w.ann, "Ann's")
	w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob)
	if n := w.scalar(`SELECT count(*) FROM routines WHERE owner_id = ?`, w.bob); n != 0 {
		t.Fatalf("%d routines of a removed member", n)
	}
	if n := w.scalar(`SELECT count(*) FROM routine_runs`); n != 0 {
		t.Fatalf("%d runs of a removed member's routine", n)
	}
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.bob)
	if list, err := w.svc.List(context.Background(), w.ws, w.bob); err != nil || len(list) != 0 {
		t.Fatalf("a member added again gets %v %v", list, err)
	}
	if _, err := w.svc.Get(context.Background(), w.ws, w.ann, kept.ID); err != nil {
		t.Fatalf("another member's routine: %v", err)
	}
}

func TestAWorkspaceTakesItsRoutinesAndAnIDIsNotReused(t *testing.T) {
	w := newWorld(t)
	first := w.create(w.ann, "First")
	if err := w.svc.Delete(context.Background(), w.ws, w.ann, first.ID); err != nil {
		t.Fatal(err)
	}
	second := w.create(w.ann, "Second")
	if second.ID == first.ID {
		t.Fatalf("a deleted routine's id %d was given again", first.ID)
	}
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.ws)
	if n := w.scalar(`SELECT count(*) FROM routines`); n != 0 {
		t.Fatalf("%d routines left after the workspace went", n)
	}
}

func TestARoutineNeverChangesItsOwnerOrWorkspace(t *testing.T) {
	w := newWorld(t)
	r := w.create(w.ann, "Mine")
	if _, err := w.db.Exec(`UPDATE routines SET owner_id = ? WHERE id = ?`, w.bob, r.ID); err == nil {
		t.Fatal("the owner changed")
	}
	if _, err := w.db.Exec(`UPDATE routines SET workspace_id = ? WHERE id = ?`, w.other, r.ID); err == nil {
		t.Fatal("the workspace changed")
	}
	if _, err := w.db.Exec(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify) VALUES (?, ?, 't', 'p', '{}', 'always')`, w.other, w.ann); err == nil {
		t.Fatal("a routine was made for someone who isn't a member")
	}
}

func TestRunsAreListedNewestFirstAndCapped(t *testing.T) {
	w := newWorld(t)
	r := w.create(w.ann, "Runs")
	for i := 0; i < MaxRuns+5; i++ {
		w.exec(`INSERT INTO routine_runs (routine_id, occurrence, state, note) VALUES (?, ?, 'done', 'n')`, r.ID, "o"+itoa(int64(i)))
	}
	runs, err := w.svc.Runs(context.Background(), w.ws, w.ann, r.ID)
	if err != nil || len(runs) != MaxRuns {
		t.Fatalf("runs = %d, %v", len(runs), err)
	}
	if runs[0].ID < runs[1].ID {
		t.Fatal("not newest first")
	}
	got, err := w.svc.Get(context.Background(), w.ws, w.ann, r.ID)
	if err != nil || got.LastRun == nil || got.LastRun.ID != runs[0].ID || got.LastRun.Note != "n" {
		t.Fatalf("last run = %+v, %v", got.LastRun, err)
	}
}

func TestARunOfATrashedConversationHasNoConversationUntilItIsRestored(t *testing.T) {
	w := newWorld(t)
	r := w.create(w.ann, "Trash")
	conv := w.scalar(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 501, 'Run') RETURNING id`, w.ws, w.ann)
	w.exec(`INSERT INTO routine_runs (routine_id, occurrence, state, conversation_id) VALUES (?, 'o1', 'done', ?)`, r.ID, conv)
	shown := func() *int64 {
		t.Helper()
		runs, err := w.svc.Runs(context.Background(), w.ws, w.ann, r.ID)
		if err != nil || len(runs) != 1 {
			t.Fatalf("runs = %+v, %v", runs, err)
		}
		got, err := w.svc.Get(context.Background(), w.ws, w.ann, r.ID)
		if err != nil || got.LastRun == nil || (got.LastRun.ConversationID == nil) != (runs[0].ConversationID == nil) {
			t.Fatalf("last run = %+v, %v", got.LastRun, err)
		}
		return runs[0].ConversationID
	}
	if id := shown(); id == nil || *id != conv {
		t.Fatalf("conversation = %v", id)
	}
	w.exec(`UPDATE conversations SET trashed_at = 1 WHERE id = ?`, conv)
	if id := shown(); id != nil {
		t.Fatalf("trashed conversation shown: %d", *id)
	}
	w.exec(`UPDATE conversations SET trashed_at = NULL WHERE id = ?`, conv)
	if id := shown(); id == nil || *id != conv {
		t.Fatalf("restored conversation = %v", id)
	}
}

func TestAControlCharacterInATitleOrPromptIsRefusedWithTheFieldsCode(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	r := w.create(w.ann, "Kept")
	for _, bad := range []string{"\x00text", "te\x00xt", "text\x00", "te\x07xt", "te\x1bxt", "te\u0085xt"} {
		in := input("Case")
		in.Title = bad
		if _, err := w.svc.Create(ctx, w.ws, w.ann, in); code(err) != apierr.CodeRoutineTitleLength {
			t.Errorf("title %q: %v", bad, err)
		}
		in = input("Case")
		in.Prompt = bad
		if _, err := w.svc.Create(ctx, w.ws, w.ann, in); code(err) != apierr.CodeRoutinePromptLength {
			t.Errorf("prompt %q: %v", bad, err)
		}
		if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Title: &bad}); code(err) != apierr.CodeRoutineTitleLength {
			t.Errorf("patched title %q: %v", bad, err)
		}
		if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Prompt: &bad}); code(err) != apierr.CodeRoutinePromptLength {
			t.Errorf("patched prompt %q: %v", bad, err)
		}
	}
	lines := "one\r\n\ttwo\nthree"
	if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Prompt: &lines}); err != nil {
		t.Fatalf("line breaks and tabs in a prompt: %v", err)
	}
	if n := w.scalar(`SELECT count(*) FROM routines`); n != 1 {
		t.Fatalf("%d routines stored", n)
	}
}

func TestACreateForADisabledOwnerNeverReachesTheInsert(t *testing.T) {
	w := newWorld(t)
	w.exec(`CREATE TRIGGER probe_insert BEFORE INSERT ON routines
		WHEN EXISTS (SELECT 1 FROM users WHERE id = NEW.owner_id AND disabled_at IS NOT NULL)
		BEGIN SELECT RAISE(ABORT, 'insert for a disabled owner'); END`)
	w.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.bob)
	if _, err := w.svc.Create(context.Background(), w.ws, w.bob, input("Disabled")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want not found without an insert attempt", err)
	}
}

func TestAnUpdateChecksTheStoredModelEvenWhenItIsNotChangedButAPauseAlwaysWorks(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	yes := true
	title := "Changed"
	for name, stored := range map[string]struct {
		model Model
		want  apierr.Code
	}{
		"a CLI model":          {Model{Provider: "cli-codex", ModelID: "default"}, apierr.CodeRoutineModelCLI},
		"another person's one": {Model{Provider: "u" + itoa(w.bob) + "-acme", ModelID: "big"}, apierr.CodeRoutineModelUnknown},
		"another workspace's":  {Model{Provider: "ws" + itoa(w.other) + "-shared", ModelID: "big"}, apierr.CodeRoutineModelUnknown},
	} {
		r := w.create(w.ann, "Held")
		w.exec(`UPDATE routines SET provider = ?, model_id = ? WHERE id = ?`, stored.model.Provider, stored.model.ModelID, r.ID)
		before, err := w.svc.Get(ctx, w.ws, w.ann, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		for what, patch := range map[string]Patch{"a title": {Title: &title}, "a pause with a title": {Title: &title, Paused: &yes}} {
			if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, patch); code(err) != stored.want {
				t.Errorf("%s held, %s changed: err = %v, want %s", name, what, err, stored.want)
			}
		}
		after, err := w.svc.Get(ctx, w.ws, w.ann, r.ID)
		if err != nil || after.Title != before.Title || after.PausedAt != nil || after.UpdatedAt != before.UpdatedAt || after.Model != before.Model {
			t.Errorf("%s held: row changed to %+v from %+v (%v)", name, after, before, err)
		}
		paused, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Paused: &yes})
		if err != nil || paused.PausedAt == nil || paused.NextRunAt != nil || paused.Title != before.Title || paused.Model != before.Model {
			t.Errorf("%s held: paused = %+v, %v", name, paused, err)
		}
	}
}

func TestACalendarWithNoNextOccurrenceIsRefusedAtTheEndOfTime(t *testing.T) {
	w := newWorld(t)
	w.now = schedule.MaxRunAt
	if _, err := w.svc.Create(context.Background(), w.ws, w.ann, input("Too late")); code(err) != apierr.CodeRoutineCalendar {
		t.Fatalf("create at the last instant: %v", err)
	}
	if n := w.scalar(`SELECT count(*) FROM routines`); n != 0 {
		t.Fatalf("%d routines stored", n)
	}
	w.now = time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	r := w.create(w.ann, "Fine")
	w.now = schedule.MaxRunAt
	at := schedule.Calendar{Days: []string{"mon"}, At: "09:00", Zone: "UTC"}
	if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Calendar: &at}); code(err) != apierr.CodeRoutineCalendar {
		t.Fatalf("calendar change at the last instant: %v", err)
	}
}

func TestAProviderOrModelIDOverTheLimitIsRefusedWithTheRoutineCode(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	shared := "ws" + itoa(w.ws) + "-"
	longProvider := shared + strings.Repeat("a", maxModelField-len(shared)+1)
	longID := strings.Repeat("b", maxModelField+1)
	cases := map[string]Model{
		"a long provider": {Provider: longProvider, ModelID: "big"},
		"a long model id": {Provider: shared + "acme", ModelID: longID},
	}
	for name, m := range cases {
		in := input("Long")
		in.Model = m
		if _, err := w.svc.Create(ctx, w.ws, w.ann, in); code(err) != apierr.CodeRoutineModelUnknown {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	in := input("At the limit")
	in.Model = Model{Provider: longProvider[:maxModelField], ModelID: longID[:maxModelField]}
	if _, err := w.svc.Create(ctx, w.ws, w.ann, in); code(err) != apierr.CodeRoutineModelUnknown {
		t.Fatalf("two fields too long to be named together: %v", err)
	}
	provider := longProvider[:100]
	in.Model = Model{Provider: provider, ModelID: longID[:providers.MaxModelUnits-len(provider)-1]}
	if _, err := w.svc.Create(ctx, w.ws, w.ann, in); err != nil {
		t.Fatalf("a name at the limit: %v", err)
	}
}

func TestTheTableRefusesWhatTheServiceWouldNotStore(t *testing.T) {
	w := newWorld(t)
	insert := func(title, prompt, provider, model string) error {
		_, err := w.db.Exec(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, provider, model_id, notify)
			VALUES (?, ?, ?, ?, '{}', ?, ?, 'always')`, w.ws, w.ann, title, prompt, provider, model)
		return err
	}
	cases := map[string][4]string{
		"an empty title":          {"", "p", "", ""},
		"a title over the limit":  {strings.Repeat("t", MaxTitle+1), "p", "", ""},
		"an empty prompt":         {"t", "", "", ""},
		"a prompt over the limit": {"t", strings.Repeat("p", MaxPrompt+1), "", ""},
		"a long provider":         {"t", "p", strings.Repeat("a", maxModelField+1), "m"},
		"a long model id":         {"t", "p", "a", strings.Repeat("m", maxModelField+1)},
		"a provider alone":        {"t", "p", "a", ""},
	}
	for name, c := range cases {
		if err := insert(c[0], c[1], c[2], c[3]); err == nil {
			t.Errorf("%s was stored", name)
		}
	}
	if err := insert(strings.Repeat("t", MaxTitle), strings.Repeat("p", MaxPrompt), strings.Repeat("a", maxModelField), strings.Repeat("m", maxModelField)); err != nil {
		t.Fatalf("a row at every limit: %v", err)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

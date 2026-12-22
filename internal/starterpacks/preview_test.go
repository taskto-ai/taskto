package starterpacks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/skills"
)

type fakeDocs struct {
	glossary map[int64]bool
	texts    map[int64]string
	asked    int
	puts     int
}

func (d *fakeDocs) ReadText(_ context.Context, sp access.Space, name, _ string, _ int64) (knowledge.Doc, error) {
	if name == GlossaryFile && d.glossary[sp.ID] {
		return knowledge.Doc{Content: []byte(d.texts[sp.ID])}, nil
	}
	return knowledge.Doc{}, knowledge.ErrNotFound
}

func (d *fakeDocs) Put(_ context.Context, sp access.Space, _ string, content []byte, _ string, _ knowledge.Author, _ string) (knowledge.Result, error) {
	d.puts++
	if d.glossary[sp.ID] {
		return knowledge.Result{}, knowledge.ErrConflict
	}
	d.glossary[sp.ID] = true
	d.texts[sp.ID] = string(content)
	return knowledge.Result{}, nil
}

func (d *fakeDocs) Metadata(_ context.Context, sp access.Space, name string) (knowledge.Entry, error) {
	d.asked++
	if name == GlossaryFile && d.glossary[sp.ID] {
		return knowledge.Entry{Path: name}, nil
	}
	return knowledge.Entry{}, knowledge.ErrNotFound
}

type fakeQuota struct{ over bool }

func (q fakeQuota) Check(context.Context, quota.Queryer, access.Space, int64) error {
	if q.over {
		return quota.ErrExceeded
	}
	return nil
}

type world struct {
	t     *testing.T
	db    *sql.DB
	hooks *db.Hooks
	svc   *Service
	docs  *fakeDocs
	ws    int64
	other int64
	ann   int64
	bob   int64
	carl  int64
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	hooks := &db.Hooks{}
	d, err := db.OpenHooked(ctx, filepath.Join(t.TempDir(), db.FileName), hooks)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: d, hooks: hooks, docs: &fakeDocs{glossary: map[int64]bool{}, texts: map[int64]string{}}}
	checker := access.New(d, nil)
	w.svc = NewService(d, checker, w.docs, nil, boards.New(d, checker))
	w.ann = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('ann@example.com', 'Ann', 'x') RETURNING id`)
	w.bob = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'Bob', 'x') RETURNING id`)
	w.carl = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('carl@example.com', 'Carl', 'x') RETURNING id`)
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	w.other = w.scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, w.ann)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.bob)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.other, w.carl)
	return w
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	var err error
	dbtest.Apart(func() { _, err = w.db.Exec(q, args...) })
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) scalar(q string, args ...any) int64 {
	w.t.Helper()
	var v int64
	if err := w.db.QueryRow(q, args...).Scan(&v); err != nil {
		w.t.Fatal(err)
	}
	return v
}

func (w *world) space(ws int64, name string, editor int64) (id, generation int64) {
	w.t.Helper()
	id = w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', ?) RETURNING id`, ws, name)
	if editor != 0 {
		w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, id, editor)
	}
	return id, w.scalar(`SELECT generation FROM spaces WHERE id = ?`, id)
}

func (w *world) board(space int64, name string) int64 {
	w.t.Helper()
	return w.scalar(`INSERT INTO boards (space_id, kind, name) VALUES (?, 'team', ?) RETURNING id`, space, name)
}

func (w *world) apply(ws int64, pack string, locale string) int64 {
	w.t.Helper()
	return w.scalar(`INSERT INTO starter_pack_applications (workspace_id, pack_id, pack_version, locale, applied_by, state, started_at, finished_at)
		VALUES (?, ?, 1, ?, ?, 'finished', '2026-12-20T09:00:00.000Z', '2026-12-20T09:00:01.000Z') RETURNING id`, ws, pack, locale, w.ann)
}

func (w *world) record(ws, application int64, key string, kind Kind, object int64, generation any) {
	w.t.Helper()
	w.exec(`INSERT INTO starter_pack_items (workspace_id, pack_id, item_key, kind, object_id, object_generation, application_id, created_at)
		VALUES (?, 'team-basics', ?, ?, ?, ?, ?, '2026-12-20T09:00:01.000Z')`, ws, key, string(kind), object, generation, application)
}

func (w *world) preview(caller, ws int64, selected ...string) Plan {
	w.t.Helper()
	plan, err := w.svc.Preview(context.Background(), caller, ws, "team-basics", LocaleEN, selected)
	if err != nil {
		w.t.Fatal(err)
	}
	return plan
}

func (p Plan) item(t *testing.T, key string) Item {
	t.Helper()
	for _, it := range p.Items {
		if it.Key == key {
			return it
		}
	}
	t.Fatalf("no item %s in the plan", key)
	return Item{}
}

func wantState(t *testing.T, p Plan, key string, state State, reason Reason) {
	t.Helper()
	it := p.item(t, key)
	if it.State != state || it.Reason != reason {
		t.Errorf("%s: %s/%q, want %s/%q", key, it.State, it.Reason, state, reason)
	}
}

func wantCode(t *testing.T, err error, status int, code apierr.Code) {
	t.Helper()
	var e *apierr.Error
	if !errors.As(err, &e) || e.Status != status || e.Code != code {
		t.Fatalf("error = %v, want %d %s", err, status, code)
	}
}

func (w *world) tables() map[string]int64 {
	w.t.Helper()
	rows, err := w.db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		w.t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			w.t.Fatal(err)
		}
		names = append(names, n)
	}
	_ = rows.Close()
	counts := map[string]int64{}
	for _, n := range names {
		counts[n] = w.scalar(fmt.Sprintf(`SELECT count(*) FROM "%s"`, n))
	}
	return counts
}

func TestPreviewWritesNothing(t *testing.T) {
	w := newWorld(t)
	dir := t.TempDir()
	w.svc.docs = knowledge.New(dir, knowledge.Options{})
	space, gen := w.space(w.ws, "Team", w.ann)
	app := w.apply(w.ws, "team-basics", LocaleEN)
	w.record(w.ws, app, "team", KindSpace, space, gen)
	w.record(w.ws, app, "team:glossary", KindGlossary, space, gen)
	before := w.tables()
	files := listFiles(t, dir)
	plan := w.preview(w.ann, w.ws, "team-tasks", "app-daily-report", "meeting-notes")
	wantState(t, plan, "team-tasks", StateCreate, "")
	after := w.tables()
	for table, n := range before {
		if after[table] != n {
			t.Errorf("%s: %d rows before, %d after", table, n, after[table])
		}
	}
	if after["audit_events"] != 0 {
		t.Errorf("%d audit events", after["audit_events"])
	}
	if got := listFiles(t, dir); fmt.Sprint(got) != fmt.Sprint(files) {
		t.Errorf("files changed: %v then %v", files, got)
	}
}

func listFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPreviewReadsTheRoleInsideItsTransaction(t *testing.T) {
	w := newWorld(t)
	w.hooks.BeforeBegin(func() {
		w.exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, w.ws, w.ann)
	})
	_, err := w.svc.Preview(context.Background(), w.ann, w.ws, "team-basics", LocaleEN, nil)
	wantCode(t, err, http.StatusForbidden, apierr.CodeAdminOnly)
}

func TestPreviewReadsAnAccountDisabledAfterTheCallersCheck(t *testing.T) {
	w := newWorld(t)
	w.hooks.BeforeBegin(func() {
		w.exec(`UPDATE users SET disabled_at = '2026-12-20T10:00:00.000Z' WHERE id = ?`, w.ann)
	})
	_, err := w.svc.Preview(context.Background(), w.ann, w.ws, "team-basics", LocaleEN, nil)
	wantCode(t, err, http.StatusForbidden, apierr.CodeAdminOnly)
}

func TestPreviewIsAdminOnly(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, w.carl)
	disabled := w.scalar(`INSERT INTO users (email, name, password_hash, disabled_at) VALUES ('dee@example.com', 'Dee', 'x', '2026-12-01T00:00:00.000Z') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, disabled)
	w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.carl)
	stranger := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('eve@example.com', 'Eve', 'x') RETURNING id`)
	for name, caller := range map[string]int64{"a member": w.bob, "a removed admin": w.carl, "a disabled account": disabled, "an outsider": stranger} {
		_, err := w.svc.Preview(context.Background(), caller, w.ws, "team-basics", LocaleEN, nil)
		var e *apierr.Error
		if !errors.As(err, &e) || e.Code != apierr.CodeAdminOnly {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPreviewNeverCrossesWorkspaces(t *testing.T) {
	w := newWorld(t)
	space, gen := w.space(w.ws, "Team", w.ann)
	app := w.apply(w.ws, "team-basics", LocaleEN)
	w.record(w.ws, app, "team", KindSpace, space, gen)
	if got := w.preview(w.ann, w.ws).item(t, "team").State; got != StateApplied {
		t.Fatalf("in its own workspace: %s", got)
	}
	plan := w.preview(w.carl, w.other, "team")
	wantState(t, plan, "team", StateCreate, "")
	_, err := w.svc.Preview(context.Background(), w.carl, w.ws, "team-basics", LocaleEN, nil)
	wantCode(t, err, http.StatusForbidden, apierr.CodeAdminOnly)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.other, w.ann)
	if got := w.preview(w.ann, w.other).item(t, "team").State; got != StateNotSelected {
		t.Errorf("a ledger row of another workspace showed as %s", got)
	}
}

func TestPreviewStatesFollowTheLedger(t *testing.T) {
	w := newWorld(t)
	space, gen := w.space(w.ws, "Team", w.ann)
	board := w.board(space, "Team tasks")
	skill := w.scalar(`INSERT INTO skills (workspace_id, scope, name, title, description, body) VALUES (?, 'workspace', 'taskto-meeting-notes', 't', 'd', 'b') RETURNING id`, w.ws)
	appID := w.scalar(`INSERT INTO apps (space_id, name, definition) VALUES (?, 'Team tasks', '{}') RETURNING id`, space)
	w.docs.glossary[space] = true
	ledger := w.apply(w.ws, "team-basics", LocaleEN)
	w.record(w.ws, ledger, "team", KindSpace, space, gen)
	w.record(w.ws, ledger, "team-tasks", KindBoard, board, gen)
	w.record(w.ws, ledger, "team:glossary", KindGlossary, space, gen)
	w.record(w.ws, ledger, "meeting-notes", KindSkill, skill, nil)
	w.record(w.ws, ledger, "app-team-tasks", KindApp, appID, gen)
	all := []string{"team", "team-tasks", "team:glossary", "meeting-notes", "app-team-tasks"}
	plan := w.preview(w.ann, w.ws, all...)
	for _, k := range all {
		wantState(t, plan, k, StateApplied, "")
		if plan.item(t, k).Selected {
			t.Errorf("%s: an applied item is selected", k)
		}
	}
	w.docs.glossary[space] = false
	w.exec(`DELETE FROM apps WHERE id = ?`, appID)
	w.exec(`DELETE FROM skills WHERE id = ?`, skill)
	w.exec(`UPDATE boards SET archived_at = '2026-12-20T10:00:00.000Z' WHERE id = ?`, board)
	plan = w.preview(w.ann, w.ws, all...)
	for _, k := range []string{"team-tasks", "team:glossary", "meeting-notes", "app-team-tasks"} {
		wantState(t, plan, k, StateRemoved, "")
	}
	wantState(t, plan, "team", StateApplied, "")
	w.exec(`UPDATE spaces SET archived_at = '2026-12-20T10:00:00.000Z' WHERE id = ?`, space)
	wantState(t, w.preview(w.ann, w.ws, all...), "team", StateRemoved, "")
	w.exec(`DELETE FROM spaces WHERE id = ?`, space)
	plan = w.preview(w.ann, w.ws, all...)
	for _, k := range all {
		if got := plan.item(t, k).State; got != StateRemoved {
			t.Errorf("%s after the space is gone: %s", k, got)
		}
	}
}

func TestPreviewFlagsANameInUseAndDoesNotSelectIt(t *testing.T) {
	w := newWorld(t)
	space, gen := w.space(w.ws, "team", w.ann)
	w.exec(`INSERT INTO skills (workspace_id, scope, name, title, description, body) VALUES (?, 'workspace', 'taskto-weekly-update', 't', 'd', 'b')`, w.ws)
	plan := w.preview(w.ann, w.ws, "team", "team-tasks", "weekly-update", "meeting-notes")
	wantState(t, plan, "team", StateNameInUse, "")
	wantState(t, plan, "weekly-update", StateSkippedExists, "")
	wantState(t, plan, "meeting-notes", StateCreate, "")
	wantState(t, plan, "team-tasks", StateRefused, ReasonNeedsItem)
	for _, k := range []string{"team", "weekly-update"} {
		if plan.item(t, k).Selected {
			t.Errorf("%s is selected", k)
		}
	}
	if got := plan.item(t, "team-tasks").Missing; len(got) != 1 || got[0] != "team" {
		t.Errorf("missing = %v", got)
	}
	wantState(t, w.preview(w.ann, w.ws), "team", StateNameInUse, "")
	app := w.apply(w.ws, "team-basics", LocaleEN)
	w.record(w.ws, app, "team", KindSpace, space, gen)
	w.board(space, "TEAM TASKS")
	w.docs.glossary[space] = true
	plan = w.preview(w.ann, w.ws, "team-tasks", "team:glossary")
	wantState(t, plan, "team-tasks", StateNameInUse, "")
	wantState(t, plan, "team:glossary", StateSkippedExists, "")
}

func TestPreviewRefusesAnAppWhoseBoardNameIsInUse(t *testing.T) {
	w := newWorld(t)
	boarded := bundled(t, "team-basics")
	boarded.Spaces[0].Apps[0].Board = "team-tasks"
	w.svc.pack = func(string) (Pack, bool, error) { return boarded, true, nil }
	space, gen := w.space(w.ws, "Team", w.ann)
	app := w.apply(w.ws, "team-basics", LocaleEN)
	w.record(w.ws, app, "team", KindSpace, space, gen)
	w.board(space, "Team tasks")
	plan := w.preview(w.ann, w.ws, "team-tasks", "app-team-tasks")
	wantState(t, plan, "team-tasks", StateNameInUse, "")
	wantState(t, plan, "app-team-tasks", StateRefused, ReasonNeedsItem)
	if got := plan.item(t, "app-team-tasks").Missing; fmt.Sprint(got) != "[team-tasks]" {
		t.Errorf("missing = %v", got)
	}
}

func TestPreviewRefusesWhatTheAdminCannotWrite(t *testing.T) {
	w := newWorld(t)
	space, gen := w.space(w.ws, "Team", 0)
	app := w.apply(w.ws, "team-basics", LocaleEN)
	w.record(w.ws, app, "team", KindSpace, space, gen)
	plan := w.preview(w.ann, w.ws, "team-tasks", "team:glossary", "app-daily-report")
	for _, k := range []string{"team-tasks", "team:glossary", "app-daily-report"} {
		wantState(t, plan, k, StateRefused, ReasonNotWritable)
	}
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, space, w.ann)
	wantState(t, w.preview(w.ann, w.ws, "team-tasks"), "team-tasks", StateRefused, ReasonNotWritable)
	w.exec(`UPDATE space_members SET role = 'editor' WHERE space_id = ?`, space)
	wantState(t, w.preview(w.ann, w.ws, "team-tasks"), "team-tasks", StateCreate, "")
	w.exec(`UPDATE spaces SET archived_at = '2026-12-20T10:00:00.000Z' WHERE id = ?`, space)
	wantState(t, w.preview(w.ann, w.ws, "team-tasks"), "team-tasks", StateRefused, ReasonNeedsItem)
}

func TestPreviewDependenciesNeedTheirSpace(t *testing.T) {
	w := newWorld(t)
	boarded := bundled(t, "team-basics")
	boarded.Spaces[0].Apps[0].Board = "team-tasks"
	w.svc.pack = func(string) (Pack, bool, error) { return boarded, true, nil }
	plan := w.preview(w.ann, w.ws, "team-tasks", "team:glossary", "app-team-tasks", "app-daily-report")
	wantState(t, plan, "team-tasks", StateRefused, ReasonNeedsItem)
	wantState(t, plan, "team:glossary", StateRefused, ReasonNeedsItem)
	wantState(t, plan, "app-daily-report", StateRefused, ReasonNeedsItem)
	if got := plan.item(t, "app-team-tasks").Missing; fmt.Sprint(got) != "[team team-tasks]" {
		t.Errorf("an app's missing = %v", got)
	}
	plan = w.preview(w.ann, w.ws, "team", "team-tasks", "team:glossary", "app-team-tasks", "app-daily-report")
	for _, k := range []string{"team", "team-tasks", "team:glossary", "app-team-tasks", "app-daily-report"} {
		wantState(t, plan, k, StateCreate, "")
	}
	plan = w.preview(w.ann, w.ws, "team", "app-team-tasks")
	wantState(t, plan, "app-team-tasks", StateRefused, ReasonNeedsItem)
	if got := plan.item(t, "app-team-tasks").Missing; fmt.Sprint(got) != "[team-tasks]" {
		t.Errorf("an app's missing board = %v", got)
	}
}

func TestPreviewRefusesAWorkspaceThatIsClosing(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
		SELECT id, created_at, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z' FROM workspaces WHERE id = ?`, w.ws)
	plan := w.preview(w.ann, w.ws, "team")
	if len(plan.Items) == 0 {
		t.Fatal("no items")
	}
	for _, it := range plan.Items {
		wantState(t, plan, it.Key, StateRefused, ReasonWorkspaceClosing)
	}
	wantState(t, w.preview(w.carl, w.other, "team"), "team", StateCreate, "")
}

func TestPreviewRefusesWhatDoesNotFit(t *testing.T) {
	w := newWorld(t)
	for i := range skills.MaxPerOwner - 1 {
		w.exec(`INSERT INTO skills (workspace_id, scope, name, title, description, body) VALUES (?, 'workspace', ?, 't', 'd', 'b')`, w.ws, fmt.Sprintf("skill-%03d", i))
	}
	plan := w.preview(w.ann, w.ws, "meeting-notes", "weekly-update")
	wantState(t, plan, "meeting-notes", StateCreate, "")
	wantState(t, plan, "weekly-update", StateRefused, ReasonLimit)
	w.svc.quota = fakeQuota{over: true}
	plan = w.preview(w.ann, w.ws, "team", "team:glossary")
	wantState(t, plan, "team", StateCreate, "")
	wantState(t, plan, "team:glossary", StateRefused, ReasonQuota)
	w.svc.quota = fakeQuota{}
	wantState(t, w.preview(w.ann, w.ws, "team", "team:glossary"), "team:glossary", StateCreate, "")
}

func TestPreviewShowsTheTextInTheChosenLanguageAndNothingIsSelectedByDefault(t *testing.T) {
	w := newWorld(t)
	plan, err := w.svc.Preview(context.Background(), w.ann, w.ws, "team-basics", LocalePTBR, nil)
	if err != nil {
		t.Fatal(err)
	}
	pack := bundled(t, "team-basics")
	if want, _ := pack.Spaces[0].Name.In(LocalePTBR); plan.item(t, "team").Name != want {
		t.Errorf("space name = %q", plan.item(t, "team").Name)
	}
	if want, _ := pack.Skills[0].Body.In(LocalePTBR); plan.item(t, "meeting-notes").Body != want {
		t.Error("skill body is not the pt-BR text")
	}
	if want, _ := pack.Spaces[0].Glossary.In(LocalePTBR); plan.item(t, "team:glossary").Body != want {
		t.Error("glossary is not the pt-BR text")
	}
	for _, it := range plan.Items {
		if it.Selected || it.State != StateNotSelected {
			t.Errorf("%s: %s, selected %v", it.Key, it.State, it.Selected)
		}
	}
}

func TestPreviewRefusesWhatIsNotAPackALocaleOrAnItem(t *testing.T) {
	w := newWorld(t)
	_, err := w.svc.Preview(context.Background(), w.ann, w.ws, "nothing", LocaleEN, nil)
	wantCode(t, err, http.StatusNotFound, apierr.CodeStarterPackNotFound)
	_, err = w.svc.Preview(context.Background(), w.ann, w.ws, "team-basics", "fr", nil)
	wantCode(t, err, http.StatusBadRequest, apierr.CodeStarterPackLocale)
	_, err = w.svc.Preview(context.Background(), w.ann, w.ws, "team-basics", LocaleEN, []string{"nothing"})
	wantCode(t, err, http.StatusBadRequest, apierr.CodeStarterPackItem)
}

func TestAnAppWhoseTemplateIsNotBundledIsRefused(t *testing.T) {
	pack := bundled(t, "team-basics")
	items := pack.items(LocaleEN, nil)
	for _, it := range items {
		if it.Kind == KindApp && (it.State != StateRefused || it.Reason != ReasonTemplateMissing) {
			t.Errorf("%s: %s/%s", it.Key, it.State, it.Reason)
		}
	}
}

func TestTheLedgerRefusesWhatItMustNotHold(t *testing.T) {
	w := newWorld(t)
	space, gen := w.space(w.ws, "Team", w.ann)
	app := w.apply(w.ws, "team-basics", LocaleEN)
	w.record(w.ws, app, "team", KindSpace, space, gen)
	for name, q := range map[string]string{
		"a second row for the same item":             `INSERT INTO starter_pack_items (workspace_id, pack_id, item_key, kind, object_id, object_generation, application_id, created_at) VALUES (%d, 'team-basics', 'team', 'space', 9, 1, %d, '2026-12-20T09:00:01.000Z')`,
		"an item of another workspace's application": `INSERT INTO starter_pack_items (workspace_id, pack_id, item_key, kind, object_id, object_generation, application_id, created_at) VALUES (%d, 'team-basics', 'other', 'space', 9, 1, %d, '2026-12-20T09:00:01.000Z')`,
		"a skill with a generation":                  `INSERT INTO starter_pack_items (workspace_id, pack_id, item_key, kind, object_id, object_generation, application_id, created_at) VALUES (%d, 'team-basics', 'meeting-notes', 'skill', 9, 1, %d, '2026-12-20T09:00:01.000Z')`,
	} {
		ws := w.ws
		if name == "an item of another workspace's application" {
			ws = w.other
		}
		if _, err := w.db.Exec(fmt.Sprintf(q, ws, app)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := w.db.Exec(`INSERT OR REPLACE INTO starter_pack_items (workspace_id, pack_id, item_key, kind, object_id, object_generation, application_id, created_at)
		VALUES (?, 'team-basics', 'team', 'space', 9, 1, ?, '2026-12-20T09:00:01.000Z')`, w.ws, app); err == nil {
		t.Error("a ledger row was replaced by INSERT OR REPLACE")
	}
	if got := w.scalar(`SELECT object_id FROM starter_pack_items WHERE item_key = 'team'`); got != space {
		t.Errorf("the replaced row now names object %d", got)
	}
	if _, err := w.db.Exec(`INSERT OR REPLACE INTO starter_pack_applications (id, workspace_id, pack_id, pack_version, locale, applied_by, state, started_at, spaces)
		VALUES (?, ?, 'team-basics', 1, 'pt-BR', ?, 'running', '2026-12-21T09:00:00.000Z', 0)`, app, w.ws, w.ann); err == nil {
		t.Error("a finished application was replaced by INSERT OR REPLACE")
	}
	finished := w.apply(w.ws, "team-basics", LocaleEN)
	if _, err := w.db.Exec(`INSERT OR REPLACE INTO starter_pack_applications (id, workspace_id, pack_id, pack_version, locale, applied_by, state, started_at, finished_at)
		VALUES (?, ?, 'team-basics', 1, 'en', ?, 'finished', '2026-12-21T09:00:00.000Z', '2026-12-21T09:00:01.000Z')`, finished, w.ws, w.ann); err == nil {
		t.Error("a finished application with no items was replaced by INSERT OR REPLACE")
	}
	if got := w.scalar(`SELECT count(*) FROM starter_pack_applications WHERE id = ? AND started_at = '2026-12-20T09:00:00.000Z'`, finished); got != 1 {
		t.Error("the finished application was rewritten")
	}
	if _, err := w.db.Exec(`DELETE FROM starter_pack_items`); err == nil {
		t.Error("a ledger row was deleted while its workspace exists")
	}
	if _, err := w.db.Exec(`UPDATE starter_pack_items SET object_id = 5`); err == nil {
		t.Error("a ledger row was changed")
	}
	if _, err := w.db.Exec(`UPDATE starter_pack_applications SET locale = 'pt-BR'`); err == nil {
		t.Error("a finished application was changed")
	}
	dan := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('dan@example.com', 'Dan', 'x') RETURNING id`)
	w.exec(`INSERT INTO starter_pack_applications (workspace_id, pack_id, pack_version, locale, applied_by, state, started_at)
		VALUES (?, 'team-basics', 2, 'en', ?, 'running', '2026-12-20T09:00:00.000Z')`, w.ws, dan)
	w.exec(`DELETE FROM users WHERE id = ?`, dan)
	if got := w.scalar(`SELECT count(*) FROM starter_pack_applications WHERE applied_by IS NULL`); got != 1 {
		t.Errorf("%d applications lost their admin", got)
	}
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.ws)
	if got := w.scalar(`SELECT count(*) FROM starter_pack_items`); got != 0 {
		t.Errorf("%d ledger rows outlived their workspace", got)
	}
}

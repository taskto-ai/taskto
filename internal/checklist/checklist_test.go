package checklist

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/providers"
)

type world struct {
	t     *testing.T
	db    *sql.DB
	ws    int64
	ann   int64
	ready map[int64]providers.Reach
	fails bool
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
	w := &world{t: t, db: d, ready: map[int64]providers.Reach{}}
	w.ann = w.user("ann@example.com")
	w.ws = w.workspace("One", w.ann)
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

func (w *world) user(email string) int64 {
	return w.scalar(`INSERT INTO users (email, name, password_hash) VALUES (?, 'N', 'x') RETURNING id`, email)
}

func (w *world) workspace(name string, admin int64) int64 {
	id := w.scalar(`INSERT INTO workspaces (name) VALUES (?) RETURNING id`, name)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, id, admin)
	return id
}

func (w *world) sharedSpace(ws int64) int64 {
	return w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Team') RETURNING id`, ws)
}

func (w *world) app(space int64) int64 {
	return w.scalar(`INSERT INTO apps (space_id, name, definition) VALUES (?, 'A', '{}') RETURNING id`, space)
}

func (w *world) provider(ws int64) {
	w.exec(`INSERT INTO provider_accounts (workspace_id, name, display_name, kind, base_url, models)
		VALUES (?, 'p', 'P', 'openai-compatible', 'https://models.example.com/v1', '[]')`, ws)
	w.ready[ws] = providers.ReachConnected
}

func (w *world) service(opts Options) *Service {
	opts.Models = func(_ context.Context, ws, _ int64) (providers.Reach, error) {
		if w.fails {
			return providers.ReachConnected, errors.New("readiness unavailable")
		}
		return w.ready[ws], nil
	}
	return New(w.db, opts)
}

func (w *world) application(ws int64, state string) int64 {
	if state == "finished" {
		return w.scalar(`INSERT INTO starter_pack_applications (workspace_id, pack_id, pack_version, locale, applied_by, state, started_at, finished_at)
			VALUES (?, 'team-basics', 1, 'en', ?, 'finished', '2026-12-01T00:00:00.000Z', '2026-12-01T00:00:01.000Z') RETURNING id`, ws, w.ann)
	}
	return w.scalar(`INSERT INTO starter_pack_applications (workspace_id, pack_id, pack_version, locale, applied_by, state, started_at)
		VALUES (?, 'team-basics', 1, 'en', ?, 'running', '2026-12-01T00:00:00.000Z') RETURNING id`, ws, w.ann)
}

func (w *world) model() { w.ready[w.ws] = providers.ReachConnected }

func (w *world) view(svc *Service, ws, user int64) map[Item]State {
	w.t.Helper()
	v, err := svc.View(context.Background(), ws, user)
	if err != nil {
		w.t.Fatal(err)
	}
	if len(v.Items) != len(Items) {
		w.t.Fatalf("items = %v", v.Items)
	}
	out := map[Item]State{}
	for i, e := range v.Items {
		if e.ID != Items[i] {
			w.t.Fatalf("items out of order: %v", v.Items)
		}
		out[e.ID] = e.State
	}
	return out
}

func TestANewTeamWorkspaceHasEveryStepToDo(t *testing.T) {
	w := newWorld(t)
	svc := w.service(Options{})
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.user("b@example.com"))
	v, err := svc.View(context.Background(), w.ws, w.ann)
	if err != nil {
		t.Fatal(err)
	}
	if v.Dismissed || v.Complete {
		t.Fatalf("a new workspace: %+v", v)
	}
	for _, e := range v.Items {
		if want := map[bool]State{true: Done, false: Todo}[e.ID == Invite]; e.State != want {
			t.Fatalf("%s = %s", e.ID, e.State)
		}
		if e.Optional != (e.ID == Pack || e.ID == Email || e.ID == Backups) {
			t.Fatalf("%s optional = %v", e.ID, e.Optional)
		}
	}
}

func TestStepsAreDoneByWhatExists(t *testing.T) {
	w := newWorld(t)
	svc := w.service(Options{})
	ctx := context.Background()

	w.exec(`INSERT INTO invites (workspace_id, token_hash, email, role, expires_at) VALUES (?, 'h', 'b@example.com', 'member', '2999-01-01T00:00:00.000Z')`, w.ws)
	if got := w.view(svc, w.ws, w.ann)[Invite]; got != Done {
		t.Fatalf("a pending invite: %s", got)
	}
	w.exec(`DELETE FROM invites`)
	if got := w.view(svc, w.ws, w.ann)[Invite]; got != Todo {
		t.Fatalf("no invite: %s", got)
	}
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.user("b@example.com"))
	if got := w.view(svc, w.ws, w.ann)[Invite]; got != Done {
		t.Fatalf("a second member: %s", got)
	}

	w.provider(w.ws)
	if got := w.view(svc, w.ws, w.ann)[Provider]; got != Done {
		t.Fatalf("provider: %s", got)
	}
	w.ready[w.ws] = providers.ReachNone
	if got := w.view(svc, w.ws, w.ann)[Provider]; got != Todo {
		t.Fatalf("a provider that can't run a model is to do again: %s", got)
	}

	space := w.sharedSpace(w.ws)
	if got := w.view(svc, w.ws, w.ann)[Space]; got != Done {
		t.Fatalf("space: %s", got)
	}
	w.exec(`UPDATE spaces SET archived_at = '2026-01-01T00:00:00Z' WHERE id = ?`, space)
	if got := w.view(svc, w.ws, w.ann)[Space]; got != Todo {
		t.Fatalf("an archived space doesn't count: %s", got)
	}
	w.exec(`UPDATE spaces SET archived_at = NULL WHERE id = ?`, space)

	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, space, w.ann)
	app := w.app(space)
	if got := w.view(svc, w.ws, w.ann)[App]; got != Done {
		t.Fatalf("app: %s", got)
	}
	w.exec(`UPDATE apps SET archived_at = '2026-01-01T00:00:00Z' WHERE id = ?`, app)
	if got := w.view(svc, w.ws, w.ann)[App]; got != Todo {
		t.Fatalf("an archived app doesn't count: %s", got)
	}

	v, err := svc.View(ctx, w.ws, w.ann)
	if err != nil {
		t.Fatal(err)
	}
	if v.Complete {
		t.Fatalf("the app step is open: %+v", v)
	}
}

func TestOnlyAWorkspacesOwnDataCounts(t *testing.T) {
	w := newWorld(t)
	svc := w.service(Options{})
	other := w.workspace("Other", w.user("o@example.com"))
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, other, w.user("p@example.com"))
	w.provider(other)
	w.app(w.sharedSpace(other))
	for item, got := range w.view(svc, w.ws, w.ann) {
		if got != Todo {
			t.Fatalf("%s is %s from another workspace's data", item, got)
		}
	}
}

func TestAnotherPersonsPrivateAppDoesNotCount(t *testing.T) {
	w := newWorld(t)
	svc := w.service(Options{})
	bob := w.user("bob@example.com")
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, bob)
	private := func(user int64) int64 {
		return w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, w.ws, user)
	}
	w.app(private(bob))
	if got := w.view(svc, w.ws, w.ann)[App]; got != Todo {
		t.Fatalf("a member's private app is theirs alone: %s", got)
	}
	w.app(private(w.ann))
	if got := w.view(svc, w.ws, w.ann)[App]; got != Done {
		t.Fatalf("the admin's own app: %s", got)
	}
}

func TestASharedSpaceTheAdminIsNotInDoesNotCount(t *testing.T) {
	w := newWorld(t)
	svc := w.service(Options{})
	space := w.sharedSpace(w.ws)
	w.app(space)
	if got := w.view(svc, w.ws, w.ann)[App]; got != Todo {
		t.Fatalf("an app in a shared space the admin can't read: %s", got)
	}
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, space, w.ann)
	if got := w.view(svc, w.ws, w.ann)[App]; got != Done {
		t.Fatalf("an app in a shared space the admin is in: %s", got)
	}
}

func TestOnlyAnOpenOrAcceptedInviteCounts(t *testing.T) {
	w := newWorld(t)
	svc := w.service(Options{})
	w.exec(`INSERT INTO invites (workspace_id, token_hash, email, role, expires_at) VALUES (?, 'h', 'b@example.com', 'member', '2000-01-01T00:00:00.000Z')`, w.ws)
	if got := w.view(svc, w.ws, w.ann)[Invite]; got != Todo {
		t.Fatalf("an expired unused invite: %s", got)
	}
	w.exec(`UPDATE invites SET accepted_at = '1999-12-31T00:00:00.000Z'`)
	if got := w.view(svc, w.ws, w.ann)[Invite]; got != Done {
		t.Fatalf("an accepted invite: %s", got)
	}
}

func TestServerStepsFollowTheServer(t *testing.T) {
	w := newWorld(t)
	email, backups := false, false
	svc := w.service(Options{
		Email:   func() bool { return email },
		Backups: func() (bool, error) { return backups, nil },
	})
	if got := w.view(svc, w.ws, w.ann); got[Email] != Todo || got[Backups] != Todo {
		t.Fatalf("%v", got)
	}
	email, backups = true, true
	if got := w.view(svc, w.ws, w.ann); got[Email] != Done || got[Backups] != Done {
		t.Fatalf("%v", got)
	}
	failing := w.service(Options{Backups: func() (bool, error) { return true, errors.New("unreadable") }})
	if got := w.view(failing, w.ws, w.ann)[Backups]; got != Todo {
		t.Fatalf("unreadable status: %s", got)
	}
}

func TestSkippingAndCompleting(t *testing.T) {
	w := newWorld(t)
	svc := w.service(Options{})
	ctx := context.Background()
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.user("b@example.com"))
	for _, item := range []Item{Invite, Provider, Space} {
		if err := svc.Skip(ctx, w.ws, w.ann, item, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.Skip(ctx, w.ws, w.ann, Invite, true); err != nil {
		t.Fatal(err)
	}
	v, _ := svc.View(ctx, w.ws, w.ann)
	if v.Complete || v.Items[0].State != Done || v.Items[1].State != Skipped {
		t.Fatalf("one required step is open: %+v", v)
	}
	if err := svc.Skip(ctx, w.ws, w.ann, App, true); err != nil {
		t.Fatal(err)
	}
	v, _ = svc.View(ctx, w.ws, w.ann)
	if !v.Complete {
		t.Fatalf("every required step is handled, the optional ones don't hold it open: %+v", v)
	}
	w.provider(w.ws)
	if got := w.view(svc, w.ws, w.ann)[Provider]; got != Done {
		t.Fatalf("done beats skipped: %s", got)
	}
	if err := svc.Skip(ctx, w.ws, w.ann, Space, false); err != nil {
		t.Fatal(err)
	}
	if v, _ = svc.View(ctx, w.ws, w.ann); v.Complete || v.Items[2].State != Todo {
		t.Fatalf("a skip taken back: %+v", v)
	}
}

func TestDismissing(t *testing.T) {
	w := newWorld(t)
	svc := w.service(Options{})
	ctx := context.Background()
	other := w.workspace("Other", w.ann)
	if err := svc.Dismiss(ctx, w.ws, w.ann, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.Dismiss(ctx, w.ws, w.ann, true); err != nil {
		t.Fatalf("dismissing twice: %v", err)
	}
	if v, _ := svc.View(ctx, w.ws, w.ann); !v.Dismissed {
		t.Fatal("not dismissed")
	}
	if v, _ := svc.View(ctx, other, w.ann); v.Dismissed {
		t.Fatal("dismissing one workspace's checklist dismissed another's")
	}
	if err := svc.Dismiss(ctx, w.ws, w.ann, false); err != nil {
		t.Fatal(err)
	}
	if v, _ := svc.View(ctx, w.ws, w.ann); v.Dismissed {
		t.Fatal("still dismissed")
	}
	if err := svc.Dismiss(ctx, w.ws, w.ann, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.Skip(ctx, w.ws, w.ann, Invite, true); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.ws)
	if n := w.scalar(`SELECT (SELECT COUNT(*) FROM setup_checklist_dismissed) + (SELECT COUNT(*) FROM setup_checklist_skipped)`); n != 0 {
		t.Fatalf("%d marks left of a deleted workspace", n)
	}
}

func TestParse(t *testing.T) {
	for _, i := range Items {
		if got, err := Parse(string(i)); err != nil || got != i {
			t.Fatalf("%s: %v %v", i, got, err)
		}
	}
	for _, bad := range []string{"", "Invite", "../invite", "backup"} {
		if _, err := Parse(bad); !errors.Is(err, ErrUnknownItem) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestSkipsAndDismissalSurviveANewService(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	first := w.service(Options{})
	for _, item := range Items {
		if err := first.Skip(ctx, w.ws, w.ann, item, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := first.Dismiss(ctx, w.ws, w.ann, true); err != nil {
		t.Fatal(err)
	}
	reopened := w.service(Options{})
	v, err := reopened.View(ctx, w.ws, w.ann)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Dismissed || !v.Complete {
		t.Fatalf("a dismissed and fully skipped checklist: %+v", v)
	}
	for _, e := range v.Items {
		if e.State != Skipped {
			t.Fatalf("%s = %s", e.ID, e.State)
		}
	}
}

func TestEverySkipIsPerStepAndPerWorkspace(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	svc := w.service(Options{})
	other := w.workspace("Other", w.ann)
	for _, item := range Items {
		if err := svc.Skip(ctx, w.ws, w.ann, item, true); err != nil {
			t.Fatal(err)
		}
		got := w.view(svc, w.ws, w.ann)
		for _, step := range Items {
			want := Todo
			if slices.Index(Items, step) <= slices.Index(Items, item) {
				want = Skipped
			}
			if got[step] != want {
				t.Fatalf("after skipping %s: %s = %s, want %s", item, step, got[step], want)
			}
		}
	}
	for item, got := range w.view(svc, other, w.ann) {
		if got != Todo {
			t.Fatalf("%s leaked into another workspace: %s", item, got)
		}
	}
}

func TestATeamWorkspaceKeepsEveryStepRequired(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	svc := w.service(Options{})
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.user("b@example.com"))
	w.model()
	v, err := svc.View(ctx, w.ws, w.ann)
	if err != nil {
		t.Fatal(err)
	}
	if v.Complete {
		t.Fatalf("the space and app steps are open in a team: %+v", v)
	}
	for _, e := range v.Items {
		if e.Optional != (e.ID == Pack || e.ID == Email || e.ID == Backups) {
			t.Fatalf("%s optional = %v in a team workspace", e.ID, e.Optional)
		}
	}
	space := w.sharedSpace(w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, space, w.ann)
	w.app(space)
	if v, _ = svc.View(ctx, w.ws, w.ann); !v.Complete {
		t.Fatalf("every step is done: %+v", v)
	}
}

func TestOptionalStepsNeverHoldTheChecklistOpen(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	svc := w.service(Options{Email: func() bool { return false }, Backups: func() (bool, error) { return false, nil }})
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.user("b@example.com"))
	w.model()
	space := w.sharedSpace(w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, space, w.ann)
	w.app(space)
	v, err := svc.View(ctx, w.ws, w.ann)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Complete {
		t.Fatalf("email and backups are optional: %+v", v)
	}
	if got := w.view(svc, w.ws, w.ann); got[Email] != Todo || got[Backups] != Todo {
		t.Fatalf("they stay listed: %v", got)
	}
}

func TestAConfiguredProviderThatCannotRunAModelIsNotDone(t *testing.T) {
	w := newWorld(t)
	svc := w.service(Options{})
	w.exec(`INSERT INTO provider_accounts (workspace_id, name, display_name, kind, base_url, models)
		VALUES (?, 'p', 'P', 'openai-compatible', 'https://models.example.com/v1', '[]')`, w.ws)
	if got := w.view(svc, w.ws, w.ann)[Provider]; got != Todo {
		t.Fatalf("a provider row alone: %s", got)
	}
	w.model()
	if got := w.view(svc, w.ws, w.ann)[Provider]; got != Done {
		t.Fatalf("a runnable model: %s", got)
	}
	w.fails = true
	if got := w.view(svc, w.ws, w.ann)[Provider]; got != Todo {
		t.Fatalf("a readiness failure is not a ready model: %s", got)
	}
	if got := w.view(New(w.db, Options{}), w.ws, w.ann)[Provider]; got != Todo {
		t.Fatalf("no readiness to ask: %s", got)
	}
}

func TestASoloAdminWithARunnableModelCompletesWithoutTeamSteps(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	svc := w.service(Options{})
	v, err := svc.View(ctx, w.ws, w.ann)
	if err != nil {
		t.Fatal(err)
	}
	if v.Complete {
		t.Fatalf("no model yet: %+v", v)
	}
	for _, e := range v.Items {
		if want := e.ID == Provider; (e.State == Todo && !e.Optional) != want {
			t.Fatalf("%s: state %s optional %v", e.ID, e.State, e.Optional)
		}
	}
	w.model()
	v, err = svc.View(ctx, w.ws, w.ann)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Complete {
		t.Fatalf("a solo admin with a model: %+v", v)
	}
	for _, e := range v.Items {
		if e.ID == Provider {
			continue
		}
		wantOptional := true
		if e.Optional != wantOptional || e.State != Todo {
			t.Fatalf("%s stays listed as optional: %+v", e.ID, e)
		}
	}
	if err := svc.Skip(ctx, w.ws, w.ann, Invite, true); err != nil {
		t.Fatal(err)
	}
	if got := w.view(svc, w.ws, w.ann); got[Invite] != Skipped || got[Space] != Todo {
		t.Fatalf("team steps stay actionable: %v", got)
	}
}

func TestATeamStepIsRequiredAgainWhenASecondMemberJoins(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	svc := w.service(Options{})
	w.model()
	if v, _ := svc.View(ctx, w.ws, w.ann); !v.Complete {
		t.Fatalf("solo: %+v", v)
	}
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.user("b@example.com"))
	v, _ := svc.View(ctx, w.ws, w.ann)
	if v.Complete {
		t.Fatalf("a team needs its space and app: %+v", v)
	}
	open := map[Item]bool{}
	for _, e := range v.Items {
		if e.State == Todo && !e.Optional {
			open[e.ID] = true
		}
	}
	if !open[Space] || !open[App] || open[Invite] {
		t.Fatalf("open required steps: %v", open)
	}
}

func TestASoloWorkspacesEarlierSkipsAndDismissalAreKept(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	svc := w.service(Options{})
	for _, item := range []Item{Invite, Provider} {
		if err := svc.Skip(ctx, w.ws, w.ann, item, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.Dismiss(ctx, w.ws, w.ann, true); err != nil {
		t.Fatal(err)
	}
	v, err := w.service(Options{}).View(ctx, w.ws, w.ann)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Dismissed || !v.Complete {
		t.Fatalf("%+v", v)
	}
	if got := w.view(svc, w.ws, w.ann); got[Invite] != Skipped || got[Provider] != Skipped || got[Space] != Todo {
		t.Fatalf("%v", got)
	}
}

func TestChecklistPackStepIsDerivedFromTheLedger(t *testing.T) {
	w := newWorld(t)
	svc := w.service(Options{})
	if got := w.view(svc, w.ws, w.ann)[Pack]; got != Todo {
		t.Fatalf("before any apply: %s", got)
	}
	id := w.application(w.ws, "running")
	if got := w.view(svc, w.ws, w.ann)[Pack]; got != Todo {
		t.Fatalf("an apply that is still running is not done: %s", got)
	}
	w.exec(`UPDATE starter_pack_applications SET state = 'finished', finished_at = '2026-12-01T00:00:01.000Z' WHERE id = ?`, id)
	if got := w.view(svc, w.ws, w.ann)[Pack]; got != Done {
		t.Fatalf("after a finished apply: %s", got)
	}
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.ws)
	if n := w.scalar(`SELECT COUNT(*) FROM starter_pack_applications`); n != 0 {
		t.Fatalf("the ledger outlived its workspace: %d", n)
	}
	again := w.workspace("Again", w.ann)
	if got := w.view(svc, again, w.ann)[Pack]; got != Todo {
		t.Fatalf("a workspace with an empty ledger: %s", got)
	}
}

func TestChecklistPackStepIgnoresAnotherWorkspacesLedger(t *testing.T) {
	w := newWorld(t)
	svc := w.service(Options{})
	other := w.workspace("Other", w.user("o@example.com"))
	w.application(other, "finished")
	if got := w.view(svc, w.ws, w.ann)[Pack]; got != Todo {
		t.Fatalf("another workspace's finished apply made this one %s", got)
	}
	if got := w.view(svc, other, w.ann)[Pack]; got != Done {
		t.Fatalf("the workspace that applied: %s", got)
	}
}

func TestChecklistPackStepIsOptionalAndNeverBlocksComplete(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	svc := w.service(Options{})
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.user("b@example.com"))
	w.model()
	space := w.sharedSpace(w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, space, w.ann)
	w.app(space)
	v, err := svc.View(ctx, w.ws, w.ann)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Complete {
		t.Fatalf("a pack that was never applied holds the checklist open: %+v", v)
	}
	for _, e := range v.Items {
		if e.ID == Pack && (e.State != Todo || !e.Optional) {
			t.Fatalf("the pack step: %+v", e)
		}
	}
	solo := newWorld(t)
	sv, err := solo.service(Options{}).View(ctx, solo.ws, solo.ann)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range sv.Items {
		if e.ID == Pack && !e.Optional {
			t.Fatalf("the pack step is required in a solo workspace: %+v", e)
		}
	}
}

func TestChecklistPackStepCanBeSkippedAndDoneBeatsSkipped(t *testing.T) {
	w := newWorld(t)
	svc := w.service(Options{})
	ctx := context.Background()
	if err := svc.Skip(ctx, w.ws, w.ann, Pack, true); err != nil {
		t.Fatal(err)
	}
	if got := w.view(svc, w.ws, w.ann)[Pack]; got != Skipped {
		t.Fatalf("skipped: %s", got)
	}
	w.application(w.ws, "finished")
	if got := w.view(svc, w.ws, w.ann)[Pack]; got != Done {
		t.Fatalf("done beats skipped: %s", got)
	}
	if item, err := Parse("starter_pack"); err != nil || item != Pack {
		t.Fatalf("parse: %v %v", item, err)
	}
}

func TestTheFreeModelsAreSaidAndLeaveTheServiceStepOpen(t *testing.T) {
	w := newWorld(t)
	svc := w.service(Options{})
	read := func(ws int64) View {
		t.Helper()
		v, err := svc.View(t.Context(), ws, w.ann)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct {
		reach providers.Reach
		state State
		free  bool
	}{
		{providers.ReachNone, Todo, false},
		{providers.ReachFreeModels, Todo, true},
		{providers.ReachConnected, Done, false},
	} {
		w.ready[w.ws] = c.reach
		v := read(w.ws)
		if got := stateOf(v, Provider); got != c.state || v.FreeModels != c.free || (got == Todo && v.Complete) {
			t.Fatalf("%s: step %s, free_models %v, complete %v", c.reach, got, v.FreeModels, v.Complete)
		}
	}
	w.ready[w.ws] = providers.ReachFreeModels
	w.fails = true
	if v := read(w.ws); v.FreeModels || stateOf(v, Provider) != Todo {
		t.Fatalf("models that can't be read: %+v", v)
	}
}

func stateOf(v View, item Item) State {
	for _, e := range v.Items {
		if e.ID == item {
			return e.State
		}
	}
	return ""
}

func TestTheStepsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	v, err := w.service(Options{}).View(t.Context(), w.ws, w.ann)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, v)
}

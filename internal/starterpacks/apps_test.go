package starterpacks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/boards"
)

var (
	teamApp     = "app-team-tasks"
	withApps    = []string{"team", "app-team-tasks", "app-daily-report", "app-equipment-checkout"}
	appsOnly    = []string{"app-team-tasks", "app-daily-report", "app-equipment-checkout"}
	noRecordsIn = []string{"app_releases", "app_rows", "app_attachments", "app_integration_approvals", "app_data_source_approvals", "app_effects", "app_schedules", "app_operations"}
)

func (w *world) withApps() *apps.Service {
	w.t.Helper()
	s := apps.New(w.db, w.svc.access)
	w.svc.WithApps(s)
	return s
}

func (w *world) apps() int64 {
	return w.scalar(`SELECT count(*) FROM apps`)
}

func (w *world) appRows() int64 {
	return w.scalar(`SELECT count(*) FROM starter_pack_items WHERE kind = 'app'`)
}

func (w *world) spaceID() int64 {
	return w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, w.ws)
}

func packWith(t *testing.T, template string, version int, board string) Pack {
	t.Helper()
	p := bundled(t, "team-basics")
	sp := p.Spaces[0]
	sp.Glossary = nil
	sp.Apps = []App{{Key: "app-one", Template: template, TemplateVersion: version, Board: board}}
	p.Spaces = []Space{sp}
	p.Skills = nil
	return p
}

func TestPackAppsAreDraftsWithNoApprovalOrBinding(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	before := w.tables()
	r := w.mustRun(w.ann, w.ws, withApps...)
	if r.Created != 4 || r.state(t, teamApp).State != StateCreated {
		t.Fatalf("result = %+v", r)
	}
	if n := w.apps(); n != 3 {
		t.Fatalf("%d apps", n)
	}
	if n := w.scalar(`SELECT count(*) FROM apps WHERE live_release IS NOT NULL`); n != 0 {
		t.Errorf("%d published apps", n)
	}
	after := w.tables()
	for _, table := range noRecordsIn {
		if after[table] != before[table] {
			t.Errorf("%s: %d rows before, %d after", table, before[table], after[table])
		}
	}
	if n := w.scalar(`SELECT count(*) FROM apps WHERE origin NOT LIKE 'template:%'`); n != 0 {
		t.Errorf("%d apps without a template origin", n)
	}
}

func TestAppApplyIsIdempotent(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.mustRun(w.ann, w.ws, withApps...)
	before := w.tables()
	second := w.mustRun(w.ann, w.ws, withApps...)
	if second.Created != 0 || second.state(t, teamApp).State != StateApplied {
		t.Fatalf("second apply = %+v", second)
	}
	w.same(before)

	w.exec(`UPDATE apps SET name = 'Renamed' WHERE name = 'Team tasks'`)
	w.exec(`UPDATE apps SET archived_at = '2026-12-20T10:00:00.000Z' WHERE name = 'Daily report'`)
	before = w.tables()
	third := w.mustRun(w.ann, w.ws, withApps...)
	if third.Created != 0 || third.state(t, teamApp).State != StateApplied || third.state(t, "app-daily-report").State != StateRemoved {
		t.Fatalf("third apply = %+v", third)
	}
	w.same(before)
	if n := len(w.auditRows("starter_pack_applied")); n != 1 {
		t.Errorf("%d events", n)
	}
}

func TestAppAndLedgerRowCommitTogether(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	boom := errors.New("crash between the app and its ledger row")
	w.svc.afterObject = func(it Item) error {
		if it.Key == teamApp {
			return boom
		}
		return nil
	}
	r := w.mustRun(w.ann, w.ws, withApps...)
	got := r.state(t, teamApp)
	if got.State != StateRefused || got.Reason != ReasonWriteFailed {
		t.Fatalf("app = %+v", got)
	}
	if n := w.scalar(`SELECT count(*) FROM apps WHERE name = 'Team tasks'`); n != 0 {
		t.Errorf("%d apps whose ledger row failed", n)
	}
	if n := w.scalar(`SELECT count(*) FROM starter_pack_items WHERE item_key = ?`, teamApp); n != 0 {
		t.Errorf("%d ledger rows of an app that was not made", n)
	}
	if w.running() != 0 {
		t.Error("an application is still running")
	}
	w.svc.afterObject = nil
	again := w.mustRun(w.ann, w.ws, withApps...)
	if again.Created != 1 || again.state(t, teamApp).State != StateCreated {
		t.Fatalf("retry = %+v", again)
	}
	if n := w.scalar(`SELECT count(*) FROM apps WHERE name = 'Team tasks'`); n != 1 {
		t.Errorf("%d apps after the retry", n)
	}
}

func TestACrashAfterTheClaimLeavesNoAppAndTheRetryMakesEach(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	boom := errors.New("crash after the claim")
	w.svc.afterCommit = func() error { return boom }
	if _, err := w.run(w.ann, w.ws, withApps...); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	w.svc.afterCommit = nil
	if w.apps() != 0 || w.appRows() != 0 || w.running() != 1 {
		t.Fatalf("%d apps, %d rows, %d running", w.apps(), w.appRows(), w.running())
	}
	r := w.mustRun(w.ann, w.ws, withApps...)
	if r.Created != 3 || w.apps() != 3 || w.appRows() != 3 || w.running() != 0 {
		t.Fatalf("result = %+v, %d apps, %d rows, %d running", r, w.apps(), w.appRows(), w.running())
	}
	counts := 0.0
	for _, row := range w.auditRows("starter_pack_applied") {
		counts += w.detail(row, "created")
	}
	if counts != 4 {
		t.Errorf("events count %v objects, want the crashed apply's space and this one's 3 apps", counts)
	}
}

func TestAppRolesAreOnlyTheTemplates(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.mustRun(w.ann, w.ws, withApps...)
	templates, err := apps.Templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"team-tasks", "daily-report", "equipment-checkout"} {
		var tmpl apps.Template
		for _, t := range templates {
			if t.ID == id {
				tmpl = t
			}
		}
		rows, err := w.db.Query(`SELECT r.user_id, r.role FROM app_roles r JOIN apps a ON a.id = r.app_id WHERE a.name = ?`, tmpl.Name)
		if err != nil {
			t.Fatal(err)
		}
		var installer, members []string
		for rows.Next() {
			var user sql.NullInt64
			var role string
			if err := rows.Scan(&user, &role); err != nil {
				t.Fatal(err)
			}
			switch {
			case !user.Valid:
				members = append(members, role)
			case user.Int64 == w.ann:
				installer = append(installer, role)
			default:
				t.Errorf("%s: a role %s for user %d, whom the template does not name", id, role, user.Int64)
			}
		}
		_ = rows.Close()
		if !sameRoles(installer, tmpl.Roles.Installer) || !sameRoles(members, tmpl.Roles.Members) {
			t.Errorf("%s: installer %v members %v, template %+v", id, installer, members, tmpl.Roles)
		}
	}
	if n := w.scalar(`SELECT count(*) FROM app_roles WHERE user_id IS NOT NULL AND user_id <> ?`, w.ann); n != 0 {
		t.Errorf("%d roles for someone else", n)
	}
}

func sameRoles(got []string, want []access.AppRole) bool {
	var w []string
	for _, r := range want {
		w = append(w, string(r))
	}
	slices.Sort(got)
	slices.Sort(w)
	return slices.Equal(got, w)
}

func TestATemplateWithNoRolesIsRefusedNotWidened(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.svc.pack = func(string) (Pack, bool, error) { return packWith(t, "inspection", 4, "team-tasks"), true, nil }
	plan := w.preview(w.ann, w.ws, "team", "team-tasks", "app-one")
	wantState(t, plan, "app-one", StateRefused, ReasonTemplateNoRoles)
	r := w.mustRun(w.ann, w.ws, "team", "team-tasks", "app-one")
	if r.state(t, "app-one").Reason != ReasonTemplateNoRoles || w.apps() != 0 || w.appRows() != 0 {
		t.Fatalf("result = %+v, %d apps", r, w.apps())
	}
}

func TestAnAppWithAnIntegrationOrADataSourceIsRefusedAtApply(t *testing.T) {
	for _, template := range []string{"invoicing", "inbox", "server-monitor"} {
		t.Run(template, func(t *testing.T) {
			w := newWorld(t)
			w.withApps()
			templates, _ := apps.Templates()
			var version int
			for _, tmpl := range templates {
				if tmpl.ID == template {
					version = tmpl.Version
				}
			}
			w.svc.pack = func(string) (Pack, bool, error) { return packWith(t, template, version, ""), true, nil }
			r := w.mustRun(w.ann, w.ws, "team", "app-one")
			if got := r.state(t, "app-one"); got.State != StateRefused || got.Reason != ReasonTemplateNotSafe {
				t.Fatalf("app = %+v", got)
			}
			if w.apps() != 0 || w.appRows() != 0 {
				t.Errorf("%d apps, %d rows", w.apps(), w.appRows())
			}
		})
	}
}

type boardRecorder struct {
	w   *world
	got []apps.Install
}

func (b *boardRecorder) InstallBundled(ctx context.Context, sp access.Space, user int64, id string, version int, in apps.Install, within apps.CreatedHook) (apps.App, error) {
	b.got = append(b.got, in)
	tx, err := b.w.db.BeginTx(ctx, nil)
	if err != nil {
		return apps.App{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := within(ctx, tx, 900+int64(len(b.got))); err != nil {
		return apps.App{}, err
	}
	return apps.App{}, tx.Commit()
}

func boardTemplates(t *testing.T) func() ([]apps.Template, error) {
	t.Helper()
	all, err := apps.Templates()
	if err != nil {
		t.Fatal(err)
	}
	var raw []byte
	for _, tmpl := range all {
		if tmpl.ID == "inspection" {
			if raw, err = json.Marshal(tmpl); err != nil {
				t.Fatal(err)
			}
		}
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["roles"] = map[string]any{"installer": []string{"builder", "publisher", "data_manager"}}
	doc["template_version"] = apps.TemplateVersion
	raw, _ = json.Marshal(doc)
	tmpl, err := apps.ParseTemplate(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !tmpl.Info().NeedsBoard {
		t.Fatal("the template needs no board")
	}
	return func() ([]apps.Template, error) { return []apps.Template{tmpl}, nil }
}

func TestAppApplyChoosesThePacksOwnBoard(t *testing.T) {
	w := newWorld(t)
	rec := &boardRecorder{w: w}
	w.svc.WithApps(rec)
	w.svc.templates = boardTemplates(t)
	w.svc.pack = func(string) (Pack, bool, error) { return packWith(t, "inspection", 4, "team-tasks"), true, nil }
	r := w.mustRun(w.ann, w.ws, "team", "team-tasks", "app-one")
	if r.state(t, "app-one").State != StateCreated || len(rec.got) != 1 {
		t.Fatalf("result = %+v, %d installs", r, len(rec.got))
	}
	space := w.spaceID()
	board := w.scalar(`SELECT object_id FROM starter_pack_items WHERE workspace_id = ? AND item_key = 'team-tasks'`, w.ws)
	if in := rec.got[0]; in.Board == nil || in.Board.SpaceID != space || in.Board.BoardID != board {
		t.Errorf("install = %+v, want the pack's board %d in space %d", in, board, space)
	}
	if n := w.appRows(); n != 1 {
		t.Errorf("%d ledger rows", n)
	}
}

func TestAppWithANeededBoardIsRefusedWhenTheBoardIsNotInThePlan(t *testing.T) {
	w := newWorld(t)
	rec := &boardRecorder{w: w}
	w.svc.WithApps(rec)
	w.svc.templates = boardTemplates(t)
	w.svc.pack = func(string) (Pack, bool, error) { return packWith(t, "inspection", 4, "team-tasks"), true, nil }
	plan := w.preview(w.ann, w.ws, "team", "app-one")
	if it := plan.item(t, "app-one"); it.State != StateRefused || it.Reason != ReasonNeedsItem || !slices.Equal(it.Missing, []string{"team-tasks"}) {
		t.Fatalf("app = %+v", it)
	}
	r := w.mustRun(w.ann, w.ws, "team", "app-one")
	if r.state(t, "app-one").State != StateRefused || len(rec.got) != 0 || w.appRows() != 0 {
		t.Fatalf("result = %+v, %d installs", r, len(rec.got))
	}
	w.svc.pack = func(string) (Pack, bool, error) { return packWith(t, "inspection", 4, ""), true, nil }
	plan = w.preview(w.ann, w.ws, "team", "app-one")
	wantState(t, plan, "app-one", StateRefused, ReasonNeedsBoard)
}

func TestAppNameInUseIsReportedAndNotBlocked(t *testing.T) {
	w := newWorld(t)
	s := w.withApps()
	w.mustRun(w.ann, w.ws, "team")
	sp := w.access(w.spaceID())
	if _, err := s.InstallBundled(context.Background(), sp, w.ann, "team-tasks", 2, apps.Install{}, nil); err != nil {
		t.Fatal(err)
	}
	plan := w.preview(w.ann, w.ws, withApps...)
	wantState(t, plan, teamApp, StateNameInUse, "")
	r := w.mustRun(w.ann, w.ws, withApps...)
	if r.state(t, teamApp).State != StateNameInUse || r.state(t, "app-daily-report").State != StateCreated {
		t.Fatalf("result = %+v", r)
	}
	if n := w.scalar(`SELECT count(*) FROM apps WHERE name = 'Team tasks'`); n != 1 {
		t.Errorf("%d apps of the name", n)
	}
}

func TestAPackAppIsInTheLanguageOfTheApply(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	ctx := context.Background()
	plan, err := w.svc.Preview(ctx, w.ann, w.ws, "team-basics", LocalePTBR, withApps)
	if err != nil {
		t.Fatal(err)
	}
	if it := plan.item(t, teamApp); it.Name != "Tarefas da equipe" || it.App.Name != it.Name || it.App.Description != it.Description || it.App.Widgets[0] != "Tarefas da equipe" {
		t.Fatalf("the plan's app = %+v", it)
	}
	r, err := w.svc.Apply(ctx, w.ann, w.ws, "team-basics", LocalePTBR, withApps, plan.Digest)
	if err != nil || r.Created != 4 {
		t.Fatalf("result = %+v, %v", r, err)
	}
	if n := w.scalar(`SELECT count(*) FROM apps WHERE name = 'Tarefas da equipe' AND origin LIKE 'template:team-tasks@%' AND definition LIKE '%Nova tarefa%' AND definition NOT LIKE '%New task%'`); n != 1 {
		t.Errorf("%d apps in Portuguese", n)
	}
	for _, locale := range Locales {
		again, err := w.svc.Preview(ctx, w.ann, w.ws, "team-basics", locale, withApps)
		if err != nil {
			t.Fatal(err)
		}
		wantState(t, again, teamApp, StateApplied, "")
	}
}

func TestAPackAppIsNotMadeNextToOneOfItsPortugueseName(t *testing.T) {
	w := newWorld(t)
	s := w.withApps()
	w.mustRun(w.ann, w.ws, "team")
	tmpl := bundled(t, "team-basics").Spaces[0].Apps[0]
	if _, err := s.InstallBundled(context.Background(), w.access(w.spaceID()), w.ann, tmpl.Template, tmpl.TemplateVersion, apps.Install{Locale: LocalePTBR}, nil); err != nil {
		t.Fatal(err)
	}
	plan, err := w.svc.Preview(context.Background(), w.ann, w.ws, "team-basics", LocalePTBR, withApps)
	if err != nil {
		t.Fatal(err)
	}
	wantState(t, plan, tmpl.Key, StateNameInUse, "")
}

func TestEveryPackLanguageIsATemplateLanguage(t *testing.T) {
	if !slices.Equal(Locales, apps.TemplateLocales) {
		t.Fatalf("packs are in %v, templates in %v", Locales, apps.TemplateLocales)
	}
}

func TestPreviewShowsWhatAnAppIsAndWhoGetsRoles(t *testing.T) {
	w := newWorld(t)
	plan := w.preview(w.ann, w.ws, withApps...)
	it := plan.item(t, "app-equipment-checkout")
	if it.App == nil || it.App.Name != it.Name || it.App.Roles == nil || len(it.App.Roles.Installer) == 0 || len(it.App.Roles.Members) == 0 {
		t.Fatalf("app = %+v", it)
	}
	if it.App.Captures == nil || it.App.Widgets == nil {
		t.Errorf("captures %v widgets %v", it.App.Captures, it.App.Widgets)
	}
	before := w.tables()
	w.preview(w.ann, w.ws, withApps...)
	w.same(before)
}

func TestAppApplyIsAdminOnly(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.mustRun(w.ann, w.ws, "team")
	digest := w.preview(w.ann, w.ws, appsOnly...).Digest
	stranger := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('eve@example.com', 'Eve', 'x') RETURNING id`)
	before := w.tables()
	for _, caller := range []int64{w.bob, w.carl, stranger} {
		_, err := w.svc.Apply(context.Background(), caller, w.ws, "team-basics", LocaleEN, appsOnly, digest)
		wantCode(t, err, http.StatusForbidden, apierr.CodeAdminOnly)
		w.same(before)
	}
	if n := len(w.auditRows("starter_pack_applied")); n != 1 {
		t.Errorf("%d events, want the one of the space's apply", n)
	}
}

func TestAppApplyNeverCrossesWorkspaces(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.mustRun(w.ann, w.ws, withApps...)
	if n := w.scalar(`SELECT count(*) FROM apps a JOIN spaces s ON s.id = a.space_id WHERE s.workspace_id = ?`, w.other); n != 0 {
		t.Fatalf("%d apps in the other workspace", n)
	}
	if n := w.scalar(`SELECT count(*) FROM starter_pack_items WHERE workspace_id = ? AND kind = 'app'`, w.other); n != 0 {
		t.Fatalf("%d app rows in the other workspace", n)
	}
	r := w.mustRun(w.carl, w.other, withApps...)
	if r.Created != 4 {
		t.Fatalf("the other workspace's own apply = %+v", r)
	}
	if n := w.scalar(`SELECT count(*) FROM apps a JOIN spaces s ON s.id = a.space_id WHERE s.workspace_id = ?`, w.ws); n != 3 {
		t.Errorf("%d apps here", n)
	}
	if n := w.scalar(`SELECT count(*) FROM app_roles WHERE user_id = ?`, w.carl); n != 3*3 {
		t.Errorf("%d roles of the other workspace's admin", n)
	}
	if n := w.scalar(`SELECT count(*) FROM app_roles WHERE user_id = ?`, w.ann); n != 3*3 {
		t.Errorf("%d roles of this workspace's admin", n)
	}
}

func TestAnAppIsRefusedWhenTheAdminIsNoLongerOneAfterTheClaim(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.svc.afterCommit = func() error {
		w.exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, w.ws, w.ann)
		return nil
	}
	r := w.mustRun(w.ann, w.ws, withApps...)
	if got := r.state(t, teamApp); got.State != StateRefused || got.Reason != ReasonNotWritable {
		t.Errorf("app = %+v", got)
	}
	if w.apps() != 0 || w.appRows() != 0 || w.running() != 0 {
		t.Errorf("%d apps, %d rows, %d running", w.apps(), w.appRows(), w.running())
	}
}

func TestAnAppIsRefusedWhenTheWorkspaceIsSuspendedAfterTheClaim(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.svc.afterCommit = func() error {
		w.exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
			SELECT id, created_at, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z' FROM workspaces WHERE id = ?`, w.ws)
		return nil
	}
	r := w.mustRun(w.ann, w.ws, withApps...)
	if got := r.state(t, teamApp); got.State != StateRefused || got.Reason != ReasonWorkspaceClosing {
		t.Errorf("app = %+v", got)
	}
	if w.apps() != 0 || w.appRows() != 0 {
		t.Errorf("%d apps, %d rows", w.apps(), w.appRows())
	}
}

func TestAnAppIsNotInstalledInASpaceArchivedAfterTheClaim(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.svc.afterCommit = func() error {
		w.exec(`UPDATE spaces SET archived_at = '2026-12-20T10:00:00.000Z' WHERE workspace_id = ? AND kind = 'shared'`, w.ws)
		return nil
	}
	r := w.mustRun(w.ann, w.ws, withApps...)
	if got := r.state(t, teamApp); got.State != StateRefused || got.Reason != ReasonNotWritable {
		t.Errorf("app = %+v", got)
	}
	if w.apps() != 0 || w.appRows() != 0 {
		t.Errorf("%d apps, %d rows", w.apps(), w.appRows())
	}
}

func TestAnAppIsRefusedForAnAdminWhoCannotWriteTheSpace(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	id, _ := w.space(w.ws, "Team", w.bob)
	w.exec(`INSERT INTO starter_pack_applications (workspace_id, pack_id, pack_version, locale, applied_by, state, started_at, finished_at)
		VALUES (?, 'team-basics', 1, 'en', ?, 'finished', '2026-12-20T09:00:00.000Z', '2026-12-20T09:00:01.000Z')`, w.ws, w.bob)
	app := w.scalar(`SELECT id FROM starter_pack_applications`)
	w.record(w.ws, app, "team", KindSpace, id, w.scalar(`SELECT generation FROM spaces WHERE id = ?`, id))
	plan := w.preview(w.ann, w.ws, appsOnly...)
	wantState(t, plan, teamApp, StateRefused, ReasonNotWritable)
	r := w.mustRun(w.ann, w.ws, appsOnly...)
	if r.state(t, teamApp).Reason != ReasonNotWritable || w.apps() != 0 {
		t.Errorf("result = %+v, %d apps", r, w.apps())
	}
}

func TestTheAuditEventCountsTheApps(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.mustRun(w.ann, w.ws, withApps...)
	rows := w.auditRows("starter_pack_applied")
	if len(rows) != 1 || w.detail(rows[0], "created") != 4 {
		t.Fatalf("events = %v", rows)
	}
	if n := w.scalar(`SELECT apps FROM starter_pack_applications`); n != 3 {
		t.Errorf("the application counts %d apps", n)
	}
	for key := range rows[0]["details"].(map[string]any) {
		if !slices.Contains([]string{"pack", "pack_version", "locale", "created", "applied_before", "skipped", "refused"}, key) {
			t.Errorf("the event holds %q", key)
		}
	}
}

func (w *world) inInstall(stmt string, args ...any) {
	w.t.Helper()
	w.svc.inInstall = func(ctx context.Context, tx *sql.Tx, _ Item) error {
		_, err := tx.ExecContext(ctx, stmt, args...)
		return err
	}
}

func (w *world) noAppLeft(r Result, reason Reason) {
	w.t.Helper()
	got := r.state(w.t, teamApp)
	if got.State != StateRefused || got.Reason != reason {
		w.t.Errorf("app = %+v, want refused %s", got, reason)
	}
	if w.apps() != 0 || w.appRows() != 0 || w.running() != 0 {
		w.t.Errorf("%d apps, %d ledger rows, %d running", w.apps(), w.appRows(), w.running())
	}
}

func TestTheInstallsOwnTransactionRechecksTheAdminRole(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.inInstall(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, w.ws, w.ann)
	w.noAppLeft(w.mustRun(w.ann, w.ws, withApps...), ReasonNotWritable)
}

func TestTheInstallsOwnTransactionRechecksTheWorkspaceIsNotClosing(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.inInstall(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
		SELECT id, created_at, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z' FROM workspaces WHERE id = ?`, w.ws)
	w.noAppLeft(w.mustRun(w.ann, w.ws, withApps...), ReasonWorkspaceClosing)
}

func TestTheInstallsOwnTransactionRechecksTheSpaceIsTheOneThePackMade(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.svc.inInstall = func(ctx context.Context, tx *sql.Tx, _ Item) error {
		if _, err := tx.ExecContext(ctx, `DROP TRIGGER spaces_fixed_generation`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE spaces SET generation = generation + 1000 WHERE workspace_id = ? AND kind = 'shared'`, w.ws)
		return err
	}
	w.noAppLeft(w.mustRun(w.ann, w.ws, withApps...), ReasonNotWritable)
}

func TestTheInstallsOwnTransactionRechecksTheSpaceIsNotArchived(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.inInstall(`UPDATE spaces SET archived_at = '2026-12-20T10:00:00.000Z' WHERE workspace_id = ? AND kind = 'shared'`, w.ws)
	w.noAppLeft(w.mustRun(w.ann, w.ws, withApps...), ReasonNotWritable)
}

func TestTheInstallsOwnTransactionRechecksTheItemHasNoLedgerRowYet(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.svc.inInstall = func(ctx context.Context, tx *sql.Tx, it Item) error {
		if it.Key != teamApp {
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO starter_pack_items (workspace_id, pack_id, item_key, kind, object_id, object_generation, application_id, created_at)
			SELECT ?, 'team-basics', ?, 'app', 4242, generation, (SELECT max(id) FROM starter_pack_applications), '2026-12-20T09:00:01.000Z'
			FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, w.ws, teamApp, w.ws)
		return err
	}
	r := w.mustRun(w.ann, w.ws, withApps...)
	if got := r.state(t, teamApp); got.State != StateApplied {
		t.Errorf("app = %+v", got)
	}
	if n := w.scalar(`SELECT count(*) FROM apps WHERE name = 'Team tasks'`); n != 0 {
		t.Errorf("%d apps of an item another apply made first", n)
	}
}

func realBoardService(t *testing.T, w *world) *apps.Service {
	t.Helper()
	s := apps.New(w.db, w.svc.access).
		WithPlatform(apps.Platform{Boards: boards.New(w.db, w.svc.access)}).
		WithTemplates(boardTemplates(t))
	w.svc.WithApps(s)
	w.svc.templates = boardTemplates(t)
	w.svc.pack = func(string) (Pack, bool, error) { return packWith(t, "inspection", 4, "team-tasks"), true, nil }
	return s
}

func TestARealInstallPutsThePacksBoardInTheDraftsEffectTargets(t *testing.T) {
	w := newWorld(t)
	realBoardService(t, w)
	r := w.mustRun(w.ann, w.ws, "team", "team-tasks", "app-one")
	if r.state(t, "app-one").State != StateCreated {
		t.Fatalf("result = %+v", r)
	}
	space := w.spaceID()
	board := w.scalar(`SELECT object_id FROM starter_pack_items WHERE workspace_id = ? AND item_key = 'team-tasks'`, w.ws)
	var raw string
	if err := w.db.QueryRow(`SELECT definition FROM apps WHERE space_id = ?`, space).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var def apps.Definition
	if err := json.Unmarshal([]byte(raw), &def); err != nil {
		t.Fatal(err)
	}
	targets := 0
	for _, action := range def.Actions {
		for _, e := range action.Effects {
			if e.SpaceID == 0 && e.BoardID == 0 {
				continue
			}
			targets++
			if e.SpaceID != space || e.BoardID != board {
				t.Errorf("effect targets space %d board %d, want the pack's %d and %d", e.SpaceID, e.BoardID, space, board)
			}
		}
	}
	if targets == 0 {
		t.Error("no effect has a target")
	}
	if n := w.scalar(`SELECT count(*) FROM apps WHERE live_release IS NOT NULL`); n != 0 {
		t.Errorf("%d published apps", n)
	}
}

func TestARealInstallRefusesABoardArchivedAfterTheClaim(t *testing.T) {
	w := newWorld(t)
	realBoardService(t, w)
	w.svc.afterCommit = func() error {
		w.exec(`UPDATE boards SET archived_at = '2026-12-20T10:00:00.000Z' WHERE kind = 'team'`)
		return nil
	}
	r := w.mustRun(w.ann, w.ws, "team", "team-tasks", "app-one")
	if got := r.state(t, "app-one"); got.State != StateRefused || got.Reason != ReasonWriteRefused {
		t.Errorf("app = %+v", got)
	}
	if w.apps() != 0 || w.appRows() != 0 {
		t.Errorf("%d apps, %d rows", w.apps(), w.appRows())
	}
}

func TestTheInstallsOwnTransactionRechecksTheBoardIsStillThere(t *testing.T) {
	w := newWorld(t)
	realBoardService(t, w)
	w.inInstall(`UPDATE boards SET archived_at = '2026-12-20T10:00:00.000Z' WHERE kind = 'team'`)
	r := w.mustRun(w.ann, w.ws, "team", "team-tasks", "app-one")
	if got := r.state(t, "app-one"); got.State != StateRefused || got.Reason != ReasonNotWritable {
		t.Errorf("app = %+v", got)
	}
	if w.apps() != 0 || w.appRows() != 0 {
		t.Errorf("%d apps, %d rows", w.apps(), w.appRows())
	}
}

func TestTheRealInstallRefusesATemplateWithNoRolesAnIntegrationOrADataSource(t *testing.T) {
	w := newWorld(t)
	s := w.withApps()
	w.mustRun(w.ann, w.ws, "team")
	sp := w.access(w.spaceID())
	templates, _ := apps.Templates()
	for _, tmpl := range templates {
		if tmpl.Roles != nil && len(tmpl.Definition.Integrations) == 0 && len(tmpl.Definition.DataSources) == 0 {
			continue
		}
		_, err := s.InstallBundled(context.Background(), sp, w.ann, tmpl.ID, tmpl.Version, apps.Install{}, nil)
		if !errors.Is(err, apps.ErrInvalid) {
			t.Errorf("%s: err = %v", tmpl.ID, err)
		}
	}
	if w.apps() != 0 {
		t.Errorf("%d apps", w.apps())
	}
}

func TestAnAppIsRefusedWhenTheAdminIsDisabledAfterTheClaim(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.svc.afterCommit = func() error {
		w.exec(`UPDATE users SET disabled_at = '2026-12-20T10:00:00.000Z' WHERE id = ?`, w.ann)
		return nil
	}
	r := w.mustRun(w.ann, w.ws, withApps...)
	if got := r.state(t, teamApp); got.State != StateRefused {
		t.Errorf("app = %+v", got)
	}
	if w.apps() != 0 || w.appRows() != 0 {
		t.Errorf("%d apps, %d rows", w.apps(), w.appRows())
	}
}

func TestACrashAfterSomeAppsWereInstalledIsEndedWithTheirCount(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	boom := errors.New("crash after the first app")
	w.svc.afterWrite = func(it Item) error {
		if it.Key == teamApp {
			return boom
		}
		return nil
	}
	if _, err := w.run(w.ann, w.ws, withApps...); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	w.svc.afterWrite = nil
	if w.apps() != 1 || w.appRows() != 1 || w.running() != 1 {
		t.Fatalf("%d apps, %d rows, %d running", w.apps(), w.appRows(), w.running())
	}
	r := w.mustRun(w.ann, w.ws, withApps...)
	if r.Created != 2 || r.state(t, teamApp).State != StateApplied || w.apps() != 3 || w.appRows() != 3 || w.running() != 0 {
		t.Fatalf("result = %+v, %d apps", r, w.apps())
	}
	var created []float64
	for _, row := range w.auditRows("starter_pack_applied") {
		created = append(created, w.detail(row, "created"))
	}
	if !slices.Equal(created, []float64{2, 2}) {
		t.Errorf("created counts = %v, want the ended application's space and app, then this apply's two apps", created)
	}
	if n := w.scalar(`SELECT apps FROM starter_pack_applications WHERE state = 'finished' ORDER BY id LIMIT 1`); n != 1 {
		t.Errorf("the ended application counts %d apps", n)
	}
}

func TestAppsAreRefusedAsNotSupportedWhileNoAppsServiceIsSet(t *testing.T) {
	w := newWorld(t)
	r := w.mustRun(w.ann, w.ws, withApps...)
	if got := r.state(t, teamApp); got.State != StateRefused || got.Reason != ReasonNotSupportedYet {
		t.Errorf("app = %+v", got)
	}
	if r.state(t, "team").State != StateCreated || w.apps() != 0 || w.appRows() != 0 {
		t.Errorf("result = %+v", r)
	}
	before := w.tables()
	w.mustRun(w.ann, w.ws, appsOnly...)
	w.same(before)
}

func TestAnEndedApplicationCountsItsSkillsAndItsApps(t *testing.T) {
	w := newWorld(t)
	w.withApps()
	w.withSkills()
	dan := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('dan@example.com', 'Dan', 'x') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, dan)
	selected := append([]string{"meeting-notes", "plain-language"}, withApps...)
	boom := errors.New("crash after the first app")
	w.svc.afterWrite = func(it Item) error {
		if it.Key == teamApp {
			return boom
		}
		return nil
	}
	if _, err := w.run(w.ann, w.ws, selected...); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	w.svc.afterWrite = nil
	if w.running() != 1 || w.skillRows() != 2 || w.appRows() != 1 {
		t.Fatalf("%d running, %d skill rows, %d app rows", w.running(), w.skillRows(), w.appRows())
	}
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.spaceID(), dan)
	r := w.mustRun(dan, w.ws, selected...)
	if r.Created != 2 || w.running() != 0 || w.apps() != 3 {
		t.Fatalf("retry = %+v, %d running, %d apps", r, w.running(), w.apps())
	}
	if n := w.scalar(`SELECT count(*) FROM starter_pack_applications WHERE state = 'finished' AND applied_by = ? AND skills = 2 AND apps = 1`, w.ann); n != 1 {
		t.Error("the ended application does not count its 2 skills and its app")
	}
	byActor := map[int64]float64{}
	for _, row := range w.auditRows("starter_pack_applied") {
		byActor[row["actor"].(int64)] = w.detail(row, "created")
	}
	if len(byActor) != 2 || byActor[w.ann] != 4 || byActor[dan] != 2 {
		t.Errorf("events by actor = %v, want the space, 2 skills and an app for the ended one, 2 apps for the retry", byActor)
	}
}

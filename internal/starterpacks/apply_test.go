package starterpacks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit/audittest"
)

var spaceAndBoard = []string{"team", "team-tasks"}

func (w *world) run(caller, ws int64, selected ...string) (Result, error) {
	w.t.Helper()
	plan, err := w.svc.Preview(context.Background(), caller, ws, "team-basics", LocaleEN, selected)
	if err != nil {
		return Result{}, err
	}
	return w.svc.Apply(context.Background(), caller, ws, "team-basics", LocaleEN, selected, plan.Digest)
}

func (w *world) mustRun(caller, ws int64, selected ...string) Result {
	w.t.Helper()
	r, err := w.run(caller, ws, selected...)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *world) same(before map[string]int64) {
	w.t.Helper()
	for table, n := range w.tables() {
		if before[table] != n {
			w.t.Errorf("%s: %d rows before, %d after", table, before[table], n)
		}
	}
}

func (r Result) state(t *testing.T, key string) ItemResult {
	t.Helper()
	for _, it := range r.Items {
		if it.Key == key {
			return it
		}
	}
	t.Fatalf("no item %s in the result", key)
	return ItemResult{}
}

func (w *world) auditRows(action string) []map[string]any {
	w.t.Helper()
	rows, err := w.db.Query(`SELECT coalesce(workspace_id, 0), coalesce(actor_id, 0), details FROM audit_events WHERE action = ?`, action)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []map[string]any
	for rows.Next() {
		var ws, actor int64
		var details string
		if err := rows.Scan(&ws, &actor, &details); err != nil {
			w.t.Fatal(err)
		}
		row := map[string]any{"workspace": ws, "actor": actor}
		var d map[string]any
		if err := json.Unmarshal([]byte(details), &d); err != nil {
			w.t.Fatal(err)
		}
		row["details"] = d
		out = append(out, row)
	}
	return out
}

func TestApplyIsIdempotent(t *testing.T) {
	w := newWorld(t)
	first := w.mustRun(w.ann, w.ws, "team", "team-tasks")
	if first.Created != 2 || first.state(t, "team").State != StateCreated || first.state(t, "team-tasks").State != StateCreated {
		t.Fatalf("first apply = %+v", first)
	}
	if n := w.scalar(`SELECT count(*) FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, w.ws); n != 1 {
		t.Fatalf("%d shared spaces", n)
	}
	if n := w.scalar(`SELECT count(*) FROM boards WHERE kind = 'team'`); n != 1 {
		t.Fatalf("%d team boards", n)
	}
	before := w.tables()
	second := w.mustRun(w.ann, w.ws, "team", "team-tasks")
	if second.Created != 0 || second.AppliedBefore != 2 {
		t.Fatalf("second apply = %+v", second)
	}
	w.same(before)
}

func TestApplyWithAnOutdatedDigestOfSomethingAlreadyAppliedReportsApplied(t *testing.T) {
	w := newWorld(t)
	seen := w.preview(w.ann, w.ws, "team", "team-tasks")
	w.mustRun(w.ann, w.ws, "team", "team-tasks")
	before := w.tables()
	r, err := w.svc.Apply(context.Background(), w.ann, w.ws, "team-basics", LocaleEN, []string{"team", "team-tasks"}, seen.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if r.Created != 0 || r.AppliedBefore != 2 {
		t.Fatalf("result = %+v", r)
	}
	w.same(before)
}

func TestApplyAfterTheObjectWasArchivedCreatesNothing(t *testing.T) {
	w := newWorld(t)
	w.mustRun(w.ann, w.ws, "team", "team-tasks")
	w.exec(`UPDATE boards SET archived_at = '2026-12-20T10:00:00.000Z' WHERE kind = 'team'`)
	w.exec(`UPDATE spaces SET archived_at = '2026-12-20T10:00:00.000Z' WHERE workspace_id = ? AND kind = 'shared'`, w.ws)
	before := w.tables()
	r := w.mustRun(w.ann, w.ws, "team", "team-tasks")
	if r.Created != 0 || r.AppliedBefore != 2 || r.state(t, "team").State != StateRemoved {
		t.Fatalf("result = %+v", r)
	}
	w.same(before)
}

func TestApplyCrashBetweenObjectAndLedgerRollsBackAndRetryMakesEachOnce(t *testing.T) {
	for _, stage := range spaceAndBoard {
		t.Run(stage, func(t *testing.T) {
			w := newWorld(t)
			before := w.tables()
			boom := errors.New("crash between the object and its ledger row")
			w.svc.afterObject = func(it Item) error {
				if it.Key == stage {
					return boom
				}
				return nil
			}
			if _, err := w.run(w.ann, w.ws, "team", "team-tasks"); !errors.Is(err, boom) {
				t.Fatalf("error = %v", err)
			}
			w.same(before)
			w.svc.afterObject = nil
			r := w.mustRun(w.ann, w.ws, "team", "team-tasks")
			if r.Created != 2 {
				t.Fatalf("retry = %+v", r)
			}
			if n := w.scalar(`SELECT count(*) FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, w.ws); n != 1 {
				t.Errorf("%d shared spaces", n)
			}
			if n := w.scalar(`SELECT count(*) FROM boards WHERE kind = 'team'`); n != 1 {
				t.Errorf("%d team boards", n)
			}
			if n := w.scalar(`SELECT count(*) FROM starter_pack_items`); n != 2 {
				t.Errorf("%d ledger rows", n)
			}
		})
	}
}

func TestTwoAdminsApplyingAtOnceCreateOnceEach(t *testing.T) {
	w := newWorld(t)
	dan := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('dan@example.com', 'Dan', 'x') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, dan)
	selected := []string{"team", "team-tasks"}
	digests := map[int64]string{w.ann: w.preview(w.ann, w.ws, selected...).Digest, dan: w.preview(dan, w.ws, selected...).Digest}
	results := map[int64]Result{}
	errs := map[int64]error{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, caller := range []int64{w.ann, dan} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r, err := w.svc.Apply(context.Background(), caller, w.ws, "team-basics", LocaleEN, selected, digests[caller])
			mu.Lock()
			results[caller], errs[caller] = r, err
			mu.Unlock()
		}()
	}
	close(start)
	wg.Wait()
	created := 0
	for caller, err := range errs {
		if err != nil {
			t.Fatalf("admin %d: %v", caller, err)
		}
		created += results[caller].Created
	}
	if created != 2 {
		t.Errorf("the two applies created %d items between them", created)
	}
	if n := w.scalar(`SELECT count(*) FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, w.ws); n != 1 {
		t.Errorf("%d shared spaces", n)
	}
	if n := w.scalar(`SELECT count(*) FROM boards WHERE kind = 'team'`); n != 1 {
		t.Errorf("%d team boards", n)
	}
	if n := w.scalar(`SELECT count(*) FROM starter_pack_items`); n != 2 {
		t.Errorf("%d ledger rows", n)
	}
	if n := len(w.auditRows("starter_pack_applied")); n != 1 {
		t.Errorf("%d apply events", n)
	}
}

func TestASpaceMadeByAPackHasOnlyTheAdmin(t *testing.T) {
	w := newWorld(t)
	w.mustRun(w.ann, w.ws, "team", "team-tasks")
	space := w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, w.ws)
	rows, err := w.db.Query(`SELECT user_id, role FROM space_members WHERE space_id = ?`, space)
	if err != nil {
		t.Fatal(err)
	}
	var members []string
	for rows.Next() {
		var user int64
		var role string
		if err := rows.Scan(&user, &role); err != nil {
			t.Fatal(err)
		}
		if user != w.ann {
			t.Errorf("member %d", user)
		}
		members = append(members, role)
	}
	_ = rows.Close()
	if len(members) != 1 || members[0] != "editor" {
		t.Errorf("members = %v, want the admin as editor only", members)
	}
	if _, err := access.New(w.db, nil).Check(context.Background(), w.bob, space); !errors.Is(err, access.ErrNotFound) {
		t.Errorf("another member sees the space: %v", err)
	}
	if n := w.scalar(`SELECT count(*) FROM boards WHERE kind = 'team' AND created_by = ?`, w.ann); n != 1 {
		t.Errorf("%d boards made by the admin", n)
	}
	if n := w.scalar(`SELECT count(*) FROM app_roles`); n != 0 {
		t.Errorf("%d app roles", n)
	}
}

func TestApplyNeverCrossesWorkspaces(t *testing.T) {
	w := newWorld(t)
	w.mustRun(w.ann, w.ws, "team", "team-tasks")
	if n := w.scalar(`SELECT count(*) FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, w.other); n != 0 {
		t.Fatalf("%d spaces in the other workspace", n)
	}
	if n := w.scalar(`SELECT count(*) FROM starter_pack_items WHERE workspace_id = ?`, w.other); n != 0 {
		t.Fatalf("%d ledger rows in the other workspace", n)
	}
	_, err := w.svc.Apply(context.Background(), w.carl, w.ws, "team-basics", LocaleEN, nil, "")
	wantCode(t, err, http.StatusForbidden, apierr.CodeAdminOnly)
	r := w.mustRun(w.carl, w.other, "team", "team-tasks")
	if r.Created != 2 {
		t.Fatalf("the other workspace's own apply = %+v", r)
	}
	if n := w.scalar(`SELECT count(*) FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, w.ws); n != 1 {
		t.Errorf("%d spaces here after the other workspace applied", n)
	}
	if n := w.scalar(`SELECT count(*) FROM starter_pack_items WHERE workspace_id = ?`, w.ws); n != 2 {
		t.Errorf("%d ledger rows here", n)
	}
}

func TestApplyIsAdminOnly(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, w.carl)
	disabled := w.scalar(`INSERT INTO users (email, name, password_hash, disabled_at) VALUES ('dee@example.com', 'Dee', 'x', '2026-12-01T00:00:00.000Z') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, disabled)
	w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.carl)
	stranger := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('eve@example.com', 'Eve', 'x') RETURNING id`)
	digest := w.preview(w.ann, w.ws, spaceAndBoard...).Digest
	before := w.tables()
	for _, caller := range []int64{w.bob, w.carl, disabled, stranger} {
		_, err := w.svc.Apply(context.Background(), caller, w.ws, "team-basics", LocaleEN, spaceAndBoard, digest)
		wantCode(t, err, http.StatusForbidden, apierr.CodeAdminOnly)
		w.same(before)
	}
}

func TestApplyRefusesAChangedPlan(t *testing.T) {
	w := newWorld(t)
	seen := w.preview(w.ann, w.ws, spaceAndBoard...)
	w.space(w.ws, "Team", w.ann)
	before := w.tables()
	for _, digest := range []string{seen.Digest, "", "not a digest"} {
		_, err := w.svc.Apply(context.Background(), w.ann, w.ws, "team-basics", LocaleEN, spaceAndBoard, digest)
		wantCode(t, err, http.StatusConflict, apierr.CodeStarterPackChanged)
		w.same(before)
	}
}

func TestApplyAuditsOnceAndARefusedApplyAuditsNone(t *testing.T) {
	w := newWorld(t)
	digest := w.preview(w.ann, w.ws, spaceAndBoard...).Digest
	if _, err := w.svc.Apply(context.Background(), w.bob, w.ws, "team-basics", LocaleEN, spaceAndBoard, digest); err == nil {
		t.Fatal("a member applied")
	}
	if _, err := w.svc.Apply(context.Background(), w.ann, w.ws, "team-basics", LocaleEN, spaceAndBoard, "stale"); err == nil {
		t.Fatal("a stale digest applied")
	}
	if _, err := w.svc.Apply(context.Background(), w.ann, w.ws, "team-basics", LocaleEN, []string{"nope"}, digest); err == nil {
		t.Fatal("an unknown item applied")
	}
	if _, err := w.svc.Apply(context.Background(), w.ann, w.ws, "no-such-pack", LocaleEN, nil, digest); err == nil {
		t.Fatal("an unknown pack applied")
	}
	if n := len(w.auditRows("starter_pack_applied")); n != 0 {
		t.Fatalf("%d events after refused applies", n)
	}
	w.mustRun(w.ann, w.ws, "team", "team-tasks", "meeting-notes")
	w.mustRun(w.ann, w.ws, "team", "team-tasks", "meeting-notes")
	rows := w.auditRows("starter_pack_applied")
	if len(rows) != 1 {
		t.Fatalf("%d events, want one for the apply and none for the repeat", len(rows))
	}
	if rows[0]["workspace"] != w.ws || rows[0]["actor"] != w.ann {
		t.Errorf("event = %v", rows[0])
	}
	if n := w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'space_created'`); n != 1 {
		t.Errorf("%d space_created events", n)
	}
	var running int64
	if err := w.db.QueryRow(`SELECT count(*) FROM starter_pack_applications WHERE state = 'running'`).Scan(&running); err != nil || running != 0 {
		t.Errorf("%d unfinished applications: %v", running, err)
	}
}

func TestAuditEventHoldsOnlyCounts(t *testing.T) {
	w := newWorld(t)
	w.mustRun(w.ann, w.ws, "team", "team-tasks", "team:glossary", "meeting-notes")
	rows := w.auditRows("starter_pack_applied")
	if len(rows) != 1 {
		t.Fatalf("%d events", len(rows))
	}
	details := rows[0]["details"].(map[string]any)
	var keys []string
	for k := range details {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := []string{"applied_before", "created", "locale", "pack", "pack_version", "refused", "skipped"}
	if len(keys) != len(want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("keys = %v, want %v", keys, want)
		}
	}
	if details["created"] != float64(3) || details["refused"] != float64(1) || details["pack"] != "team-basics" || details["locale"] != "en" {
		t.Errorf("details = %v", details)
	}
	plan := w.preview(w.ann, w.ws)
	secrets := map[string]string{}
	for _, it := range plan.Items {
		for name, v := range map[string]string{"name": it.Name, "title": it.Title, "description": it.Description, "body": it.Body} {
			if len(v) >= 8 {
				secrets[it.Key+" "+name] = v
			}
		}
	}
	if len(secrets) == 0 {
		t.Fatal("no probe")
	}
	audittest.NoSecrets(t, w.db, secrets)
}

func TestApplyRespectsTheSpaceQuotaAndLimits(t *testing.T) {
	w := newWorld(t)
	w.svc.quota = fakeQuota{over: true}
	two := bundled(t, "team-basics")
	ops := two.Spaces[0]
	ops.Key, ops.Name = "ops", Text{EN: "Operations", PTBR: "Operações"}
	ops.Boards = []Board{{Key: "ops-board", Name: Text{EN: "Ops board", PTBR: "Quadro de operações"}}}
	ops.Glossary, ops.Apps = nil, nil
	two.Spaces = append(two.Spaces, ops)
	w.svc.pack = func(string) (Pack, bool, error) { return two, true, nil }

	team, gen := w.space(w.ws, "Team", 0)
	application := w.apply(w.ws, "team-basics", LocaleEN)
	w.record(w.ws, application, "team", KindSpace, team, gen)
	selected := []string{"team-tasks", "team:glossary", "ops", "ops-board"}
	r := w.mustRun(w.ann, w.ws, selected...)
	for _, k := range []string{"team-tasks", "team:glossary"} {
		if it := r.state(t, k); it.State != StateRefused || it.Reason != ReasonNotWritable {
			t.Errorf("%s = %+v", k, it)
		}
	}
	if r.state(t, "ops").State != StateCreated || r.state(t, "ops-board").State != StateCreated {
		t.Errorf("the independent items were stopped: %+v", r)
	}
	if r.Created != 2 || r.Refused != 2 {
		t.Errorf("counts = %+v", r)
	}
	if n := w.scalar(`SELECT count(*) FROM boards WHERE space_id = ?`, team); n != 0 {
		t.Errorf("%d boards in the space the admin cannot write", n)
	}

	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, team, w.ann)
	r = w.mustRun(w.ann, w.ws, "team-tasks", "team:glossary", "meeting-notes", "app-daily-report")
	if it := r.state(t, "team:glossary"); it.State != StateRefused || it.Reason != ReasonQuota {
		t.Errorf("glossary = %+v", it)
	}
	for _, k := range []string{"meeting-notes", "app-daily-report"} {
		if it := r.state(t, k); it.State != StateRefused || it.Reason != ReasonNotSupportedYet {
			t.Errorf("%s = %+v", k, it)
		}
	}
	if r.state(t, "team-tasks").State != StateCreated {
		t.Errorf("the board was stopped by the others: %+v", r)
	}
	if n := w.scalar(`SELECT count(*) FROM skills`); n != 0 {
		t.Errorf("%d skills made", n)
	}
	if n := w.scalar(`SELECT count(*) FROM apps`); n != 0 {
		t.Errorf("%d apps made", n)
	}
}

func TestApplyOfAClosingWorkspaceWritesNothing(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
		SELECT id, created_at, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z' FROM workspaces WHERE id = ?`, w.ws)
	before := w.tables()
	r := w.mustRun(w.ann, w.ws, spaceAndBoard...)
	if r.Created != 0 || r.Refused != len(r.Items) {
		t.Fatalf("result = %+v", r)
	}
	w.same(before)
}

func TestApplyStoresTheTrimmedNamesItsPlanCompares(t *testing.T) {
	w := newWorld(t)
	w.svc.pack = func(string) (Pack, bool, error) {
		pack, _, err := Get("team-basics")
		if err != nil {
			return Pack{}, false, err
		}
		padded := pack
		padded.Spaces = append([]Space(nil), pack.Spaces...)
		sp := padded.Spaces[0]
		sp.Name = Text{EN: "  Team  ", PTBR: "  Equipe  "}
		sp.Boards = []Board{{Key: sp.Boards[0].Key, Name: Text{EN: " Team tasks ", PTBR: " Tarefas "}}}
		padded.Spaces[0] = sp
		return padded, true, nil
	}
	plan := w.preview(w.ann, w.ws, spaceAndBoard...)
	for _, it := range plan.Items {
		if it.Kind == KindSpace && it.Name != "Team" || it.Kind == KindBoard && it.Name != "Team tasks" {
			t.Errorf("item %s has the name %q", it.Key, it.Name)
		}
	}
	w.mustRun(w.ann, w.ws, spaceAndBoard...)
	if n := w.scalar(`SELECT count(*) FROM spaces WHERE name = 'Team' AND kind = 'shared'`); n != 1 {
		t.Errorf("%d spaces named Team", n)
	}
	if n := w.scalar(`SELECT count(*) FROM boards WHERE name = 'Team tasks' AND kind = 'team'`); n != 1 {
		t.Errorf("%d boards named Team tasks", n)
	}
	again := w.preview(w.ann, w.ws, spaceAndBoard...)
	for _, it := range again.Items {
		if it.Kind == KindSpace || it.Kind == KindBoard {
			if it.State != StateApplied {
				t.Errorf("item %s is %s after an apply", it.Key, it.State)
			}
		}
	}
}

func TestApplyStampsItsRowsWithTheServiceClock(t *testing.T) {
	w := newWorld(t)
	at := time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC)
	w.svc.WithClock(func() time.Time { return at })
	w.mustRun(w.ann, w.ws, spaceAndBoard...)
	want := "2026-12-20T10:30:00.000Z"
	if n := w.scalar(`SELECT count(*) FROM starter_pack_applications WHERE started_at = ? AND finished_at = ?`, want, want); n != 1 {
		t.Errorf("%d applications stamped %s", n, want)
	}
	if n := w.scalar(`SELECT count(*) FROM starter_pack_items WHERE created_at = ?`, want); n != 2 {
		t.Errorf("%d ledger rows stamped %s", n, want)
	}
}

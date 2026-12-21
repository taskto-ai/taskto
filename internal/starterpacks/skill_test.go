package starterpacks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/skills"
)

var packSkills = []string{"meeting-notes", "weekly-update", "plain-language"}

func (w *world) withSkills() *skills.Store {
	store := skills.New(w.db, w.svc.access)
	w.svc.WithSkills(store)
	return store
}

func (w *world) workspaceSkills(ws int64) int64 {
	return w.scalar(`SELECT count(*) FROM skills WHERE workspace_id = ? AND scope = 'workspace'`, ws)
}

func (w *world) skillRows() int64 {
	return w.scalar(`SELECT count(*) FROM starter_pack_items WHERE workspace_id = ? AND kind = 'skill'`, w.ws)
}

func TestPackSkillsAreWorkspaceScopeAndAudited(t *testing.T) {
	w := newWorld(t)
	w.withSkills()
	r := w.mustRun(w.ann, w.ws, packSkills...)
	if r.Created != 3 || r.Refused != 0 {
		t.Fatalf("result = %+v", r)
	}
	for _, k := range packSkills {
		if got := r.state(t, k); got.State != StateCreated || got.Reason != "" {
			t.Errorf("%s = %+v", k, got)
		}
	}
	if n := w.scalar(`SELECT count(*) FROM skills WHERE workspace_id = ? AND scope = 'workspace' AND user_id IS NULL AND space_id IS NULL AND created_by = ? AND origin = 'pack:team-basics@1'`, w.ws, w.ann); n != 3 {
		t.Errorf("%d workspace skills with the pack's origin", n)
	}
	if n := w.scalar(`SELECT count(*) FROM skills`); n != 3 {
		t.Errorf("%d skills in all", n)
	}
	if n := w.skillRows(); n != 3 {
		t.Errorf("%d ledger rows", n)
	}
	if n := w.scalar(`SELECT skills FROM starter_pack_applications WHERE workspace_id = ?`, w.ws); n != 3 {
		t.Errorf("skills counted = %d", n)
	}
	rows := w.auditRows(audit.SkillCreated)
	if len(rows) != 3 {
		t.Fatalf("%d skill_created events", len(rows))
	}
	names := map[string]bool{}
	for _, row := range rows {
		d := row["details"].(map[string]any)
		if row["workspace"] != w.ws || row["actor"] != w.ann || d["scope"] != "workspace" || len(d) != 2 {
			t.Errorf("event = %+v", row)
		}
		names[d["name"].(string)] = true
	}
	if len(names) != 3 {
		t.Errorf("names = %v", names)
	}
	applied := w.auditRows(audit.StarterPackApplied)
	if len(applied) != 1 || applied[0]["details"].(map[string]any)["created"] != float64(3) {
		t.Errorf("starter_pack_applied = %+v", applied)
	}
	secrets := map[string]string{}
	for _, it := range w.preview(w.ann, w.ws, packSkills...).Items {
		if it.Kind == KindSkill {
			secrets[it.Key+" title"], secrets[it.Key+" description"], secrets[it.Key+" body"] = it.Title, it.Description, it.Body
		}
	}
	audittest.NoSecrets(t, w.db, secrets)
}

func TestPackSkillsStartDisabled(t *testing.T) {
	w := newWorld(t)
	w.withSkills()
	for _, it := range w.preview(w.ann, w.ws, packSkills...).Items {
		if it.Kind == KindSkill && !it.StartsDisabled {
			t.Errorf("the preview of %s does not say it starts disabled", it.Key)
		}
		if it.Kind != KindSkill && it.StartsDisabled {
			t.Errorf("%s says it starts disabled", it.Key)
		}
	}
	w.mustRun(w.ann, w.ws, packSkills...)
	if n := w.scalar(`SELECT count(*) FROM skills WHERE enabled = 1`); n != 0 {
		t.Errorf("%d pack skills are enabled", n)
	}
	list, err := skills.New(w.db, w.svc.access).List(context.Background(), skills.Owner{Scope: skills.ScopeWorkspace, WorkspaceID: w.ws}, w.bob)
	if err != nil || len(list) != 0 {
		t.Errorf("a member sees %d skills: %v", len(list), err)
	}
}

func TestApplyNeverOverwritesASkill(t *testing.T) {
	for name, body := range map[string]string{"edited": "My own instructions", "the pack's own text": ""} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.withSkills()
			existing := bundled(t, "team-basics").Skills[0]
			text, _ := existing.Body.In(LocaleEN)
			if body != "" {
				text = body
			}
			w.exec(`INSERT INTO skills (workspace_id, scope, name, title, description, body, enabled, origin) VALUES (?, 'workspace', ?, 'Mine', 'Mine', ?, 1, 'x')`, w.ws, existing.Name, text)
			if got := w.preview(w.ann, w.ws, "meeting-notes").item(t, "meeting-notes").State; got != StateSkippedExists {
				t.Fatalf("preview = %s", got)
			}
			before := w.tables()
			r := w.mustRun(w.ann, w.ws, "meeting-notes")
			if got := r.state(t, "meeting-notes"); got.State != StateSkippedExists || r.Created != 0 {
				t.Errorf("result = %+v", r)
			}
			var title, got, origin string
			var enabled bool
			if err := w.db.QueryRow(`SELECT title, body, enabled, origin FROM skills WHERE workspace_id = ? AND name = ?`, w.ws, existing.Name).Scan(&title, &got, &enabled, &origin); err != nil {
				t.Fatal(err)
			}
			if title != "Mine" || got != text || !enabled || origin != "x" {
				t.Errorf("the skill changed: %q %q %v %q", title, got, enabled, origin)
			}
			w.same(before)
		})
	}
}

func TestAPersonalSkillOfTheSameNameIsNotAClash(t *testing.T) {
	w := newWorld(t)
	w.withSkills()
	name := bundled(t, "team-basics").Skills[0].Name
	w.exec(`INSERT INTO skills (workspace_id, scope, user_id, name, title, description, body) VALUES (?, 'user', ?, ?, 'Mine', 'Mine', 'Mine')`, w.ws, w.ann, name)
	space, gen := w.space(w.ws, "Notes", w.ann)
	w.exec(`INSERT INTO skills (workspace_id, scope, space_id, space_generation, name, title, description, body) VALUES (?, 'space', ?, ?, ?, 'Space', 'Space', 'Space')`, w.ws, space, gen, name)
	r := w.mustRun(w.ann, w.ws, "meeting-notes")
	if r.state(t, "meeting-notes").State != StateCreated {
		t.Fatalf("result = %+v", r)
	}
	if n := w.scalar(`SELECT count(*) FROM skills WHERE name = ?`, name); n != 3 {
		t.Errorf("%d skills named %s", n, name)
	}
	if n := w.scalar(`SELECT count(*) FROM skills WHERE name = ? AND scope IN ('user', 'space') AND title IN ('Mine', 'Space') AND body IN ('Mine', 'Space')`, name); n != 2 {
		t.Errorf("%d of the other skills kept", n)
	}
}

func TestSkillApplyIsIdempotent(t *testing.T) {
	w := newWorld(t)
	w.withSkills()
	w.mustRun(w.ann, w.ws, packSkills...)
	before := w.tables()
	again := w.mustRun(w.ann, w.ws, packSkills...)
	if again.Created != 0 || again.AppliedBefore != 3 || again.state(t, "weekly-update").State != StateApplied {
		t.Fatalf("second apply = %+v", again)
	}
	w.same(before)
}

func TestAnAdminsEditDisableOrDeleteOfAPackSkillIsKept(t *testing.T) {
	w := newWorld(t)
	store := w.withSkills()
	w.mustRun(w.ann, w.ws, packSkills...)
	id := w.scalar(`SELECT object_id FROM starter_pack_items WHERE workspace_id = ? AND item_key = 'weekly-update'`, w.ws)
	owner := skills.Owner{Scope: skills.ScopeWorkspace, WorkspaceID: w.ws}
	on, title := true, "Edited"
	if _, err := store.Update(context.Background(), owner, w.ann, id, skills.Patch{Enabled: &on, Title: &title}); err != nil {
		t.Fatal(err)
	}
	if got := w.preview(w.ann, w.ws, "weekly-update").item(t, "weekly-update").State; got != StateApplied {
		t.Fatalf("after an edit = %s", got)
	}
	w.mustRun(w.ann, w.ws, "weekly-update")
	if n := w.scalar(`SELECT count(*) FROM skills WHERE id = ? AND title = 'Edited' AND enabled = 1`, id); n != 1 {
		t.Errorf("the edit was undone")
	}
	if err := store.Delete(context.Background(), owner, w.ann, id); err != nil {
		t.Fatal(err)
	}
	if got := w.preview(w.ann, w.ws, "weekly-update").item(t, "weekly-update").State; got != StateRemoved {
		t.Fatalf("after a delete = %s", got)
	}
	before := w.tables()
	r := w.mustRun(w.ann, w.ws, "weekly-update")
	if r.Created != 0 || r.state(t, "weekly-update").State != StateRemoved {
		t.Errorf("result = %+v", r)
	}
	w.same(before)
}

func TestSkillAndLedgerRowCommitTogether(t *testing.T) {
	w := newWorld(t)
	w.withSkills()
	boom := errors.New("crash between the ledger row and the commit")
	w.svc.afterSkill = func(it Item) error {
		if it.Key == "weekly-update" {
			return boom
		}
		return nil
	}
	r := w.mustRun(w.ann, w.ws, packSkills...)
	if got := r.state(t, "weekly-update"); got.State != StateRefused || got.Reason != ReasonWriteFailed {
		t.Fatalf("result = %+v", got)
	}
	if r.Created != 2 || r.Refused != 1 {
		t.Errorf("counts = %+v", r)
	}
	if n := w.scalar(`SELECT count(*) FROM skills WHERE name = 'taskto-weekly-update'`); n != 0 {
		t.Errorf("the skill stayed without its ledger row")
	}
	if n := w.scalar(`SELECT count(*) FROM starter_pack_items WHERE item_key = 'weekly-update'`); n != 0 {
		t.Errorf("the ledger row stayed without its skill")
	}
	if n := len(w.auditRows(audit.SkillCreated)); n != 2 {
		t.Errorf("%d skill_created events", n)
	}
	w.svc.afterSkill = nil
	again := w.mustRun(w.ann, w.ws, packSkills...)
	if again.Created != 1 || again.state(t, "weekly-update").State != StateCreated {
		t.Fatalf("retry = %+v", again)
	}
	if w.workspaceSkills(w.ws) != 3 || w.skillRows() != 3 {
		t.Errorf("%d skills, %d ledger rows", w.workspaceSkills(w.ws), w.skillRows())
	}
}

func TestSkillsAfterACrashBetweenClaimAndWriteAreMadeOnce(t *testing.T) {
	w := newWorld(t)
	w.withSkills()
	boom := errors.New("crash after the claim")
	w.svc.afterCommit = func() error { return boom }
	if _, err := w.run(w.ann, w.ws, packSkills...); !errors.Is(err, boom) {
		t.Fatalf("error = %v", err)
	}
	if w.workspaceSkills(w.ws) != 0 || w.skillRows() != 0 {
		t.Fatalf("something was made before the write")
	}
	w.svc.afterCommit = nil
	r := w.mustRun(w.ann, w.ws, packSkills...)
	if r.Created != 3 {
		t.Fatalf("retry = %+v", r)
	}
	if w.workspaceSkills(w.ws) != 3 || w.skillRows() != 3 {
		t.Errorf("%d skills, %d ledger rows", w.workspaceSkills(w.ws), w.skillRows())
	}
	if n := w.scalar(`SELECT count(*) FROM starter_pack_applications WHERE state = 'running'`); n != 0 {
		t.Errorf("%d applications still running", n)
	}
}

func TestSkillApplyNeedsAnAdminSession(t *testing.T) {
	w := newWorld(t)
	store := w.withSkills()
	before := w.tables()
	for name, caller := range map[string]int64{"a member": w.bob, "an admin of another workspace": w.carl} {
		_, err := w.run(caller, w.ws, packSkills...)
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code != apierr.CodeAdminOnly {
			t.Errorf("%s: error = %v", name, err)
		}
	}
	in := skills.Input{Name: "taskto-sneaky", Title: "t", Description: "d", Body: "b"}
	owner := skills.Owner{Scope: skills.ScopeWorkspace, WorkspaceID: w.ws}
	called := false
	_, err := store.CreateAnd(context.Background(), owner, w.bob, in, func(*sql.Tx, skills.Skill) error { called = true; return nil })
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code != apierr.CodeAdminOnly || called {
		t.Errorf("the store let a member create: %v", err)
	}
	w.same(before)
	if n := len(w.auditRows(audit.SkillCreated)) + len(w.auditRows(audit.StarterPackApplied)); n != 0 {
		t.Errorf("%d events for refused requests", n)
	}
}

func TestSkillWriteRefusedWhenTheAdminLostTheRoleAfterTheClaim(t *testing.T) {
	w := newWorld(t)
	w.withSkills()
	w.svc.afterCommit = func() error {
		w.exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, w.ws, w.ann)
		return nil
	}
	r := w.mustRun(w.ann, w.ws, packSkills...)
	for _, k := range packSkills {
		if got := r.state(t, k); got.State != StateRefused || got.Reason != ReasonNotWritable {
			t.Errorf("%s = %+v", k, got)
		}
	}
	if w.workspaceSkills(w.ws) != 0 || w.skillRows() != 0 {
		t.Errorf("a skill was made by a member")
	}
	if n := len(w.auditRows(audit.SkillCreated)); n != 0 {
		t.Errorf("%d skill_created events", n)
	}
}

func TestPackSkillsNeverReachAnotherWorkspace(t *testing.T) {
	w := newWorld(t)
	w.withSkills()
	name := bundled(t, "team-basics").Skills[0].Name
	w.exec(`INSERT INTO skills (workspace_id, scope, name, title, description, body) VALUES (?, 'workspace', ?, 'Theirs', 'Theirs', 'Theirs')`, w.other, name)
	r := w.mustRun(w.ann, w.ws, packSkills...)
	if r.Created != 3 {
		t.Fatalf("a skill of another workspace is not a clash: %+v", r)
	}
	if n := w.workspaceSkills(w.other); n != 1 {
		t.Errorf("%d skills in the other workspace", n)
	}
	if n := w.scalar(`SELECT count(*) FROM starter_pack_items WHERE workspace_id = ?`, w.other); n != 0 {
		t.Errorf("%d ledger rows in the other workspace", n)
	}
	if n := w.scalar(`SELECT count(*) FROM skills WHERE workspace_id = ? AND title = 'Theirs'`, w.other); n != 1 {
		t.Errorf("the other workspace's skill changed")
	}
	if _, err := w.run(w.carl, w.ws, packSkills...); err == nil {
		t.Errorf("an admin of another workspace applied here")
	}
	other, err := w.svc.Apply(context.Background(), w.carl, w.other, "team-basics", LocaleEN, packSkills, w.preview(w.carl, w.other, packSkills...).Digest)
	if err != nil {
		t.Fatal(err)
	}
	if other.Created != 2 || other.state(t, name2key(name)).State != StateSkippedExists {
		t.Errorf("other = %+v", other)
	}
	if w.workspaceSkills(w.ws) != 3 {
		t.Errorf("%d skills in the first workspace", w.workspaceSkills(w.ws))
	}
}

func name2key(name string) string { return strings.TrimPrefix(name, "taskto-") }

func TestPackSkillBodiesPassTheTextOnlyValidators(t *testing.T) {
	for _, sk := range bundled(t, "team-basics").Skills {
		for _, locale := range Locales {
			title, _ := sk.Title.In(locale)
			description, _ := sk.Description.In(locale)
			body, _ := sk.Body.In(locale)
			if err := skills.ValidateInput(skills.Input{Name: sk.Name, Title: title, Description: description, Body: body}); err != nil {
				t.Errorf("%s (%s): %v", sk.Key, locale, err)
			}
			if hasControl(body) {
				t.Errorf("%s (%s) has a control character", sk.Key, locale)
			}
		}
	}
	w := newWorld(t)
	w.withSkills()
	w.mustRun(w.ann, w.ws, packSkills...)
	for _, sk := range bundled(t, "team-basics").Skills {
		body, _ := sk.Body.In(LocaleEN)
		if n := w.scalar(`SELECT count(*) FROM skills WHERE name = ? AND body = ?`, sk.Name, body); n != 1 {
			t.Errorf("%s: %d rows with the pack's text", sk.Key, n)
		}
	}
}

func TestApplyOfASkillTheStoreRefusesCreatesNothingAndKeepsTheRest(t *testing.T) {
	w := newWorld(t)
	w.withSkills()
	pack := bundled(t, "team-basics")
	pack.Skills = append([]Skill(nil), pack.Skills...)
	pack.Skills[0].Name = "Bad Name"
	w.svc.pack = func(string) (Pack, bool, error) { return pack, true, nil }
	r := w.mustRun(w.ann, w.ws, packSkills...)
	got := r.state(t, "meeting-notes")
	if got.State != StateRefused || got.Reason != ReasonWriteRefused || got.Code != apierr.CodeSkillNameInvalid {
		t.Errorf("bad skill = %+v", got)
	}
	if r.Created != 2 || w.workspaceSkills(w.ws) != 2 || w.skillRows() != 2 {
		t.Errorf("result = %+v, %d skills", r, w.workspaceSkills(w.ws))
	}
}

func TestApplyReportsATooManySkillsRefusalAndKeepsTheRest(t *testing.T) {
	fill := func(w *world, n int) {
		for i := range n {
			w.exec(`INSERT INTO skills (workspace_id, scope, name, title, description, body) VALUES (?, 'workspace', ?, 't', 'd', 'b')`, w.ws, fmt.Sprintf("skill-%03d", i))
		}
	}
	t.Run("seen in the preview", func(t *testing.T) {
		w := newWorld(t)
		w.withSkills()
		fill(w, skills.MaxPerOwner-2)
		selected := append([]string{"team", "team-tasks"}, packSkills...)
		r := w.mustRun(w.ann, w.ws, selected...)
		if r.state(t, "team").State != StateCreated || r.state(t, "team-tasks").State != StateCreated {
			t.Errorf("the rest was stopped: %+v", r)
		}
		if r.state(t, "meeting-notes").State != StateCreated || r.state(t, "weekly-update").State != StateCreated {
			t.Errorf("the skills that fit were not made: %+v", r)
		}
		if got := r.state(t, "plain-language"); got.State != StateRefused || got.Reason != ReasonLimit {
			t.Errorf("last = %+v", got)
		}
		if w.workspaceSkills(w.ws) != int64(skills.MaxPerOwner) {
			t.Errorf("%d skills", w.workspaceSkills(w.ws))
		}
	})
	t.Run("filled after the preview", func(t *testing.T) {
		w := newWorld(t)
		w.withSkills()
		fill(w, skills.MaxPerOwner-3)
		w.svc.afterCommit = func() error {
			for i := range 2 {
				w.exec(`INSERT INTO skills (workspace_id, scope, name, title, description, body) VALUES (?, 'workspace', ?, 't', 'd', 'b')`, w.ws, fmt.Sprintf("late-%d", i))
			}
			return nil
		}
		r := w.mustRun(w.ann, w.ws, append([]string{"team", "team-tasks"}, packSkills...)...)
		if r.state(t, "team").State != StateCreated || r.state(t, "team-tasks").State != StateCreated {
			t.Errorf("the rest was stopped: %+v", r)
		}
		made, refused := 0, 0
		for _, k := range packSkills {
			switch got := r.state(t, k); {
			case got.State == StateCreated:
				made++
			case got.State == StateRefused && got.Reason == ReasonLimit && got.Code == apierr.CodeTooManySkills:
				refused++
			default:
				t.Errorf("%s = %+v", k, got)
			}
		}
		if made != 1 || refused != 2 {
			t.Errorf("made %d, refused %d", made, refused)
		}
		if w.skillRows() != 1 {
			t.Errorf("%d ledger rows", w.skillRows())
		}
	})
}

func TestASkillNameTakenAfterThePreviewIsSkippedAndNeverReplaced(t *testing.T) {
	w := newWorld(t)
	w.withSkills()
	name := bundled(t, "team-basics").Skills[0].Name
	w.svc.afterCommit = func() error {
		w.exec(`INSERT INTO skills (workspace_id, scope, name, title, description, body, origin) VALUES (?, 'workspace', ?, 'Theirs', 'Theirs', 'Theirs', 'x')`, w.ws, name)
		return nil
	}
	r := w.mustRun(w.ann, w.ws, packSkills...)
	if got := r.state(t, "meeting-notes"); got.State != StateSkippedExists || r.Created != 2 {
		t.Fatalf("result = %+v", r)
	}
	if n := w.scalar(`SELECT count(*) FROM skills WHERE name = ? AND title = 'Theirs' AND origin = 'x'`, name); n != 1 {
		t.Errorf("the skill was replaced")
	}
	if n := w.scalar(`SELECT count(*) FROM starter_pack_items WHERE item_key = 'meeting-notes'`); n != 0 {
		t.Errorf("a ledger row for a skill the pack did not make")
	}
}

type beforeCreate struct {
	Skills
	do func()
}

func (b beforeCreate) CreateAnd(ctx context.Context, o skills.Owner, actor int64, in skills.Input, after func(*sql.Tx, skills.Skill) error) (skills.Skill, error) {
	b.do()
	return b.Skills.CreateAnd(ctx, o, actor, in, after)
}

func TestSkillIsRefusedWhenTheWorkspaceIsSuspendedBeforeTheStoreWrites(t *testing.T) {
	w := newWorld(t)
	store := w.withSkills()
	w.svc.WithSkills(beforeCreate{Skills: store, do: func() {
		w.exec(`INSERT OR IGNORE INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
			SELECT id, created_at, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z' FROM workspaces WHERE id = ?`, w.ws)
	}})
	r := w.mustRun(w.ann, w.ws, packSkills...)
	for _, k := range packSkills {
		if got := r.state(t, k); got.State != StateRefused || got.Reason != ReasonWorkspaceClosing {
			t.Errorf("%s = %+v", k, got)
		}
	}
	if w.workspaceSkills(w.ws) != 0 || w.skillRows() != 0 || len(w.auditRows(audit.SkillCreated)) != 0 || w.running() != 0 {
		t.Errorf("%d skills, %d rows, %d events, %d running", w.workspaceSkills(w.ws), w.skillRows(), len(w.auditRows(audit.SkillCreated)), w.running())
	}
}

func TestSkillIsRefusedWhenTheAdminIsDisabledBeforeTheStoreWrites(t *testing.T) {
	w := newWorld(t)
	store := w.withSkills()
	w.svc.WithSkills(beforeCreate{Skills: store, do: func() {
		w.exec(`UPDATE users SET disabled_at = '2026-12-20T10:00:00.000Z' WHERE id = ?`, w.ann)
	}})
	r := w.mustRun(w.ann, w.ws, packSkills...)
	for _, k := range packSkills {
		if got := r.state(t, k); got.State != StateRefused || got.Reason != ReasonNotWritable {
			t.Errorf("%s = %+v", k, got)
		}
	}
	if w.workspaceSkills(w.ws) != 0 || w.skillRows() != 0 || len(w.auditRows(audit.SkillCreated)) != 0 {
		t.Errorf("a disabled admin made a skill")
	}
}

func TestACrashAfterSomeSkillsLeavesAnApplicationTheNextApplyEndsWithTheirCount(t *testing.T) {
	w := newWorld(t)
	w.withSkills()
	dan := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('dan@example.com', 'Dan', 'x') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, dan)
	boom := errors.New("crash after two skills")
	w.svc.afterWrite = func(it Item) error {
		if it.Key == "weekly-update" {
			return boom
		}
		return nil
	}
	if _, err := w.run(w.ann, w.ws, packSkills...); !errors.Is(err, boom) {
		t.Fatalf("error = %v", err)
	}
	if w.running() != 1 || w.skillRows() != 2 || len(w.auditRows(audit.StarterPackApplied)) != 0 {
		t.Fatalf("%d running, %d ledger rows", w.running(), w.skillRows())
	}
	w.svc.afterWrite = nil
	r := w.mustRun(dan, w.ws, packSkills...)
	if r.Created != 1 || w.running() != 0 || w.skillRows() != 3 {
		t.Fatalf("retry = %+v, %d running, %d rows", r, w.running(), w.skillRows())
	}
	if n := w.scalar(`SELECT count(*) FROM starter_pack_applications WHERE state = 'finished' AND applied_by = ? AND skills = 2`, w.ann); n != 1 {
		t.Errorf("the ended application does not count its 2 skills")
	}
	byActor := map[int64]float64{}
	for _, row := range w.auditRows(audit.StarterPackApplied) {
		byActor[row["actor"].(int64)] = w.detail(row, "created")
	}
	if len(byActor) != 2 || byActor[w.ann] != 2 || byActor[dan] != 1 {
		t.Errorf("events by actor = %v", byActor)
	}
}

func TestASecondApplyOfTheSameSkillAtTheSameTimeIsSkippedNotRepeated(t *testing.T) {
	w := newWorld(t)
	w.withSkills()
	dan := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('dan@example.com', 'Dan', 'x') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, dan)
	var first Result
	w.svc.afterCommit = func() error {
		w.svc.afterCommit = nil
		first = w.mustRun(dan, w.ws, "meeting-notes")
		return nil
	}
	second := w.mustRun(w.ann, w.ws, "meeting-notes")
	if got := first.state(t, "meeting-notes"); got.State != StateCreated {
		t.Fatalf("first = %+v", got)
	}
	if got := second.state(t, "meeting-notes"); got.State != StateSkippedExists || second.Created != 0 {
		t.Errorf("second = %+v", second)
	}
	if w.workspaceSkills(w.ws) != 1 || w.skillRows() != 1 || len(w.auditRows(audit.SkillCreated)) != 1 {
		t.Errorf("%d skills, %d rows", w.workspaceSkills(w.ws), w.skillRows())
	}
}

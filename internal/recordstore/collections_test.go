package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/recordaccess"
)

type world struct {
	t   *testing.T
	db  *sql.DB
	svc *Service
	chk *access.Checker
	ws  int64

	admin, alice, bob, carol, erin, mallory, stranger int64
	shared, archived, alicePrivate, otherShared       int64
	openApp, rolesApp, otherApp                       int64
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
	chk := access.New(d, nil)
	w := &world{t: t, db: d, chk: chk, svc: New(d, chk)}
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('Home') RETURNING id`)
	other := w.scalar(`INSERT INTO workspaces (name) VALUES ('Elsewhere') RETURNING id`)
	w.admin = w.member(w.ws, "admin", "admin")
	w.alice = w.member(w.ws, "alice", "member")
	w.bob = w.member(w.ws, "bob", "member")
	w.carol = w.member(w.ws, "carol", "member")
	w.erin = w.member(w.ws, "erin", "member")
	w.mallory = w.member(w.ws, "mallory", "member")
	w.stranger = w.member(other, "stranger", "admin")

	w.shared = w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Team') RETURNING id`, w.ws)
	for _, u := range []int64{w.admin, w.alice, w.carol, w.erin} {
		w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.shared, u)
	}
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, w.shared, w.bob)
	w.archived = w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Old') RETURNING id`, w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.archived, w.admin)
	w.exec(`UPDATE spaces SET archived_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.archived)
	w.alicePrivate = w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND kind = 'private' AND owner_id = ?`, w.ws, w.alice)
	w.otherShared = w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Theirs') RETURNING id`, other)

	w.openApp = w.app(w.shared)
	w.rolesApp = w.app(w.shared)
	w.grant(w.rolesApp, w.alice, access.AppUser)
	w.grant(w.rolesApp, w.carol, access.AppDataManager)
	w.grant(w.rolesApp, w.erin, access.AppBuilder)
	w.otherApp = w.app(w.otherShared)
	return w
}

func (w *world) scalar(q string, args ...any) int64 {
	w.t.Helper()
	var v int64
	var err error
	dbtest.Apart(func() { err = w.db.QueryRow(q, args...).Scan(&v) })
	if err != nil {
		w.t.Fatal(err)
	}
	return v
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	var err error
	dbtest.Apart(func() { _, err = w.db.Exec(q, args...) })
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) member(ws int64, name, role string) int64 {
	id := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES (?, ?, 'x') RETURNING id`, name+"@example.com", name)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, ?)`, ws, id, role)
	return id
}

func (w *world) app(space int64) int64 {
	return w.scalar(`INSERT INTO apps (space_id, name, definition) VALUES (?, 'App', '{}') RETURNING id`, space)
}

func (w *world) grant(app, user int64, role access.AppRole) {
	w.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, ?, ?)`, app, user, role)
}

func (w *world) at(space, app int64) Place {
	var sp access.Space
	if err := w.db.QueryRow(`SELECT id, workspace_id, kind, generation FROM spaces WHERE id = ?`, space).
		Scan(&sp.ID, &sp.WorkspaceID, &sp.Kind, &sp.Generation); err != nil {
		w.t.Fatal(err)
	}
	return Place{Space: sp, AppID: app}
}

func answers() Declaration {
	return decl(access.ScopeAll, map[string]Field{
		"question": {Type: String, Required: true},
		"score":    {Type: Integer, Min: num(0), Max: num(10)},
	})
}

func without(d Declaration, name string) Declaration {
	fields := map[string]Field{}
	for n, f := range d.Fields {
		if n != name {
			fields[n] = f
		}
	}
	return decl(d.Scope, fields)
}

func plus(d Declaration, name string, f Field) Declaration {
	out := without(d, name)
	out.Fields[name] = f
	return out
}

func (w *world) declare(who int64, at Place, name string) Collection {
	w.t.Helper()
	c, err := w.svc.Declare(context.Background(), who, at, name, answers())
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

func (w *world) erasures() int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = ?`, audit.RecordFieldErased)
}

func TestACollectionWithAndWithoutAnAppInOneSpace(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	alone := w.declare(w.alice, w.at(w.shared, 0), "answers")
	withApp := w.declare(w.alice, w.at(w.shared, w.openApp), "answers")
	if alone.ID == withApp.ID || alone.AppID != 0 || withApp.AppID != w.openApp || alone.Version != 1 {
		t.Fatalf("alone %+v, with the app %+v", alone, withApp)
	}
	if _, err := w.svc.Declare(ctx, w.alice, w.at(w.shared, 0), "answers", answers()); !errors.Is(err, ErrExists) {
		t.Fatalf("a second space collection of that name: %v", err)
	}
	if _, err := w.svc.Declare(ctx, w.alice, w.at(w.shared, w.openApp), "answers", answers()); !errors.Is(err, ErrExists) {
		t.Fatalf("a second app collection of that name: %v", err)
	}
	if _, err := w.svc.Change(ctx, w.alice, w.at(w.shared, 0), "answers", 1, without(answers(), "score")); err != nil {
		t.Fatal(err)
	}
	got, err := w.svc.Get(ctx, w.alice, w.at(w.shared, w.openApp), "answers")
	if err != nil || got.ID != withApp.ID || got.Version != 1 || len(got.Declaration.Fields) != 2 {
		t.Fatalf("the app's collection after a change of the space's: %+v, %v", got, err)
	}
	for _, at := range []Place{w.at(w.shared, 0), w.at(w.shared, w.openApp)} {
		list, err := w.svc.List(ctx, w.bob, at)
		if err != nil || len(list) != 1 || list[0].AppID != at.AppID {
			t.Fatalf("list at %+v: %+v, %v", at, list, err)
		}
	}
	if acc := got.Access(); acc != (recordaccess.Collection{WorkspaceID: w.ws, SpaceID: w.shared, Generation: w.at(w.shared, 0).Space.Generation, AppID: w.openApp, Scope: access.ScopeAll}) {
		t.Fatalf("the record check's collection: %+v", acc)
	}
	if _, err := w.svc.Declare(ctx, w.alice, w.at(w.shared, 0), "Answers", answers()); err == nil {
		t.Fatal("a collection name with a capital letter was accepted")
	}
	if _, err := w.svc.Declare(ctx, w.alice, w.at(w.shared, 0), "prototype", answers()); err == nil {
		t.Fatal("a reserved collection name was accepted")
	}
}

func TestARemovedFieldComesBackWithItsTypeOrAfterAnErasure(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.declare(w.alice, at, "answers")
	w.add(w.alice, at, "answers", map[string]any{"question": "Why?", "score": 3})
	c, err := w.svc.Change(ctx, w.alice, at, "answers", 1, without(answers(), "score"))
	if err != nil || c.Version != 2 || c.Removed["score"].Type != Integer {
		t.Fatalf("removed: %+v, %v", c, err)
	}
	c, err = w.svc.Change(ctx, w.alice, at, "answers", 2, answers())
	if err != nil || c.Version != 3 || c.Removed != nil || c.Declaration.Fields["score"].Type != Integer {
		t.Fatalf("added back with its type: %+v, %v", c, err)
	}
	if _, err = w.svc.Change(ctx, w.alice, at, "answers", 3, without(answers(), "score")); err != nil {
		t.Fatal(err)
	}
	retyped := plus(answers(), "score", Field{Type: String})
	_, err = w.svc.Change(ctx, w.alice, at, "answers", 4, retyped)
	wantReason(t, err, "score", NotErased)
	if _, err := w.svc.Erase(ctx, w.alice, at, "answers", 4, "score"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("an editor who is not a manager erased: %v", err)
	}
	if w.erasures() != 0 {
		t.Fatal("a refused erasure was audited")
	}
	c, err = w.svc.Erase(ctx, w.admin, at, "answers", 4, "score")
	if err != nil || c.Version != 5 || c.Removed != nil {
		t.Fatalf("erased: %+v, %v", c, err)
	}
	if c, err = w.svc.Change(ctx, w.alice, at, "answers", 5, retyped); err != nil || c.Declaration.Fields["score"].Type != String {
		t.Fatalf("another type after the erasure: %+v, %v", c, err)
	}
	var op, field string
	var actor, version int64
	if err := w.db.QueryRow(`SELECT op, field, actor, version FROM record_collection_history
		WHERE collection_id = ? AND op = 'erase'`, c.ID).Scan(&op, &field, &actor, &version); err != nil {
		t.Fatal(err)
	}
	if field != "score" || actor != w.admin || version != 5 {
		t.Fatalf("history of the erasure: %s %s by %d at %d", op, field, actor, version)
	}
	if n := w.scalar(`SELECT count(*) FROM record_collection_history WHERE collection_id = ?`, c.ID); n != 6 {
		t.Fatalf("history rows = %d; want one per version", n)
	}
	var target, ws int64
	var details string
	if err := w.db.QueryRow(`SELECT target_id, workspace_id, details FROM audit_events WHERE action = ?`, audit.RecordFieldErased).
		Scan(&target, &ws, &details); err != nil {
		t.Fatal(err)
	}
	if target != w.shared || ws != w.ws || details != `{"app":false,"collection_id":`+strconv.FormatInt(c.ID, 10)+`}` {
		t.Fatalf("audit: space %d, workspace %d, %s", target, ws, details)
	}
}

func TestWhoMayEraseARemovedField(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	prepare := func(who int64, at Place) {
		t.Helper()
		w.declare(who, at, "answers")
		if _, err := w.svc.Change(ctx, who, at, "answers", 1, without(answers(), "score")); err != nil {
			t.Fatal(err)
		}
	}
	appAt := w.at(w.shared, w.rolesApp)
	prepare(w.erin, appAt)
	for _, who := range []int64{w.alice, w.erin} {
		if _, err := w.svc.Erase(ctx, who, appAt, "answers", 2, "score"); !errors.Is(err, ErrForbidden) {
			t.Fatalf("user %d erased in the app's collection: %v", who, err)
		}
	}
	if _, err := w.svc.Erase(ctx, w.bob, appAt, "answers", 2, "score"); !errors.Is(err, access.ErrAppNotFound) {
		t.Fatalf("a viewer with no role of the app erased: %v", err)
	}
	if _, err := w.svc.Erase(ctx, w.carol, appAt, "answers", 2, "score"); err != nil {
		t.Fatalf("the app's data_manager: %v", err)
	}

	private := w.at(w.alicePrivate, 0)
	prepare(w.alice, private)
	if _, err := w.svc.Erase(ctx, w.admin, private, "answers", 2, "score"); !errors.Is(err, access.ErrNotFound) {
		t.Fatalf("an admin erased in another member's private space: %v", err)
	}
	if _, err := w.svc.Erase(ctx, w.alice, private, "answers", 2, "score"); err != nil {
		t.Fatalf("the private space's owner: %v", err)
	}
	if n := w.erasures(); n != 1 {
		t.Fatalf("erasures audited = %d; want only the shared space's", n)
	}

	shared := w.at(w.shared, 0)
	prepare(w.alice, shared)
	if _, err := w.svc.Erase(ctx, w.carol, shared, "answers", 2, "score"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("a data_manager outside the app: %v", err)
	}
	if _, err := w.svc.Erase(ctx, w.admin, shared, "answers", 2, "score"); err != nil {
		t.Fatalf("a manager of the shared space: %v", err)
	}

	w.declare(w.erin, appAt, "more")
	if _, err := w.svc.Change(ctx, w.erin, appAt, "more", 1, without(answers(), "score")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Get(ctx, w.admin, appAt, "more"); !errors.Is(err, access.ErrAppNotFound) {
		t.Fatalf("a manager with no role of the app reads it: %v", err)
	}
	hidden, err := w.svc.Erase(ctx, w.admin, appAt, "more", 2, "score")
	if err != nil {
		t.Fatalf("a manager of the space, in an app's collection: %v", err)
	}
	if hidden.Version != 3 || hidden.Name != "more" || hidden.Declaration.Fields != nil || hidden.Declaration.Scope != "" || hidden.Removed != nil {
		t.Fatalf("a manager with no role of the app got its declaration back: %+v", hidden)
	}
	w.declare(w.erin, appAt, "kept")
	if _, err := w.svc.Change(ctx, w.erin, appAt, "kept", 1, without(answers(), "score")); err != nil {
		t.Fatal(err)
	}
	full, err := w.svc.Erase(ctx, w.carol, appAt, "kept", 2, "score")
	if err != nil || full.Declaration.Scope != access.ScopeAll || len(full.Declaration.Fields) != 1 {
		t.Fatalf("the app's data_manager reads the declaration it erased in: %+v, %v", full, err)
	}
	if n := w.erasures(); n != 4 {
		t.Fatalf("erasures audited = %d; want 4", n)
	}
}

func TestWhoMayDeclareAndRead(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	shared, appAt := w.at(w.shared, 0), w.at(w.shared, w.rolesApp)
	w.declare(w.alice, shared, "answers")
	if _, err := w.svc.Declare(ctx, w.bob, shared, "more", answers()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("a viewer declared: %v", err)
	}
	if _, err := w.svc.Change(ctx, w.bob, shared, "answers", 1, without(answers(), "score")); !errors.Is(err, ErrForbidden) {
		t.Fatalf("a viewer changed: %v", err)
	}
	if _, err := w.svc.Declare(ctx, w.admin, w.at(w.archived, 0), "answers", answers()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("a declaration in an archived space: %v", err)
	}
	for _, who := range []int64{w.alice, w.carol} {
		if _, err := w.svc.Declare(ctx, who, appAt, "answers", answers()); !errors.Is(err, ErrForbidden) {
			t.Fatalf("user %d without the builder role declared in the app: %v", who, err)
		}
	}
	w.declare(w.erin, appAt, "answers")
	if _, err := w.svc.Get(ctx, w.alice, appAt, "answers"); err != nil {
		t.Fatalf("an app user reads the declaration: %v", err)
	}
	if _, err := w.svc.Get(ctx, w.bob, appAt, "answers"); !errors.Is(err, access.ErrAppNotFound) {
		t.Fatalf("a viewer with no role of the restricted app: %v", err)
	}
	if _, err := w.svc.Get(ctx, w.alice, shared, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a missing collection: %v", err)
	}
	if _, err := w.svc.Change(ctx, w.alice, shared, "answers", 7, answers()); !errors.Is(err, ErrChanged) {
		t.Fatalf("a stale version: %v", err)
	}
}

func TestACrossUserAttemptIsRefused(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	private := w.at(w.alicePrivate, 0)
	shared := w.at(w.shared, 0)
	w.declare(w.alice, private, "answers")
	w.declare(w.alice, shared, "answers")
	cases := []struct {
		name string
		who  int64
		at   Place
		want error
	}{
		{"another member, a private space", w.bob, private, access.ErrNotFound},
		{"an admin, a member's private space", w.admin, private, access.ErrNotFound},
		{"a member outside the shared space", w.mallory, shared, access.ErrNotFound},
		{"another workspace's admin", w.stranger, shared, access.ErrNotFound},
		{"an app of another workspace's space", w.alice, Place{Space: shared.Space, AppID: w.otherApp}, access.ErrAppNotFound},
		{"a space of the right id from another workspace", w.alice, Place{Space: access.Space{ID: w.shared, WorkspaceID: w.ws + 1, Generation: shared.Space.Generation}}, access.ErrNotFound},
		{"a space of the right id and another generation", w.alice, Place{Space: access.Space{ID: w.shared, WorkspaceID: w.ws, Generation: shared.Space.Generation + 1}}, access.ErrNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := w.svc.Get(ctx, tc.who, tc.at, "answers"); !errors.Is(err, tc.want) {
				t.Errorf("get: %v", err)
			}
			if _, err := w.svc.List(ctx, tc.who, tc.at); !errors.Is(err, tc.want) {
				t.Errorf("list: %v", err)
			}
			if _, err := w.svc.Declare(ctx, tc.who, tc.at, "theirs", answers()); !errors.Is(err, tc.want) {
				t.Errorf("declare: %v", err)
			}
			if _, err := w.svc.Change(ctx, tc.who, tc.at, "answers", 1, without(answers(), "score")); !errors.Is(err, tc.want) {
				t.Errorf("change: %v", err)
			}
			if _, err := w.svc.Erase(ctx, tc.who, tc.at, "answers", 1, "score"); !errors.Is(err, tc.want) {
				t.Errorf("erase: %v", err)
			}
		})
	}
	if n := w.scalar(`SELECT count(*) FROM record_collections WHERE NOT (app_id IS NOT NULL AND name = 'records')`); n != 2 {
		t.Fatalf("collections = %d; want the two declared", n)
	}
	c, err := w.svc.Get(ctx, w.alice, private, "answers")
	if err != nil || c.Version != 1 {
		t.Fatalf("the private collection after the attempts: %+v, %v", c, err)
	}
}

func TestAnAppsCollectionStaysInTheAppsSpace(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, err := w.db.Exec(`INSERT INTO record_collections (space_id, space_generation, app_id, name, version, declaration)
		VALUES (?, 1, ?, 'x', 1, '{}')`, w.alicePrivate, w.openApp); err == nil {
		t.Fatal("an app's collection was stored in another space")
	}
	c := w.declare(w.alice, w.at(w.shared, w.openApp), "answers")
	w.exec(`UPDATE apps SET space_id = ? WHERE id = ?`, w.alicePrivate, w.openApp)
	moved, err := w.svc.Get(ctx, w.alice, w.at(w.alicePrivate, w.openApp), "answers")
	if err != nil || moved.ID != c.ID || moved.SpaceID != w.alicePrivate {
		t.Fatalf("after the app moved: %+v, %v", moved, err)
	}
	if moved.Access().Generation != w.at(w.alicePrivate, 0).Space.Generation {
		t.Fatalf("the moved collection keeps the old space's generation: %+v", moved.Access())
	}
	if _, err := w.svc.Get(ctx, w.alice, w.at(w.shared, w.openApp), "answers"); !errors.Is(err, access.ErrAppNotFound) {
		t.Fatalf("the old place: %v", err)
	}
}

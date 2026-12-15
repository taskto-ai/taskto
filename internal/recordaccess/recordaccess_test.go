package recordaccess

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

const (
	all  = access.ScopeAll
	own  = access.ScopeOwn
	none = access.ScopeNone
)

var ops = []Op{List, Get, Create, Update, Delete}

type world struct {
	t       *testing.T
	db      *sql.DB
	check   *Checker
	ws      int64
	other   int64
	owner   int64
	admin2  int64
	alice   int64
	bob     int64
	carol   int64
	erin    int64
	frank   int64
	gina    int64
	mallory int64
	gone    int64
	dave    int64

	stranger int64

	shared, archived, otherShared, otherPrivate int64
	ownerPrivate, alicePrivate, gonePrivate     int64

	openApp, rolesApp, noDefaultApp, archivedApp, privateApp, otherApp int64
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
	w := &world{t: t, db: d, check: New(access.New(d, nil))}
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('Home') RETURNING id`)
	w.other = w.scalar(`INSERT INTO workspaces (name) VALUES ('Elsewhere') RETURNING id`)
	w.owner = w.member(w.ws, "owner", "admin")
	w.admin2 = w.member(w.ws, "admin2", "admin")
	w.alice = w.member(w.ws, "alice", "member")
	w.bob = w.member(w.ws, "bob", "member")
	w.carol = w.member(w.ws, "carol", "member")
	w.erin = w.member(w.ws, "erin", "member")
	w.frank = w.member(w.ws, "frank", "member")
	w.gina = w.member(w.ws, "gina", "member")
	w.mallory = w.member(w.ws, "mallory", "member")
	w.gone = w.member(w.ws, "gone", "member")
	w.dave = w.member(w.ws, "dave", "member")
	w.stranger = w.member(w.other, "stranger", "admin")

	w.shared = w.space(w.ws, "Team")
	for _, u := range []int64{w.alice, w.carol, w.erin, w.frank, w.gina, w.gone, w.dave} {
		w.join(w.shared, u, "editor")
	}
	w.join(w.shared, w.bob, "viewer")
	w.archived = w.space(w.ws, "Old")
	w.join(w.archived, w.alice, "editor")
	w.join(w.archived, w.bob, "viewer")
	w.otherShared = w.space(w.other, "Their team")

	w.ownerPrivate = w.private(w.ws, w.owner)
	w.alicePrivate = w.private(w.ws, w.alice)
	w.gonePrivate = w.private(w.ws, w.gone)
	w.otherPrivate = w.private(w.other, w.stranger)

	w.openApp = w.app(w.shared)
	w.rolesApp = w.app(w.shared)
	w.grant(w.rolesApp, w.alice, access.AppUser)
	w.grant(w.rolesApp, w.carol, access.AppDataManager)
	w.grant(w.rolesApp, w.erin, access.AppReader)
	w.grant(w.rolesApp, w.frank, access.AppBuilder)
	w.grant(w.rolesApp, w.frank, access.AppPublisher)
	w.grant(w.rolesApp, w.bob, access.AppUser)
	w.grant(w.rolesApp, 0, access.AppReader)
	w.noDefaultApp = w.app(w.shared)
	w.grant(w.noDefaultApp, w.carol, access.AppDataManager)
	w.archivedApp = w.app(w.archived)
	w.privateApp = w.app(w.alicePrivate)
	w.otherApp = w.app(w.otherShared)

	w.exec(`UPDATE spaces SET archived_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.archived)
	w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.gone)
	w.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.dave)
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

func (w *world) member(ws int64, name, role string) int64 {
	id := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES (?, ?, 'x') RETURNING id`, name+"@example.com", name)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, ?)`, ws, id, role)
	return id
}

func (w *world) space(ws int64, name string) int64 {
	return w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', ?) RETURNING id`, ws, name)
}

func (w *world) private(ws, user int64) int64 {
	return w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND kind = 'private' AND owner_id = ?`, ws, user)
}

func (w *world) join(space, user int64, role string) {
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, ?)`, space, user, role)
}

func (w *world) app(space int64) int64 {
	return w.scalar(`INSERT INTO apps (space_id, name, definition) VALUES (?, 'App', '{}') RETURNING id`, space)
}

func (w *world) grant(app, user int64, role access.AppRole) {
	var uid any
	if user != 0 {
		uid = user
	}
	w.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, ?, ?)`, app, uid, role)
}

func (w *world) collection(space, app int64, scope access.Scope) Collection {
	var ws, gen int64
	if err := w.db.QueryRow(`SELECT workspace_id, generation FROM spaces WHERE id = ?`, space).Scan(&ws, &gen); err != nil {
		w.t.Fatal(err)
	}
	return Collection{WorkspaceID: ws, SpaceID: space, Generation: gen, AppID: app, Scope: scope}
}

type want struct{ list, get, create, update, delete access.Scope }

func reads(s access.Scope) want  { return want{s, s, none, none, none} }
func writes(s access.Scope) want { return want{s, s, own, s, s} }
func nothing() want              { return want{} }

func (x want) of(op Op) access.Scope {
	var s access.Scope
	switch op {
	case List:
		s = x.list
	case Get:
		s = x.get
	case Create:
		s = x.create
	case Update:
		s = x.update
	case Delete:
		s = x.delete
	}
	if s == "" {
		return none
	}
	return s
}

func (w *world) expect(t *testing.T, who int64, col Collection, x want) {
	t.Helper()
	for _, op := range ops {
		d, err := w.check.Check(context.Background(), who, col, op)
		wantScope := x.of(op)
		switch {
		case wantScope == none && !errors.Is(err, ErrForbidden):
			t.Errorf("%s = %+v, %v; want ErrForbidden", op, d, err)
		case wantScope != none && err != nil:
			t.Errorf("%s = %v; want scope %s", op, err, wantScope)
		case wantScope != none && (d.Scope != wantScope || d.UserID != who || d.Space.ID != col.SpaceID):
			t.Errorf("%s = %+v; want scope %s for user %d in space %d", op, d, wantScope, who, col.SpaceID)
		}
	}
}

func (w *world) refused(t *testing.T, who int64, col Collection, target error) {
	t.Helper()
	for _, op := range ops {
		if d, err := w.check.Check(context.Background(), who, col, op); !errors.Is(err, target) || d != (Decision{}) {
			t.Errorf("%s = %+v, %v; want %v", op, d, err, target)
		}
	}
}

func TestTheAccessCasesHoldForRecords(t *testing.T) {
	w := newWorld(t)
	cases := []struct {
		name        string
		who         int64
		space       int64
		read, write bool
	}{
		{"own private space", w.alice, w.alicePrivate, true, true},
		{"another member's private space", w.bob, w.alicePrivate, false, false},
		{"an admin, another member's private space", w.owner, w.alicePrivate, false, false},
		{"editor", w.alice, w.shared, true, true},
		{"viewer", w.bob, w.shared, true, false},
		{"workspace member not in the shared space", w.mallory, w.shared, false, false},
		{"admin not in the shared space", w.admin2, w.shared, false, false},
		{"editor of an archived space", w.alice, w.archived, true, false},
		{"removed member, shared space", w.gone, w.shared, false, false},
		{"removed member, own private space", w.gone, w.gonePrivate, false, false},
		{"anyone, the removed member's private space", w.owner, w.gonePrivate, false, false},
		{"another workspace's shared space", w.alice, w.otherShared, false, false},
		{"another workspace's private space", w.owner, w.otherPrivate, false, false},
		{"another workspace's admin, this workspace's space", w.stranger, w.shared, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			col := w.collection(tc.space, 0, all)
			switch {
			case !tc.read:
				w.refused(t, tc.who, col, access.ErrNotFound)
			case tc.write:
				w.expect(t, tc.who, col, writes(all))
			default:
				w.expect(t, tc.who, col, reads(all))
			}
		})
	}
	t.Run("a space that doesn't exist", func(t *testing.T) {
		w.refused(t, w.owner, Collection{WorkspaceID: w.ws, SpaceID: 9999, Generation: 1, Scope: all}, access.ErrNotFound)
	})
}

func TestACollectionOfTheSpaceAlone(t *testing.T) {
	w := newWorld(t)
	cases := []struct {
		name  string
		who   int64
		space int64
		scope access.Scope
		want  want
	}{
		{"owner, all", w.alice, w.alicePrivate, all, writes(all)},
		{"owner, own", w.alice, w.alicePrivate, own, writes(all)},
		{"editor, all", w.alice, w.shared, all, writes(all)},
		{"editor, own", w.alice, w.shared, own, writes(own)},
		{"viewer, all", w.bob, w.shared, all, reads(all)},
		{"viewer, own", w.bob, w.shared, own, nothing()},
		{"archived space, editor, all", w.alice, w.archived, all, reads(all)},
		{"archived space, editor, own", w.alice, w.archived, own, reads(own)},
		{"archived space, viewer, all", w.bob, w.archived, all, reads(all)},
		{"archived space, viewer, own", w.bob, w.archived, own, nothing()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w.expect(t, tc.who, w.collection(tc.space, 0, tc.scope), tc.want)
		})
	}
}

func TestACollectionWithAnApp(t *testing.T) {
	w := newWorld(t)
	cases := []struct {
		name  string
		who   int64
		space int64
		app   int64
		scope access.Scope
		want  want
	}{
		{"reader, all", w.erin, w.shared, w.rolesApp, all, reads(all)},
		{"reader, own", w.erin, w.shared, w.rolesApp, own, reads(own)},
		{"user, all: the role's own scope is narrower", w.alice, w.shared, w.rolesApp, all, writes(own)},
		{"user, own", w.alice, w.shared, w.rolesApp, own, writes(own)},
		{"data_manager, all", w.carol, w.shared, w.rolesApp, all, writes(all)},
		{"data_manager, own: the collection's own scope is narrower", w.carol, w.shared, w.rolesApp, own, writes(own)},
		{"builder and publisher", w.frank, w.shared, w.rolesApp, all, nothing()},
		{"the app's default role for a member with none", w.gina, w.shared, w.rolesApp, all, reads(all)},
		{"no role and no default role", w.alice, w.shared, w.noDefaultApp, all, nothing()},
		{"a role under a viewer's grant", w.bob, w.shared, w.rolesApp, all, reads(own)},
		{"an app without roles, editor, all", w.alice, w.shared, w.openApp, all, writes(all)},
		{"an app without roles, editor, own", w.alice, w.shared, w.openApp, own, writes(own)},
		{"an app without roles, viewer, all", w.bob, w.shared, w.openApp, all, reads(all)},
		{"an app without roles, viewer, own", w.bob, w.shared, w.openApp, own, reads(own)},
		{"archived space, editor", w.alice, w.archived, w.archivedApp, all, reads(all)},
		{"archived space, editor, own", w.alice, w.archived, w.archivedApp, own, reads(own)},
		{"own private space", w.alice, w.alicePrivate, w.privateApp, own, writes(own)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w.expect(t, tc.who, w.collection(tc.space, tc.app, tc.scope), tc.want)
		})
	}
}

func TestOutsidersAreNotFound(t *testing.T) {
	w := newWorld(t)
	for _, app := range []int64{0, w.rolesApp} {
		col := w.collection(w.shared, app, all)
		for name, who := range map[string]int64{
			"workspace member not in the space": w.mallory,
			"admin not in the space":            w.admin2,
			"removed member":                    w.gone,
			"another workspace's admin":         w.stranger,
		} {
			t.Run(name, func(t *testing.T) {
				w.refused(t, who, col, access.ErrNotFound)
				if _, err := w.check.Check(context.Background(), who, col, List); errors.Is(err, access.ErrDisabled) {
					t.Errorf("an outsider is told the account is disabled: %v", err)
				}
			})
		}
		t.Run("disabled member", func(t *testing.T) {
			w.refused(t, w.dave, col, access.ErrDisabled)
			w.refused(t, w.dave, col, access.ErrNotFound)
		})
	}
}

func TestTheCollectionMustBeWhereItSays(t *testing.T) {
	w := newWorld(t)
	col := w.collection(w.shared, 0, all)

	moved := col
	moved.WorkspaceID = w.other
	w.refused(t, w.alice, moved, access.ErrNotFound)

	reused := col
	reused.Generation++
	w.refused(t, w.alice, reused, access.ErrNotFound)

	elsewhere := col
	elsewhere.AppID = w.otherApp
	w.refused(t, w.alice, elsewhere, access.ErrAppNotFound)

	other := col
	other.AppID = w.privateApp
	w.refused(t, w.alice, other, access.ErrAppNotFound)
}

func TestBadInputIsRefusedBeforeTheDatabase(t *testing.T) {
	w := newWorld(t)
	for _, scope := range []access.Scope{none, "", "some"} {
		if _, err := w.check.Check(context.Background(), w.alice, w.collection(w.shared, 0, scope), List); !errors.Is(err, ErrBadCollection) {
			t.Errorf("scope %q: %v, want ErrBadCollection", scope, err)
		}
	}
	if _, err := w.check.Check(context.Background(), w.alice, w.collection(w.shared, 0, all), "erase"); !errors.Is(err, ErrBadOp) {
		t.Errorf("an unknown op: %v, want ErrBadOp", err)
	}
}

func TestTheCheckInAWriteSeesItsTransaction(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	col := w.collection(w.shared, w.rolesApp, all)
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if d, err := w.check.CheckTx(ctx, tx, w.carol, col, Update); err != nil || d.Scope != all {
		t.Fatalf("before = %+v, %v", d, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE app_roles SET role = 'reader' WHERE app_id = ? AND user_id = ?`, w.rolesApp, w.carol); err != nil {
		t.Fatal(err)
	}
	if _, err := w.check.CheckTx(ctx, tx, w.carol, col, Update); !errors.Is(err, ErrForbidden) {
		t.Fatalf("after the role changed in the transaction: %v, want ErrForbidden", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, w.shared, w.carol); err != nil {
		t.Fatal(err)
	}
	if _, err := w.check.CheckTx(ctx, tx, w.carol, col, List); !errors.Is(err, access.ErrNotFound) {
		t.Fatalf("after leaving the space in the transaction: %v, want ErrNotFound", err)
	}
}

func TestSeesFollowsTheScope(t *testing.T) {
	mine := sql.NullInt64{Int64: 7, Valid: true}
	theirs := sql.NullInt64{Int64: 8, Valid: true}
	gone := sql.NullInt64{}
	cases := []struct {
		scope              access.Scope
		mine, theirs, gone bool
	}{
		{all, true, true, true},
		{own, true, false, false},
		{none, false, false, false},
	}
	for _, tc := range cases {
		d := Decision{UserID: 7, Scope: tc.scope}
		if d.Sees(mine) != tc.mine || d.Sees(theirs) != tc.theirs || d.Sees(gone) != tc.gone {
			t.Errorf("scope %s: sees mine, theirs, a deleted account's = %v, %v, %v", tc.scope, d.Sees(mine), d.Sees(theirs), d.Sees(gone))
		}
	}
}

func TestForAppGivesEachOperationTheScopeOfTheAppsRoles(t *testing.T) {
	for name, tc := range map[string]struct {
		acc  access.AppAccess
		want map[Op]access.Scope
	}{
		"a user who reads their own and submits": {
			access.AppAccess{ReadRecords: own, ModifyRecords: none, Submit: true},
			map[Op]access.Scope{List: own, Get: own, Create: own, Update: none, Delete: none},
		},
		"a manager who reads and changes all": {
			access.AppAccess{ReadRecords: all, ModifyRecords: all},
			map[Op]access.Scope{List: all, Get: all, Create: none, Update: all, Delete: all},
		},
		"a reader of all who changes their own": {
			access.AppAccess{ReadRecords: all, ModifyRecords: own, Submit: true},
			map[Op]access.Scope{List: all, Get: all, Create: own, Update: own, Delete: own},
		},
		"no role": {
			access.AppAccess{ReadRecords: none, ModifyRecords: none},
			map[Op]access.Scope{List: none, Get: none, Create: none, Update: none, Delete: none},
		},
	} {
		for _, op := range ops {
			d := ForApp(tc.acc, 7, op)
			if d.Scope != tc.want[op] || d.UserID != 7 {
				t.Errorf("%s, %s: %+v; want %s", name, op, d, tc.want[op])
			}
		}
	}
}

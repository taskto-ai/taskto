package agentpolicy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

type world struct {
	t      *testing.T
	db     *sql.DB
	svc    *Service
	ann    int64
	bob    int64
	ws     int64
	other  int64
	shared int64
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
	w := &world{t: t, db: d}
	w.svc = New(d).WithClock(func() time.Time { return time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC) })
	w.ann = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('ann@example.com', 'Ann', 'x') RETURNING id`)
	w.bob = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'Bob', 'x') RETURNING id`)
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	w.other = w.scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, w.ann)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.bob)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.other, w.bob)
	w.shared = w.space(w.ws, "Team")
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

func (w *world) space(workspace int64, name string) int64 {
	return w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', ?) RETURNING id`, workspace, name)
}

func (w *world) events() []map[string]any {
	w.t.Helper()
	rows, err := w.db.Query(`SELECT details FROM audit_events WHERE action = 'agent_policy_changed' ORDER BY id`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			w.t.Fatal(err)
		}
		var d map[string]any
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

func update(version int64, mod func(*Policy)) Update {
	p := Default()
	if mod != nil {
		mod(&p)
	}
	return Update{Version: &version, DeniedClasses: &p.DeniedClasses, AllowedModels: &p.AllowedModels,
		DenyPersonalProviders: &p.DenyPersonalProviders, DenyPersonalCLILogins: &p.DenyPersonalCLILogins, AllowAll: &p.AllowAll, DeniedSpaces: &p.DeniedSpaces}
}

func TestAWorkspaceWithNoRowHasNoPolicyAndAllowsEverything(t *testing.T) {
	w := newWorld(t)
	p, err := w.svc.Get(context.Background(), w.ws)
	if err != nil || p.Version != 0 || p.UpdatedAt != nil || !p.sameRules(Default()) {
		t.Fatalf("%+v, %v", p, err)
	}
	for _, req := range []Request{
		{Kind: KindToolCall, Class: "destructive"},
		{Kind: KindModelUse, Model: "x/y", Source: SourcePersonalCLI},
		{Kind: KindAllowAll},
		{Kind: KindSpaceAccess, Space: w.shared},
	} {
		req.Workspace = w.ws
		d, err := w.svc.Admit(context.Background(), req)
		if err != nil || !d.Allowed {
			t.Errorf("%+v = %+v, %v", req, d, err)
		}
	}
}

func TestSavingAPolicyBumpsTheVersionAndAdmitFollowsIt(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	saved, changed, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) {
		p.DeniedClasses = []string{"external", "destructive", "external"}
		p.AllowedModels = []string{"b/two", "a/one"}
		p.DenyPersonalProviders = true
		p.AllowAll = AllowAllNever
		p.DeniedSpaces = []int64{w.shared}
	}))
	if err != nil || !changed || saved.Version != 1 || saved.UpdatedAt == nil || *saved.UpdatedAt != "2026-12-18T10:00:00.000Z" {
		t.Fatalf("%+v %v %v", saved, changed, err)
	}
	if !slices.Equal(saved.DeniedClasses, []string{"destructive", "external"}) || !slices.Equal(saved.AllowedModels, []string{"a/one", "b/two"}) {
		t.Fatalf("lists are not sorted and unique: %+v", saved)
	}
	got, err := w.svc.Get(ctx, w.ws)
	if err != nil || got.Version != 1 || !got.sameRules(saved) || !slices.Equal(got.DeniedSpaces, []int64{w.shared}) {
		t.Fatalf("%+v, %v", got, err)
	}
	for req, want := range map[Request]Reason{
		{Kind: KindToolCall, Class: "destructive"}:                           ReasonToolClass,
		{Kind: KindToolCall, Class: "read"}:                                  "",
		{Kind: KindModelUse, Model: "a/one", Source: SourceWorkspace}:        "",
		{Kind: KindModelUse, Model: "c/three", Source: SourceWorkspace}:      ReasonModel,
		{Kind: KindModelUse, Model: "a/one", Source: SourcePersonalProvider}: ReasonPersonalProvider,
		{Kind: KindModelUse, Model: "a/one", Source: SourcePersonalCLI}:      "",
		{Kind: KindAllowAll}:                            ReasonAllowAll,
		{Kind: KindSpaceAccess, Space: w.shared}:        ReasonSpace,
		{Kind: KindSpaceAccess, Space: w.shared + 1000}: "",
	} {
		req.Workspace = w.ws
		d, err := w.svc.Admit(ctx, req)
		if err != nil || d.Allowed != (want == "") || d.Reason != want {
			t.Errorf("%+v = %+v, %v, want %q", req, d, err, want)
		}
	}
	if d, err := w.svc.Admit(ctx, Request{Workspace: w.other, Kind: KindAllowAll}); err != nil || !d.Allowed {
		t.Fatalf("another workspace's admit = %+v, %v", d, err)
	}
	if p, err := w.svc.Get(ctx, w.other); err != nil || p.Version != 0 {
		t.Fatalf("another workspace's policy = %+v, %v", p, err)
	}
}

func TestAStaleVersionIsRefusedWithTheCurrentPolicyAndChangesNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.AllowAll = AllowAllNever })); err != nil {
		t.Fatal(err)
	}
	_, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.DeniedClasses = []string{"read"} }))
	var stale *ChangedError
	if !errors.As(err, &stale) || stale.Current.Version != 1 || stale.Current.AllowAll != AllowAllNever {
		t.Fatalf("%v", err)
	}
	if p, _ := w.svc.Get(ctx, w.ws); p.Version != 1 || len(p.DeniedClasses) != 0 || len(w.events()) != 1 {
		t.Fatalf("%+v, %d events", p, len(w.events()))
	}
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(5, nil)); !errors.As(err, &stale) {
		t.Fatalf("a version ahead of the policy: %v", err)
	}
}

func TestSavingWhatIsAlreadyThereChangesNothingAndRecordsNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	p, changed, err := w.svc.Save(ctx, w.ws, w.ann, update(0, nil))
	if err != nil || changed || p.Version != 0 {
		t.Fatalf("%+v %v %v", p, changed, err)
	}
	if got := w.scalar(`SELECT count(*) FROM agent_policies`); got != 0 {
		t.Fatalf("%d rows for the default policy", got)
	}
	mod := func(p *Policy) { p.DeniedClasses = []string{"browser"} }
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, mod)); err != nil {
		t.Fatal(err)
	}
	p, changed, err = w.svc.Save(ctx, w.ws, w.ann, update(1, mod))
	if err != nil || changed || p.Version != 1 {
		t.Fatalf("%+v %v %v", p, changed, err)
	}
	if n := len(w.events()); n != 1 {
		t.Fatalf("%d events", n)
	}
	p, changed, err = w.svc.Save(ctx, w.ws, w.ann, update(1, nil))
	if err != nil || !changed || p.Version != 2 || len(p.DeniedClasses) != 0 {
		t.Fatalf("lifting the denial: %+v %v %v", p, changed, err)
	}
}

func TestOnlyAnAdminOfTheWorkspaceSaves(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for name, user := range map[string]int64{"a member": w.bob, "nobody": w.bob + 100} {
		_, _, err := w.svc.Save(ctx, w.ws, user, update(0, func(p *Policy) { p.AllowAll = AllowAllNever }))
		if !errors.Is(err, ErrNotAdmin) {
			t.Errorf("%s: %v", name, err)
		}
	}
	w.exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, w.ws, w.ann)
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.AllowAll = AllowAllNever })); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("a demoted admin: %v", err)
	}
	w.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, w.ws, w.ann)
	w.exec(`UPDATE users SET disabled_at = '2026-12-18T09:00:00.000Z' WHERE id = ?`, w.ann)
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.AllowAll = AllowAllNever })); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("a disabled admin: %v", err)
	}
	if got := w.scalar(`SELECT count(*) FROM agent_policies`) + int64(len(w.events())); got != 0 {
		t.Fatalf("%d rows or events after refusals", got)
	}
	if _, _, err := w.svc.Save(ctx, w.other, w.ann, update(0, func(p *Policy) { p.AllowAll = AllowAllNever })); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("an admin of another workspace: %v", err)
	}
}

func TestAnInvalidPolicyIsRefusedWithAReasonAndRecordsNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	foreign := w.space(w.other, "Elsewhere")
	private := w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, w.ws, w.bob)
	tooMany := make([]string, MaxModels+1)
	for i := range tooMany {
		tooMany[i] = "m" + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	cases := map[InvalidReason]func(*Policy){
		InvalidClass:         func(p *Policy) { p.DeniedClasses = []string{"magic"} },
		InvalidModel:         func(p *Policy) { p.AllowedModels = []string{"has space"} },
		InvalidTooManyModels: func(p *Policy) { p.AllowedModels = tooMany },
		InvalidAllowAll:      func(p *Policy) { p.AllowAll = "sometimes" },
		InvalidSpace:         func(p *Policy) { p.DeniedSpaces = []int64{foreign} },
	}
	for reason, mod := range cases {
		_, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, mod))
		var invalid *InvalidError
		if !errors.As(err, &invalid) || invalid.Reason != reason {
			t.Errorf("%s: %v", reason, err)
		} else if api := invalid.API(); api.Code != apierr.CodeAgentPolicyInvalid || api.Params["reason"] != string(reason) {
			t.Errorf("%s: %+v", reason, api)
		}
	}
	for name, id := range map[string]int64{"a private space": private, "a space that does not exist": 99999, "zero": 0, "negative": -1} {
		_, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.DeniedSpaces = []int64{id} }))
		var invalid *InvalidError
		if !errors.As(err, &invalid) || invalid.Reason != InvalidSpace {
			t.Errorf("%s: %v", name, err)
		}
	}
	version := int64(0)
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, Update{Version: &version}); err == nil {
		t.Fatal("a body with fields missing was saved")
	}
	if got := w.scalar(`SELECT count(*) FROM agent_policies`) + int64(len(w.events())); got != 0 {
		t.Fatalf("%d rows or events after refusals", got)
	}
}

func TestEveryChangeIsAuditedInTheSameTransactionWithClosedDetails(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) {
		p.DeniedClasses = []string{"destructive", "browser"}
		p.AllowedModels = []string{"secret-looking/model-name"}
		p.AllowAll = AllowAllNever
		p.DeniedSpaces = []int64{w.shared}
	})); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(1, func(p *Policy) {
		p.DeniedClasses = []string{"destructive", "browser"}
		p.AllowedModels = []string{"secret-looking/model-name"}
		p.DenyPersonalCLILogins = true
		p.AllowAll = AllowAllNever
		p.DeniedSpaces = []int64{w.shared}
	})); err != nil {
		t.Fatal(err)
	}
	events := w.events()
	if len(events) != 2 {
		t.Fatalf("%d events", len(events))
	}
	first, _ := json.Marshal(events[0])
	second, _ := json.Marshal(events[1])
	if string(first) != `{"allow_all":"never","allowed_models":1,"denied_classes":["browser","destructive"],"denied_spaces":1,"fields":["denied_classes","allowed_models","allow_all","denied_spaces"],"version":1}` {
		t.Fatalf("first = %s", first)
	}
	if string(second) != `{"deny_personal_cli_logins":true,"fields":["deny_personal_cli_logins"],"version":2}` {
		t.Fatalf("second = %s", second)
	}
	var actor, target int64
	var kind string
	if err := w.db.QueryRow(`SELECT actor_id, target_type, target_id FROM audit_events WHERE action = 'agent_policy_changed' ORDER BY id LIMIT 1`).Scan(&actor, &kind, &target); err != nil {
		t.Fatal(err)
	}
	if actor != w.ann || kind != "workspace" || target != w.ws {
		t.Fatalf("%d %s %d", actor, kind, target)
	}
}

func TestADeniedSpaceIsNotTakenForAnotherSpaceThatHasItsID(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	gone := w.space(w.ws, "Gone")
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.DeniedSpaces = []int64{gone} })); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM spaces WHERE id = ?`, gone)
	reborn := w.space(w.ws, "Reborn")
	if reborn != gone {
		t.Skipf("SQLite gave the new space id %d, not %d: nothing to tell apart", reborn, gone)
	}
	d, err := w.svc.Admit(ctx, Request{Workspace: w.ws, Kind: KindSpaceAccess, Space: reborn})
	if err != nil || !d.Allowed {
		t.Fatalf("the new space is denied: %+v, %v", d, err)
	}
	p, err := w.svc.Get(ctx, w.ws)
	if err != nil || len(p.DeniedSpaces) != 0 {
		t.Fatalf("%+v, %v", p, err)
	}
}

func TestAdmitRefusesARequestOutsideTheClosedKinds(t *testing.T) {
	w := newWorld(t)
	if d, err := w.svc.Admit(context.Background(), Request{Workspace: w.ws, Kind: "chat"}); !errors.Is(err, ErrInvalidRequest) || d.Allowed {
		t.Fatalf("%+v, %v", d, err)
	}
	if d, err := w.svc.Admit(context.Background(), Request{Workspace: w.ws, Kind: KindSpaceAccess}); !errors.Is(err, ErrInvalidRequest) || d.Allowed {
		t.Fatalf("%+v, %v", d, err)
	}
}

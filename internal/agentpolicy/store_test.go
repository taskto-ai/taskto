package agentpolicy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/providers"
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

func (w *world) ref(space int64) SpaceRef {
	w.t.Helper()
	return SpaceRef{ID: space, Generation: w.scalar(`SELECT generation FROM spaces WHERE id = ?`, space)}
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
	return Update{Version: &version, DeniedClasses: &p.DeniedClasses, ApprovalClasses: &p.ApprovalClasses, AllowedModels: &p.AllowedModels,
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
		p.DeniedSpaces = []SpaceRef{w.ref(w.shared)}
	}))
	if err != nil || !changed || saved.Version != 1 || saved.UpdatedAt == nil || *saved.UpdatedAt != "2026-12-18T10:00:00.000Z" {
		t.Fatalf("%+v %v %v", saved, changed, err)
	}
	if !slices.Equal(saved.DeniedClasses, []string{"destructive", "external"}) || !slices.Equal(saved.AllowedModels, []string{"a/one", "b/two"}) {
		t.Fatalf("lists are not sorted and unique: %+v", saved)
	}
	got, err := w.svc.Get(ctx, w.ws)
	if err != nil || got.Version != 1 || !got.sameRules(saved) || !slices.Equal(got.DeniedSpaces, []SpaceRef{w.ref(w.shared)}) {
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
		InvalidModel:         func(p *Policy) { p.AllowedModels = []string{"bad\x00name"} },
		InvalidTooManyModels: func(p *Policy) { p.AllowedModels = tooMany },
		InvalidAllowAll:      func(p *Policy) { p.AllowAll = "sometimes" },
		InvalidSpace:         func(p *Policy) { p.DeniedSpaces = []SpaceRef{w.ref(foreign)} },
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
		_, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.DeniedSpaces = []SpaceRef{{ID: id, Generation: 1}} }))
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
		p.DeniedSpaces = []SpaceRef{w.ref(w.shared)}
	})); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(1, func(p *Policy) {
		p.DeniedClasses = []string{"destructive", "browser"}
		p.AllowedModels = []string{"secret-looking/model-name"}
		p.DenyPersonalCLILogins = true
		p.AllowAll = AllowAllNever
		p.DeniedSpaces = []SpaceRef{w.ref(w.shared)}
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
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.DeniedSpaces = []SpaceRef{w.ref(gone)} })); err != nil {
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

func (w *world) invalid(in Update, reason InvalidReason) {
	w.t.Helper()
	_, _, err := w.svc.Save(context.Background(), w.ws, w.ann, in)
	var invalid *InvalidError
	if !errors.As(err, &invalid) || invalid.Reason != reason {
		w.t.Fatalf("want %s, got %v", reason, err)
	}
}

func escapedModels(n int) []string {
	alphabet := []rune{'<', '>', '&', '\u2028', '\u2029'}
	out := make([]string, n)
	for i := range out {
		runes := slices.Repeat([]rune{'<'}, providers.MaxModelUnits)
		for d, k := 0, i; k > 0; d, k = d+1, k/len(alphabet) {
			runes[d] = alphabet[k%len(alphabet)]
		}
		out[i] = string(runes)
	}
	return out
}

func TestEveryLimitOfAPolicyIsInclusiveAndTheNextValueIsRefused(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	models := func(n int, name func(int) string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = name(i)
		}
		return out
	}
	numbered := func(i int) string { return fmt.Sprintf("m%03d", i) }
	w.invalid(update(0, func(p *Policy) { p.AllowedModels = models(MaxModels+1, numbered) }), InvalidTooManyModels)
	w.invalid(update(0, func(p *Policy) { p.AllowedModels = []string{strings.Repeat("m", providers.MaxModelUnits+1)} }), InvalidModel)
	w.invalid(update(0, func(p *Policy) { p.AllowedModels = []string{strings.Repeat("\U0001F600", providers.MaxModelUnits/2+1)} }), InvalidModel)
	w.invalid(update(0, func(p *Policy) { p.AllowedModels = []string{""} }), InvalidModel)
	w.invalid(update(0, func(p *Policy) { p.AllowedModels = []string{"a\xffb"} }), InvalidModel)
	w.invalid(update(0, func(p *Policy) { p.AllowedModels = []string{"a\x7fb"} }), InvalidModel)
	w.invalid(update(0, func(p *Policy) {
		p.DeniedSpaces = fakeRefs(MaxSpaces + 1)
	}), InvalidTooManySpaces)
	w.invalid(update(0, func(p *Policy) { p.DeniedSpaces = []SpaceRef{{ID: w.shared, Generation: 0}} }), InvalidSpace)
	ref := w.ref(w.shared)
	w.invalid(update(0, func(p *Policy) { p.DeniedSpaces = []SpaceRef{ref, {ID: ref.ID, Generation: ref.Generation + 1}} }), InvalidSpace)
	negative := int64(-1)
	in := update(0, nil)
	in.Version = &negative
	w.invalid(in, InvalidVersion)
	if got := w.scalar(`SELECT count(*) FROM agent_policies`) + int64(len(w.events())); got != 0 {
		t.Fatalf("%d rows or events after refusals", got)
	}

	spaces := []SpaceRef{ref}
	for i := 1; i < MaxSpaces; i++ {
		spaces = append(spaces, w.ref(w.space(w.ws, fmt.Sprintf("Team %d", i))))
	}
	atTheLimit := append(
		models(MaxModels-3, numbered),
		strings.Repeat("m", providers.MaxModelUnits),
		strings.Repeat("\U0001F600", providers.MaxModelUnits/2),
		"a model with spaces",
	)
	saved, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.AllowedModels = atTheLimit; p.DeniedSpaces = spaces }))
	if err != nil || len(saved.AllowedModels) != MaxModels || len(saved.DeniedSpaces) != MaxSpaces {
		t.Fatalf("%d models, %d spaces: %v", len(saved.AllowedModels), len(saved.DeniedSpaces), err)
	}
}

func fakeRefs(n int) []SpaceRef {
	out := make([]SpaceRef, n)
	for i := range out {
		out[i] = SpaceRef{ID: int64(i + 1), Generation: int64(i + 1)}
	}
	return out
}

func TestTheLongestValidModelListIsStoredAndNeverFailsTheColumnCheck(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	longest := escapedModels(MaxModels)
	for _, name := range longest {
		if !providers.ValidModelID(name) {
			t.Fatal("the worst case is not a valid model name")
		}
	}
	saved, changed, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.AllowedModels = longest }))
	if err != nil || !changed || len(saved.AllowedModels) != MaxModels {
		t.Fatalf("%v %v", changed, err)
	}
	if got := w.scalar(`SELECT length(allowed_models) FROM agent_policies`); got != 307801 {
		t.Fatalf("the longest stored list is %d characters, not what migration 0311 allows", got)
	}
	got, err := w.svc.Get(ctx, w.ws)
	if err != nil || !slices.Equal(got.AllowedModels, saved.AllowedModels) {
		t.Fatalf("%v", err)
	}
	if _, err := w.db.Exec(`UPDATE agent_policies SET allowed_models = ?`, "["+strings.Repeat("0,", 153900)+"0]"); err == nil {
		t.Fatal("the column check allows more than the longest valid list")
	}
}

func TestAnAdmitThatCannotReadThePolicyRefusesAndNeverAllows(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.AllowAll = AllowAllNever })); err != nil {
		t.Fatal(err)
	}
	w.exec(`DROP TABLE agent_policies`)
	for _, req := range []Request{
		{Kind: KindToolCall, Class: "read"},
		{Kind: KindModelUse, Model: "a", Source: SourceServer},
		{Kind: KindAllowAll},
		{Kind: KindSpaceAccess, Space: w.shared},
	} {
		req.Workspace = w.ws
		d, err := w.svc.Admit(ctx, req)
		if err == nil || d.Allowed || d.Reason != "" {
			t.Errorf("%+v = %+v, %v", req, d, err)
		}
	}
	if _, err := w.svc.Get(ctx, w.ws); err == nil {
		t.Fatal("Get answered with no table")
	}
}

func TestAnAuditInsertThatFailsRollsTheWholeChangeBack(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.DeniedClasses = []string{"read"} })); err != nil {
		t.Fatal(err)
	}
	w.exec(`CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'audit is down'); END`)
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(1, func(p *Policy) { p.DeniedClasses = []string{"write"} })); err == nil {
		t.Fatal("a change with no audit row was saved")
	}
	got, err := w.svc.Get(ctx, w.ws)
	if err != nil || got.Version != 1 || !slices.Equal(got.DeniedClasses, []string{"read"}) {
		t.Fatalf("%+v, %v", got, err)
	}
	w.exec(`DROP TRIGGER refuse_audit`)
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(1, func(p *Policy) { p.DeniedClasses = []string{"write"} })); err != nil {
		t.Fatalf("the same change after the audit is back: %v", err)
	}
}

func TestAReplacementSpaceIsNotDeniedByAnEditorThatOpenedBeforeItsIDWasReused(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	gone := w.space(w.ws, "Gone")
	old := w.ref(gone)
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.AllowAll = AllowAllNever })); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM spaces WHERE id = ?`, gone)
	reborn := w.space(w.ws, "Reborn")
	if reborn != gone {
		t.Skipf("SQLite gave the new space id %d, not %d: nothing to tell apart", reborn, gone)
	}
	w.invalid(update(1, func(p *Policy) { p.AllowAll = AllowAllNever; p.DeniedSpaces = []SpaceRef{old} }), InvalidSpaceChanged)
	if d, err := w.svc.Admit(ctx, Request{Workspace: w.ws, Kind: KindSpaceAccess, Space: reborn}); err != nil || !d.Allowed {
		t.Fatalf("the replacement space is denied: %+v, %v", d, err)
	}
	if got := w.scalar(`SELECT version FROM agent_policies`) + int64(len(w.events())); got != 2 {
		t.Fatalf("a refused save changed the policy: %d", got)
	}
	saved, _, err := w.svc.Save(ctx, w.ws, w.ann, update(1, func(p *Policy) { p.AllowAll = AllowAllNever; p.DeniedSpaces = []SpaceRef{w.ref(reborn)} }))
	if err != nil || len(saved.DeniedSpaces) != 1 || saved.DeniedSpaces[0] != w.ref(reborn) {
		t.Fatalf("%+v, %v", saved, err)
	}
}

func TestAPolicyIsReadAsOneSnapshotWhileItIsBeingWritten(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	second := w.space(w.ws, "Second")
	states := [2]struct {
		class string
		space SpaceRef
	}{{"read", w.ref(w.shared)}, {"write", w.ref(second)}}
	const rounds = 150
	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(done)
		for v := int64(0); v < rounds; v++ {
			st := states[v%2]
			if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(v, func(p *Policy) {
				p.DeniedClasses = []string{st.class}
				p.DeniedSpaces = []SpaceRef{st.space}
			})); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	reads := 0
	for stop := false; !stop; {
		select {
		case <-done:
			stop = true
		default:
		}
		got, err := w.svc.Get(ctx, w.ws)
		if err != nil {
			t.Fatal(err)
		}
		reads++
		if got.Version == 0 {
			continue
		}
		want := states[(got.Version-1)%2]
		if !slices.Equal(got.DeniedClasses, []string{want.class}) || !slices.Equal(got.DeniedSpaces, []SpaceRef{want.space}) {
			t.Fatalf("version %d with %v and %v: a policy that never existed", got.Version, got.DeniedClasses, got.DeniedSpaces)
		}
	}
	wg.Wait()
	if reads < 5 {
		t.Fatalf("only %d reads overlapped the writes", reads)
	}
}

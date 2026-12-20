package budgets

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/usage"
)

func (w *world) group(ws int64, name string) int64 {
	w.t.Helper()
	return w.scalar(`INSERT INTO scim_groups (workspace_id, display_name) VALUES (?, ?) RETURNING id`, ws, name)
}

func groupAudits(w *world) int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_group_budget_changed'`)
}

func apiCode(t *testing.T, err error) apierr.Code {
	t.Helper()
	var api *apierr.Error
	if !errors.As(err, &api) {
		t.Fatalf("err = %v, want an API error", err)
	}
	return api.Code
}

func TestAGroupCapChangesNoAdmissionAndNoEffectiveCap(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	group := w.group(w.ws, "Sales")
	w.exec(`INSERT INTO scim_group_members (group_id, user_id) VALUES (?, ?)`, group, w.bob)
	w.spent(w.ws, w.bob, "2026-12-10", "ws1-openai", "big", usage.FundingWorkspaceKey, 5_000_000)
	if err := w.svc.SetCap(ctx, w.ws, w.ann, nil, "100"); err != nil {
		t.Fatal(err)
	}
	before, err := w.svc.Overview(ctx, w.ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, amount := range []string{"0", "1", "1000000"} {
		if err := w.svc.SetGroupCap(ctx, w.ws, w.ann, group, amount); err != nil {
			t.Fatal(err)
		}
		res, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
		if err != nil {
			t.Fatalf("a group cap of %s refused a turn: %v", amount, err)
		}
		res.Release(ctx)
		after, err := w.svc.Overview(ctx, w.ws)
		if err != nil {
			t.Fatal(err)
		}
		if len(after.People) != len(before.People) {
			t.Fatalf("people = %d, want %d", len(after.People), len(before.People))
		}
		for i := range after.People {
			if *after.People[i].EffectiveCap != *before.People[i].EffectiveCap {
				t.Fatalf("%s's effective cap = %s, want %s", after.People[i].Name, *after.People[i].EffectiveCap, *before.People[i].EffectiveCap)
			}
		}
	}
	if err := w.svc.ClearGroupCap(ctx, w.ws, w.ann, group); err != nil {
		t.Fatal(err)
	}
	if res, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey)); err != nil {
		t.Fatal(err)
	} else {
		res.Release(ctx)
	}
}

func TestOnlyAnAdminOfTheWorkspaceChangesAGroupCapAndARefusalRecordsNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	group := w.group(w.ws, "Sales")
	foreign := w.group(w.other, "Support")
	stranger := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('eve@example.com', 'Eve', 'x') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.other, stranger)
	cases := map[string]struct {
		run  func() error
		want apierr.Code
	}{
		"a member":           {func() error { return w.svc.SetGroupCap(ctx, w.ws, w.bob, group, "5") }, apierr.CodeAdminOnly},
		"a member clearing":  {func() error { return w.svc.ClearGroupCap(ctx, w.ws, w.bob, group) }, apierr.CodeAdminOnly},
		"an admin elsewhere": {func() error { return w.svc.SetGroupCap(ctx, w.ws, stranger, group, "5") }, apierr.CodeAdminOnly},
		"a foreign group":    {func() error { return w.svc.SetGroupCap(ctx, w.ws, w.ann, foreign, "5") }, apierr.CodeSCIMGroupNotFound},
		"a missing group":    {func() error { return w.svc.SetGroupCap(ctx, w.ws, w.ann, 9999, "5") }, apierr.CodeSCIMGroupNotFound},
		"a foreign clear":    {func() error { return w.svc.ClearGroupCap(ctx, w.ws, w.ann, foreign) }, apierr.CodeSCIMGroupNotFound},
		"a bad amount":       {func() error { return w.svc.SetGroupCap(ctx, w.ws, w.ann, group, "ten") }, apierr.CodeBudgetCapInvalid},
		"too large":          {func() error { return w.svc.SetGroupCap(ctx, w.ws, w.ann, group, "1000001") }, apierr.CodeBudgetCapInvalid},
		"too many decimals":  {func() error { return w.svc.SetGroupCap(ctx, w.ws, w.ann, group, "1.0000001") }, apierr.CodeBudgetCapInvalid},
	}
	for name, c := range cases {
		if got := apiCode(t, c.run()); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	w.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.ann)
	if got := apiCode(t, w.svc.SetGroupCap(ctx, w.ws, w.ann, group, "5")); got != apierr.CodeAdminOnly {
		t.Errorf("a disabled admin: %s, want admin_only", got)
	}
	if got := w.scalar(`SELECT count(*) FROM usage_group_budgets`); got != 0 || groupAudits(w) != 0 {
		t.Errorf("%d caps and %d audit rows after refusals", got, groupAudits(w))
	}
}

func TestAGroupCapNeedsAPriceTable(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO workspaces (name) VALUES ('Three')`)
	third := w.scalar(`SELECT max(id) FROM workspaces`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, third, w.ann)
	group := w.group(third, "Sales")
	if got := apiCode(t, w.svc.SetGroupCap(context.Background(), third, w.ann, group, "5")); got != apierr.CodeBudgetNoPrices {
		t.Errorf("code = %s, want budget_no_prices", got)
	}
	if groupAudits(w) != 0 || w.scalar(`SELECT count(*) FROM usage_group_budgets`) != 0 {
		t.Error("a refused cap left a row")
	}
}

func TestAGroupCapIsBoundToItsGroupsWorkspaceAndGoesWithTheGroupAndTheWorkspace(t *testing.T) {
	w := newWorld(t)
	group := w.group(w.ws, "Sales")
	if _, err := w.db.Exec(`INSERT INTO usage_group_budgets (group_id, workspace_id, cap_micro) VALUES (?, ?, 1)`, group, w.other); err == nil {
		t.Error("a cap row named a group of another workspace")
	}
	for _, micro := range []int64{-1, 1_000_000_000_001} {
		if _, err := w.db.Exec(`INSERT INTO usage_group_budgets (group_id, workspace_id, cap_micro) VALUES (?, ?, ?)`, group, w.ws, micro); err == nil {
			t.Errorf("a cap of %d micro was stored", micro)
		}
	}
	ctx := context.Background()
	if err := w.svc.SetGroupCap(ctx, w.ws, w.ann, group, "5"); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM scim_groups WHERE id = ?`, group)
	if got := w.scalar(`SELECT count(*) FROM usage_group_budgets`); got != 0 {
		t.Errorf("%d caps left after the group was deleted", got)
	}
	again := w.group(w.ws, "Support")
	if err := w.svc.SetGroupCap(ctx, w.ws, w.ann, again, "5"); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.ws)
	if got := w.scalar(`SELECT count(*) FROM usage_group_budgets`); got != 0 {
		t.Errorf("%d caps left after the workspace was deleted", got)
	}
}

func TestGroupCapListsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	empty, err := w.svc.GroupCaps(context.Background(), w.ws)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, empty)
}

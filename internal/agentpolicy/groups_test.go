package agentpolicy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func (w *world) group(workspace int64, name string, members ...int64) int64 {
	w.t.Helper()
	id := w.scalar(`INSERT INTO scim_groups (workspace_id, display_name) VALUES (?, ?) RETURNING id`, workspace, name)
	for _, m := range members {
		w.exec(`INSERT INTO scim_group_members (group_id, user_id) VALUES (?, ?)`, id, m)
	}
	return id
}

func (w *world) groupList(group int64, models ...string) {
	w.t.Helper()
	if models == nil {
		models = []string{}
	}
	if _, _, err := w.svc.SetGroupModels(context.Background(), w.ws, w.ann, group, GroupUpdate{Models: &models}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) workspaceList(models ...string) {
	w.t.Helper()
	p, err := w.svc.Get(context.Background(), w.ws)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, _, err := w.svc.Save(context.Background(), w.ws, w.ann, update(p.Version, func(q *Policy) { q.AllowedModels = models })); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) allowed(user int64, model string) bool {
	w.t.Helper()
	return w.allowedIn(w.ws, user, model)
}

func (w *world) allowedIn(workspace, user int64, model string) bool {
	w.t.Helper()
	d, err := w.svc.Admit(context.Background(), Request{Workspace: workspace, Kind: KindModelUse, Model: model, Source: SourceServer, User: user})
	if err != nil {
		w.t.Fatal(err)
	}
	if !d.Allowed && d.Reason != ReasonModel {
		w.t.Fatalf("%s refused for %v", model, d.Reason)
	}
	return d.Allowed
}

func (w *world) groupEvents() []map[string]any {
	w.t.Helper()
	rows, err := w.db.Query(`SELECT details FROM audit_events WHERE action = 'agent_policy_group_changed' ORDER BY id`)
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

func TestAGroupListNarrowsTheWorkspaceListForItsPeopleOnly(t *testing.T) {
	w := newWorld(t)
	w.workspaceList("a/1", "a/2", "a/3")
	g := w.group(w.ws, "Team", w.bob)
	w.groupList(g, "a/1", "a/2")
	for model, want := range map[string]bool{"a/1": true, "a/2": true, "a/3": false, "z/9": false} {
		if got := w.allowed(w.bob, model); got != want {
			t.Errorf("bob %s = %v, want %v", model, got, want)
		}
	}
	for model, want := range map[string]bool{"a/1": true, "a/3": true, "z/9": false} {
		if got := w.allowed(w.ann, model); got != want {
			t.Errorf("ann (no group) %s = %v, want %v", model, got, want)
		}
		if got := w.allowed(0, model); got != want {
			t.Errorf("no user %s = %v, want %v", model, got, want)
		}
	}
}

func TestAGroupListNeverWidensTheWorkspaceList(t *testing.T) {
	w := newWorld(t)
	w.workspaceList("a/1")
	w.groupList(w.group(w.ws, "Team", w.bob), "a/1", "a/2", "b/7")
	for model, want := range map[string]bool{"a/1": true, "a/2": false, "b/7": false} {
		if got := w.allowed(w.bob, model); got != want {
			t.Errorf("%s = %v, want %v", model, got, want)
		}
	}
}

func TestWithNoWorkspaceListAGroupListStillNarrows(t *testing.T) {
	w := newWorld(t)
	w.groupList(w.group(w.ws, "Team", w.bob), "a/1")
	if !w.allowed(w.bob, "a/1") || w.allowed(w.bob, "a/2") {
		t.Fatal("the group's list should be the only one that counts")
	}
	if !w.allowed(w.ann, "a/2") {
		t.Fatal("a person in no group is limited by nothing")
	}
}

func TestAPersonInTwoGroupsGetsTheUnionClippedByTheWorkspaceList(t *testing.T) {
	w := newWorld(t)
	w.workspaceList("a/1", "a/2", "a/3")
	w.groupList(w.group(w.ws, "One", w.bob), "a/1")
	w.groupList(w.group(w.ws, "Two", w.bob), "a/2", "b/9")
	for model, want := range map[string]bool{"a/1": true, "a/2": true, "a/3": false, "b/9": false} {
		if got := w.allowed(w.bob, model); got != want {
			t.Errorf("%s = %v, want %v", model, got, want)
		}
	}
}

func TestAGroupWithAnEmptyListSaysNothingAndWidensNoOther(t *testing.T) {
	w := newWorld(t)
	w.workspaceList("a/1", "a/2")
	silent := w.group(w.ws, "Silent", w.bob)
	w.groupList(silent)
	if !w.allowed(w.bob, "a/2") {
		t.Fatal("a group with no list limited a person")
	}
	w.groupList(w.group(w.ws, "Narrow", w.bob), "a/1")
	if w.allowed(w.bob, "a/2") || !w.allowed(w.bob, "a/1") {
		t.Fatal("an empty list widened another group's list")
	}
	if w.scalar(`SELECT count(*) FROM agent_policy_group_models WHERE group_id = ?`, silent) != 0 {
		t.Fatal("an empty list was stored")
	}
}

func TestLeavingAGroupOrDeletingItEndsTheLimitAtTheNextCall(t *testing.T) {
	w := newWorld(t)
	g := w.group(w.ws, "Team", w.bob)
	w.groupList(g, "a/1")
	if w.allowed(w.bob, "a/2") {
		t.Fatal("limited person allowed")
	}
	w.exec(`DELETE FROM scim_group_members WHERE group_id = ? AND user_id = ?`, g, w.bob)
	if !w.allowed(w.bob, "a/2") {
		t.Fatal("a person who left the group is still limited")
	}
	w.exec(`INSERT INTO scim_group_members (group_id, user_id) VALUES (?, ?)`, g, w.bob)
	if w.allowed(w.bob, "a/2") {
		t.Fatal("joining again should limit again")
	}
	w.exec(`DELETE FROM scim_groups WHERE id = ?`, g)
	if !w.allowed(w.bob, "a/2") {
		t.Fatal("a deleted group still limits")
	}
	if n := w.scalar(`SELECT count(*) FROM agent_policy_group_models`); n != 0 {
		t.Fatalf("%d list rows outlived their group", n)
	}
}

func TestAGroupOfAnotherWorkspaceNeverAppliesToAPersonWhoBelongsToBoth(t *testing.T) {
	w := newWorld(t)
	_, err := w.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.other, w.ann)
	if err != nil {
		t.Fatal(err)
	}
	g := w.group(w.other, "Elsewhere", w.bob)
	if _, _, err := w.svc.SetGroupModels(context.Background(), w.other, w.bob, g, GroupUpdate{Models: &[]string{"a/1"}}); err != nil {
		t.Fatal(err)
	}
	if !w.allowedIn(w.ws, w.bob, "a/2") {
		t.Fatal("another workspace's group limited this workspace")
	}
	if w.allowedIn(w.other, w.bob, "a/2") || !w.allowedIn(w.other, w.bob, "a/1") {
		t.Fatal("the group does not apply in its own workspace")
	}
}

func TestAPersonWhoIsNoLongerAMemberIsNotLimitedByTheWorkspacesGroups(t *testing.T) {
	w := newWorld(t)
	g := w.group(w.ws, "Team", w.bob)
	w.groupList(g, "a/1")
	w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob)
	if !w.allowed(w.bob, "a/2") {
		t.Fatal("a non-member was limited by the workspace's group")
	}
}

func TestAGroupGrantsNothingTheWorkspacePolicyRefuses(t *testing.T) {
	w := newWorld(t)
	w.workspaceList("a/1", "a/2")
	w.groupList(w.group(w.ws, "One", w.bob), "a/1")
	w.groupList(w.group(w.ws, "Two", w.bob), "a/2")
	models := []string{"a/1", "a/2", "a/3", "b/1"}
	for _, user := range []int64{0, w.ann, w.bob} {
		for _, m := range models {
			with := w.allowed(user, m)
			base := w.allowed(0, m)
			if with && !base {
				t.Errorf("user %d: %s allowed by a group but not by the workspace", user, m)
			}
		}
	}
}

func TestADenialForAGroupListHasTheClosedModelReason(t *testing.T) {
	w := newWorld(t)
	w.groupList(w.group(w.ws, "Team", w.bob), "a/1")
	d, err := w.svc.Admit(context.Background(), Request{Workspace: w.ws, Kind: KindModelUse, Model: "a/2", Source: SourceServer, User: w.bob})
	if err != nil || d.Allowed || d.Reason != ReasonModel {
		t.Fatalf("%+v, %v", d, err)
	}
}

func TestOtherKindsOfRequestIgnoreGroupLists(t *testing.T) {
	w := newWorld(t)
	w.groupList(w.group(w.ws, "Team", w.bob), "a/1")
	d, err := w.svc.Admit(context.Background(), Request{Workspace: w.ws, Kind: KindToolCall, Class: "read", User: w.bob})
	if err != nil || !d.Allowed {
		t.Fatalf("%+v, %v", d, err)
	}
}

func TestAGroupListThatCannotBeReadRefuses(t *testing.T) {
	w := newWorld(t)
	w.exec(`DROP TABLE agent_policy_group_models`)
	d, err := w.svc.Admit(context.Background(), Request{Workspace: w.ws, Kind: KindModelUse, Model: "a/1", Source: SourceServer, User: w.bob})
	if err == nil || d.Allowed {
		t.Fatalf("%+v, %v", d, err)
	}
}

func TestSavingAGroupListChecksTheListAndTheCaller(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	g := w.group(w.ws, "Team", w.bob)
	long := make([]string, MaxModels+1)
	for i := range long {
		long[i] = fmt.Sprintf("a/%d", i)
	}
	for name, tc := range map[string]struct {
		in     GroupUpdate
		reason InvalidReason
	}{
		"missing":  {GroupUpdate{}, InvalidMissingField},
		"empty id": {GroupUpdate{Models: &[]string{""}}, InvalidModel},
		"control":  {GroupUpdate{Models: &[]string{"a/\n"}}, InvalidModel},
		"too long": {GroupUpdate{Models: &[]string{strings.Repeat("x", 257)}}, InvalidModel},
		"too many": {GroupUpdate{Models: &long}, InvalidTooManyModels},
	} {
		_, _, err := w.svc.SetGroupModels(ctx, w.ws, w.ann, g, tc.in)
		var invalid *InvalidError
		if !errors.As(err, &invalid) || invalid.Reason != tc.reason {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := w.svc.SetGroupModels(ctx, w.ws, w.bob, g, GroupUpdate{Models: &[]string{"a/1"}}); !errors.Is(err, ErrNotAdmin) {
		t.Errorf("a member: %v", err)
	}
	if _, _, err := w.svc.SetGroupModels(ctx, w.ws, w.ann, g+100, GroupUpdate{Models: &[]string{"a/1"}}); !errors.Is(err, ErrGroupNotFound) {
		t.Errorf("a missing group: %v", err)
	}
	foreign := w.group(w.other, "Elsewhere")
	if _, _, err := w.svc.SetGroupModels(ctx, w.ws, w.ann, foreign, GroupUpdate{Models: &[]string{"a/1"}}); !errors.Is(err, ErrGroupNotFound) {
		t.Errorf("another workspace's group: %v", err)
	}
	if _, _, err := w.svc.ClearGroupModels(ctx, w.ws, w.ann, foreign); !errors.Is(err, ErrGroupNotFound) {
		t.Errorf("clearing another workspace's group: %v", err)
	}
	if got := w.groupEvents(); len(got) != 0 {
		t.Fatalf("refused requests recorded %v", got)
	}
	if w.scalar(`SELECT count(*) FROM agent_policy_group_models`) != 0 {
		t.Fatal("a refused request stored a list")
	}
}

func TestAGroupListChangeIsAuditedOnceWithClosedDetailsAndNotWhenNothingChanges(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	g := w.group(w.ws, "Secret team name", w.bob)
	saved, changed, err := w.svc.SetGroupModels(ctx, w.ws, w.ann, g, GroupUpdate{Models: &[]string{"b/2", "a/1", "a/1"}})
	if err != nil || !changed || !slices.Equal(saved.Models, []string{"a/1", "b/2"}) || saved.Name != "Secret team name" || saved.Members != 1 {
		t.Fatalf("%+v %v %v", saved, changed, err)
	}
	if _, changed, err := w.svc.SetGroupModels(ctx, w.ws, w.ann, g, GroupUpdate{Models: &[]string{"a/1", "b/2"}}); err != nil || changed {
		t.Fatalf("saving the same list: %v %v", changed, err)
	}
	if _, changed, err := w.svc.ClearGroupModels(ctx, w.ws, w.ann, g); err != nil || !changed {
		t.Fatalf("clearing: %v %v", changed, err)
	}
	if _, changed, err := w.svc.ClearGroupModels(ctx, w.ws, w.ann, g); err != nil || changed {
		t.Fatalf("clearing twice: %v %v", changed, err)
	}
	got := w.groupEvents()
	if len(got) != 2 || got[0]["models"] != float64(2) || got[0]["cleared"] != false || got[1]["models"] != float64(0) || got[1]["cleared"] != true {
		t.Fatalf("events = %v", got)
	}
	var raw, target string
	if err := w.db.QueryRow(`SELECT group_concat(details), group_concat(target_type || ':' || target_id) FROM audit_events WHERE action = 'agent_policy_group_changed'`).Scan(&raw, &target); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "a/1") || strings.Contains(raw, "Secret") || !strings.Contains(target, fmt.Sprintf("scim_group:%d", g)) {
		t.Fatalf("details %s target %s", raw, target)
	}
}

func TestAGroupListChangeThatCannotBeAuditedIsNotSaved(t *testing.T) {
	w := newWorld(t)
	g := w.group(w.ws, "Team", w.bob)
	w.exec(`CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'audit is down'); END`)
	if _, _, err := w.svc.SetGroupModels(context.Background(), w.ws, w.ann, g, GroupUpdate{Models: &[]string{"a/1"}}); err == nil {
		t.Fatal("saved without an audit event")
	}
	if !w.allowed(w.bob, "a/2") {
		t.Fatal("the list took effect")
	}
}

func TestTheGroupsOfAWorkspaceAreListedWithTheirMembersAndLists(t *testing.T) {
	w := newWorld(t)
	b := w.group(w.ws, "B", w.bob)
	w.group(w.ws, "A", w.bob, w.ann)
	w.group(w.other, "Elsewhere", w.bob)
	w.groupList(b, "x/1")
	out, err := w.svc.Groups(context.Background(), w.ws)
	if err != nil || len(out.Groups) != 2 || out.Groups[0].Name != "A" || out.Groups[0].Members != 2 || out.Groups[0].Models == nil || len(out.Groups[0].Models) != 0 ||
		out.Groups[0].UpdatedAt != nil || out.Groups[1].Name != "B" || !slices.Equal(out.Groups[1].Models, []string{"x/1"}) || out.Groups[1].UpdatedAt == nil {
		t.Fatalf("%+v %v", out, err)
	}
}

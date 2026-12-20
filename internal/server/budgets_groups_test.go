package server

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit/audittest"
)

func (s *stack) groupBudgetAudits() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_group_budget_changed'`)
}

func (s *stack) groupIn(ws int64, name string) int64 {
	s.t.Helper()
	return s.scalar(`INSERT INTO scim_groups (workspace_id, display_name) VALUES (?, ?) RETURNING id`, ws, name)
}

func groupRow(t *testing.T, view map[string]any, group int64) map[string]any {
	t.Helper()
	for _, g := range view["groups"].([]any) {
		if row := g.(map[string]any); id(row["id"]) == group {
			return row
		}
	}
	return nil
}

func TestOnlyAnAdminSessionReadsOrChangesGroupCaps(t *testing.T) {
	s := newStack(t)
	s.priced(s.one)
	group := s.groupIn(s.one, "Sales")
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	type call struct {
		method, tail string
		body         any
	}
	calls := []call{
		{http.MethodGet, "/groups", nil},
		{http.MethodPut, fmt.Sprintf("/groups/%d", group), map[string]any{"amount": "5"}},
		{http.MethodDelete, fmt.Sprintf("/groups/%d", group), nil},
	}
	for _, c := range calls {
		s.refused(s.bob.cookie, c.method, s.budgetsPath(s.one, c.tail), c.body, http.StatusForbidden, "admin_only")
		s.refused("", c.method, s.budgetsPath(s.one, c.tail), c.body, http.StatusUnauthorized, "not_logged_in")
		s.refused(s.bob.cookie, c.method, s.budgetsPath(s.two, c.tail), c.body, http.StatusNotFound, "workspace_not_found")
		if code, reply := s.api(token, c.method, s.budgetsPath(s.one, c.tail), c.body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("a token reached %s %s: %d %v", c.method, c.tail, code, reply)
		}
	}
	if got := s.scalar(`SELECT count(*) FROM usage_group_budgets`); got != 0 || s.groupBudgetAudits() != 0 {
		t.Fatalf("a refused request left %d caps and %d audit rows", got, s.groupBudgetAudits())
	}
}

func TestAnAdminSetsListsAndClearsAGroupCapAuditedWithNoAmount(t *testing.T) {
	s := newStack(t)
	group := s.groupIn(s.one, "Sales Europe Team")
	s.refused(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, fmt.Sprintf("/groups/%d", group)), map[string]any{"amount": "5"}, http.StatusConflict, "budget_no_prices")
	s.priced(s.one)
	s.exec(`INSERT INTO scim_group_members (group_id, user_id) VALUES (?, ?)`, group, s.bob.id)

	path := s.budgetsPath(s.one, fmt.Sprintf("/groups/%d", group))
	code, view := s.browser(s.alice.cookie, http.MethodGet, s.budgetsPath(s.one, "/groups"), nil)
	if row := groupRow(t, view, group); code != http.StatusOK || row == nil || row["cap"] != nil || row["name"] != "Sales Europe Team" || id(row["members"]) != 1 || view["currency"] != "USD" {
		t.Fatalf("list = %d %v", code, view)
	}
	code, view = s.browser(s.alice.cookie, http.MethodPut, path, map[string]any{"amount": "12.5"})
	if row := groupRow(t, view, group); code != http.StatusOK || row["cap"] != "12.5" {
		t.Fatalf("set = %d %v", code, view)
	}
	code, view = s.browser(s.alice.cookie, http.MethodPut, path, map[string]any{"amount": "0"})
	if row := groupRow(t, view, group); code != http.StatusOK || row["cap"] != "0" {
		t.Fatalf("set zero = %d %v", code, view)
	}
	var details, target string
	if err := s.db.QueryRow(`SELECT details, target_type FROM audit_events WHERE action = 'usage_group_budget_changed' ORDER BY id DESC LIMIT 1`).Scan(&details, &target); err != nil {
		t.Fatal(err)
	}
	if details != `{"cleared":false,"currency":"USD"}` || target != "scim_group" {
		t.Fatalf("details = %s, target = %s", details, target)
	}
	code, view = s.browser(s.alice.cookie, http.MethodDelete, path, nil)
	if row := groupRow(t, view, group); code != http.StatusOK || row["cap"] != nil {
		t.Fatalf("clear = %d %v", code, view)
	}
	if got := s.groupBudgetAudits(); got != 3 {
		t.Fatalf("%d audit rows, want 3", got)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, path, nil); code != http.StatusOK || s.groupBudgetAudits() != 3 {
		t.Fatalf("clearing nothing recorded %d rows", s.groupBudgetAudits())
	}
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'usage_group_budget_changed' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil || details != `{"cleared":true,"currency":"USD"}` {
		t.Fatalf("clear details = %s (%v)", details, err)
	}
	audittest.NoSecrets(t, s.db, map[string]string{"group name": "Sales Europe Team"})
}

func TestARefusedGroupCapChangeRecordsNothing(t *testing.T) {
	s := newStack(t)
	s.priced(s.one)
	s.priced(s.two)
	group := s.groupIn(s.one, "Sales")
	path := s.budgetsPath(s.one, fmt.Sprintf("/groups/%d", group))
	for _, amount := range []string{"-1", "1000001", "1.0000001", "ten", ""} {
		s.refused(s.alice.cookie, http.MethodPut, path, map[string]any{"amount": amount}, http.StatusBadRequest, "budget_cap_invalid")
	}
	s.refused(s.alice.cookie, http.MethodPut, path, map[string]any{"unlimited": true}, http.StatusBadRequest, "invalid_json")
	s.refused(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, "/groups/x"), map[string]any{"amount": "1"}, http.StatusNotFound, "scim_group_not_found")
	s.refused(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, "/groups/9999"), map[string]any{"amount": "1"}, http.StatusNotFound, "scim_group_not_found")
	if got := s.scalar(`SELECT count(*) FROM usage_group_budgets`); got != 0 || s.groupBudgetAudits() != 0 {
		t.Fatalf("a refused request left %d caps and %d audit rows", got, s.groupBudgetAudits())
	}
}

func TestAnAdminOfAnotherWorkspaceNeverSeesOrChangesAGroupCap(t *testing.T) {
	s := newStack(t)
	s.priced(s.one)
	s.priced(s.two)
	mine := s.groupIn(s.one, "Sales")
	if code, reply := s.browser(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, fmt.Sprintf("/groups/%d", mine)), map[string]any{"amount": "7"}); code != http.StatusOK {
		t.Fatalf("set = %d %v", code, reply)
	}
	foreign := s.groupIn(s.two, "Support")
	foreignCode, missing := s.browser(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, fmt.Sprintf("/groups/%d", foreign)), map[string]any{"amount": "1"})
	absentCode, absent := s.browser(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, "/groups/9999"), map[string]any{"amount": "1"})
	if foreignCode != http.StatusNotFound || missing["code"] != "scim_group_not_found" || foreignCode != absentCode || !reflect.DeepEqual(missing, absent) {
		t.Fatalf("a foreign group answers %d %v, a missing one %d %v", foreignCode, missing, absentCode, absent)
	}
	s.refused(s.alice.cookie, http.MethodDelete, s.budgetsPath(s.one, fmt.Sprintf("/groups/%d", foreign)), nil, http.StatusNotFound, "scim_group_not_found")
	s.refused(s.alice.cookie, http.MethodDelete, s.budgetsPath(s.two, fmt.Sprintf("/groups/%d", mine)), nil, http.StatusNotFound, "scim_group_not_found")
	s.refused(s.alice.cookie, http.MethodPut, s.budgetsPath(s.two, fmt.Sprintf("/groups/%d", mine)), map[string]any{"amount": "1"}, http.StatusNotFound, "scim_group_not_found")
	_, theirs := s.browser(s.alice.cookie, http.MethodGet, s.budgetsPath(s.two, "/groups"), nil)
	if groupRow(t, theirs, mine) != nil || groupRow(t, theirs, foreign)["cap"] != nil {
		t.Fatalf("workspace two lists %v", theirs)
	}
	_, ours := s.browser(s.alice.cookie, http.MethodGet, s.budgetsPath(s.one, "/groups"), nil)
	if groupRow(t, ours, foreign) != nil || groupRow(t, ours, mine)["cap"] != "7" {
		t.Fatalf("workspace one lists %v", ours)
	}
	if got := s.scalar(`SELECT count(*) FROM usage_group_budgets`); got != 1 || s.groupBudgetAudits() != 1 {
		t.Fatalf("%d caps and %d audit rows, want 1 and 1", got, s.groupBudgetAudits())
	}
	if err := s.db.QueryRow(`INSERT INTO usage_group_budgets (group_id, workspace_id, cap_micro) VALUES (?, ?, 1) RETURNING group_id`, foreign, s.one).Scan(new(int64)); err == nil {
		t.Fatal("a cap row of one workspace named a group of another")
	}
}

func (g *groupStack) bobsView() (people map[string]any, mine map[string]any) {
	g.t.Helper()
	_, overview := g.browser(g.alice.cookie, http.MethodGet, g.budgetsPath(g.one, ""), nil)
	for _, p := range overview["people"].([]any) {
		if row := p.(map[string]any); id(row["user_id"]) == g.bob.id {
			people = row
		}
	}
	_, mine = g.browser(g.bob.cookie, http.MethodGet, g.budgetsPath(g.one, "/me"), nil)
	return people, mine
}

func TestAGroupCapBindsItsPeopleUntilSCIMRemovesThemAndNeverShowsTheGroupToAMember(t *testing.T) {
	g := newGroupStack(t)
	g.priced(g.one)
	g.adoptMember(g.bob, "sub-bob")
	group := g.newGroup("Sales", g.bob.id)
	if code, reply := g.browser(g.alice.cookie, http.MethodPut, g.budgetsPath(g.one, "/default"), map[string]any{"amount": "50"}); code != http.StatusOK {
		t.Fatalf("default = %d %v", code, reply)
	}
	audits := g.scalar(`SELECT count(*) FROM audit_events WHERE action LIKE 'usage_%'`)
	if code, reply := g.browser(g.alice.cookie, http.MethodPut, g.budgetsPath(g.one, fmt.Sprintf("/groups/%d", group)), map[string]any{"amount": "5"}); code != http.StatusOK {
		t.Fatalf("group cap = %d %v", code, reply)
	}
	if got := g.scalar(`SELECT count(*) FROM audit_events WHERE action LIKE 'usage_%'`); got != audits+1 {
		t.Fatalf("a group cap wrote %d audit rows, want 1", got-audits)
	}
	person, mine := g.bobsView()
	if person["effective_cap"] != "5" || person["cap_source"] != "group" || id(person["cap_group"].(map[string]any)["id"]) != group || person["cap_group"].(map[string]any)["name"] != "Sales" {
		t.Fatalf("the admin's view of bob = %v", person)
	}
	if mine["cap"] != "5" || mine["cap_source"] != "group" || strings.Contains(fmt.Sprint(mine), "Sales") || mine["cap_group"] != nil {
		t.Fatalf("bob's own view = %v", mine)
	}

	if res := g.patchMembers(group, "remove", "members", g.bob.id); res.code != http.StatusOK {
		t.Fatalf("remove = %d %s", res.code, res.body)
	}
	person, mine = g.bobsView()
	if person["effective_cap"] != "50" || person["cap_source"] != "default" || person["cap_group"] != nil || mine["cap"] != "50" || mine["cap_source"] != "default" {
		t.Fatalf("after the PATCH: %v / %v", person, mine)
	}

	if res := g.patchMembers(group, "add", "members", g.bob.id); res.code != http.StatusOK {
		t.Fatalf("add = %d %s", res.code, res.body)
	}
	if person, _ = g.bobsView(); person["cap_source"] != "group" {
		t.Fatalf("after the add: %v", person)
	}
	rec := g.call(g.one, g.token, http.MethodPut, fmt.Sprintf("Groups/%d", group), map[string]any{"schemas": []string{groupSchema}, "displayName": "Sales", "members": []any{}})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", rec.Code, rec.Body)
	}
	if person, mine = g.bobsView(); person["cap_source"] != "default" || mine["cap_source"] != "default" {
		t.Fatalf("after the PUT: %v / %v", person, mine)
	}
}

func TestAnAdminOfAnotherWorkspaceNeverReadsAGroupsEffectOnAPerson(t *testing.T) {
	g := newGroupStack(t)
	g.priced(g.one)
	g.adoptMember(g.bob, "sub-bob")
	group := g.newGroup("Sales", g.bob.id)
	if code, reply := g.browser(g.alice.cookie, http.MethodPut, g.budgetsPath(g.one, fmt.Sprintf("/groups/%d", group)), map[string]any{"amount": "5"}); code != http.StatusOK {
		t.Fatalf("group cap = %d %v", code, reply)
	}
	g.refused(g.bob.cookie, http.MethodGet, g.budgetsPath(g.one, ""), nil, http.StatusForbidden, "admin_only")
	token, _ := g.newToken(g.alice.cookie, g.one, "agent")
	if code, reply := g.api(token, http.MethodGet, g.budgetsPath(g.one, ""), nil); code != http.StatusForbidden || reply["code"] != "token_refused" {
		t.Fatalf("a token read the overview: %d %v", code, reply)
	}
	g.refused(g.bob.cookie, http.MethodGet, g.budgetsPath(g.two, ""), nil, http.StatusNotFound, "workspace_not_found")
}

func TestDeletingAGroupThroughSCIMRemovesItsCapAndTheListNeverShowsIt(t *testing.T) {
	g := newGroupStack(t)
	g.priced(g.one)
	group := g.newGroup("Sales")
	path := g.budgetsPath(g.one, fmt.Sprintf("/groups/%d", group))
	if code, reply := g.browser(g.alice.cookie, http.MethodPut, path, map[string]any{"amount": "9"}); code != http.StatusOK {
		t.Fatalf("set = %d %v", code, reply)
	}
	if rec := g.call(g.one, g.token, http.MethodDelete, fmt.Sprintf("Groups/%d", group), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	if got := g.scalar(`SELECT count(*) FROM usage_group_budgets`); got != 0 {
		t.Fatalf("%d caps left after the group was deleted", got)
	}
	_, view := g.browser(g.alice.cookie, http.MethodGet, g.budgetsPath(g.one, "/groups"), nil)
	if groupRow(t, view, group) != nil || strings.Contains(fmt.Sprint(view), "Sales") {
		t.Fatalf("the list shows a deleted group: %v", view)
	}
	g.refused(g.alice.cookie, http.MethodPut, path, map[string]any{"amount": "1"}, http.StatusNotFound, "scim_group_not_found")
}

func TestDeletingAWorkspaceRemovesItsGroupCaps(t *testing.T) {
	s := newStack(t)
	s.priced(s.two)
	group := s.groupIn(s.two, "Sales")
	s.exec(`INSERT INTO usage_group_budgets (group_id, workspace_id, cap_micro) VALUES (?, ?, 5000000)`, group, s.two)
	s.exec(`DELETE FROM workspaces WHERE id = ?`, s.two)
	if got := s.scalar(`SELECT count(*) FROM usage_group_budgets`); got != 0 {
		t.Fatalf("%d caps left after the workspace was deleted", got)
	}
}

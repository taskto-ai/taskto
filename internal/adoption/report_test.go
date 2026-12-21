package adoption

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/usage"
)

var today = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

const (
	day  = "2026-12-17"
	span = "2026-12-01"
)

type world struct {
	t   *testing.T
	db  *sql.DB
	svc *Service
	ws  int64
	two int64
	n   int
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
	w := &world{t: t, db: d, svc: New(d).WithClock(func() time.Time { return today })}
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('Seed Workspace') RETURNING id`)
	w.two = w.scalar(`INSERT INTO workspaces (name) VALUES ('Other Workspace') RETURNING id`)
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

func (w *world) people(n int) []int64 {
	w.t.Helper()
	ids := make([]int64, n)
	for i := range ids {
		w.n++
		ids[i] = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES (?, ?, 'x') RETURNING id`,
			fmt.Sprintf("seeded-%d@example.test", w.n), fmt.Sprintf("Seeded Person %d", w.n))
		w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, ids[i])
	}
	return ids
}

func (w *world) group(name string, members ...[]int64) int64 {
	w.t.Helper()
	id := w.scalar(`INSERT INTO scim_groups (workspace_id, display_name) VALUES (?, ?) RETURNING id`, w.ws, name)
	for _, set := range members {
		for _, u := range set {
			w.exec(`INSERT INTO scim_group_members (group_id, user_id) VALUES (?, ?)`, id, u)
		}
	}
	return id
}

func (w *world) turns(workspace int64, users []int64, d, source string, turns int64, in, out any) {
	w.t.Helper()
	for _, u := range users {
		w.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, turns)
			VALUES (?, ?, ?, ?, 'claude', '', '', ?, ?, ?)`, u, workspace, d, source, in, out, turns)
	}
}

func (w *world) usage(limit int64) Report {
	w.t.Helper()
	return w.usageIn(span, day, limit)
}

func (w *world) usageIn(from, to string, limit int64) Report {
	w.t.Helper()
	r, err := w.svc.Usage(context.Background(), w.ws, from, to, limit)
	if err != nil {
		w.t.Fatal(err)
	}
	nonnull.Require(w.t, r)
	return r
}

func ids(from, to int, all []int64) []int64 { return all[from:to] }

func value(t *testing.T, f Figure) int64 {
	t.Helper()
	if f.Status != StatusShown || f.Value == nil {
		t.Fatalf("figure is %+v, want a number", f)
	}
	return *f.Value
}

func wantSuppressed(t *testing.T, name string, f Figure) {
	t.Helper()
	if f.Status != StatusSuppressed || f.Value != nil {
		t.Fatalf("%s is %+v, want suppressed with no number", name, f)
	}
}

func TestTheWorkspaceAndAGroupGetMembersAgentUsersTurnsAndTokens(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	w.turns(w.ws, ids(0, 10, all), day, "cli", 2, 10, 5)
	w.group("Engineering", ids(0, 5, all), ids(10, 15, all))
	r := w.usage(5)
	if r.Suppressed || r.Workspace == nil {
		t.Fatalf("report = %+v", r)
	}
	if value(t, r.Workspace.Members) != 20 || value(t, r.Workspace.AgentUsers) != 10 || value(t, r.Workspace.Turns) != 20 ||
		value(t, r.Workspace.InputTokens) != 100 || value(t, r.Workspace.OutputTokens) != 50 {
		t.Fatalf("workspace = %+v", r.Workspace)
	}
	if len(r.Groups) != 1 || r.Groups[0].Status != StatusShown || *r.Groups[0].Name != "Engineering" || r.Groups[0].Position != 1 {
		t.Fatalf("groups = %+v", r.Groups)
	}
	g := r.Groups[0].Figures
	if value(t, g.Members) != 10 || value(t, g.AgentUsers) != 5 || value(t, g.Turns) != 10 || value(t, g.InputTokens) != 50 || value(t, g.OutputTokens) != 25 {
		t.Fatalf("group = %+v", g)
	}
}

func TestAWorkspaceWithNoGroupsGetsItsFiguresAndNoGroupList(t *testing.T) {
	w := newWorld(t)
	all := w.people(12)
	w.turns(w.ws, ids(0, 6, all), day, "agent", 1, 1, 1)
	r := w.usage(5)
	if r.Workspace == nil || value(t, r.Workspace.AgentUsers) != 6 || len(r.Groups) != 0 {
		t.Fatalf("report = %+v", r)
	}
}

func TestAGroupBelowTheMinimumIsSuppressedWithNoNameAndAnIndexIntoTheCurrentList(t *testing.T) {
	w := newWorld(t)
	all := w.people(12)
	w.group("Four Of Us", ids(0, 4, all))
	w.group("Five Of Us", ids(4, 9, all))
	r := w.usage(5)
	if len(r.Groups) != 2 {
		t.Fatalf("groups = %+v", r.Groups)
	}
	small, five := r.Groups[0], r.Groups[1]
	if small.Position != 1 || small.Status != StatusSuppressed || small.Name != nil || small.Figures != nil {
		t.Fatalf("a group of N-1 = %+v", small)
	}
	if five.Position != 2 || five.Status != StatusShown || *five.Name != "Five Of Us" || value(t, five.Figures.Members) != 5 {
		t.Fatalf("a group of N = %+v", five)
	}
	body, _ := json.Marshal(r)
	if strings.Contains(string(body), "Four Of Us") {
		t.Fatalf("a suppressed group's name is in %s", body)
	}
	if r = w.usage(4); r.Groups[0].Status != StatusShown || *r.Groups[0].Name != "Four Of Us" {
		t.Fatalf("the same group at N=4 = %+v", r.Groups[0])
	}
}

func TestTheWholeReportIsSuppressedBelowTheMinimumAndHidesTheMemberCount(t *testing.T) {
	w := newWorld(t)
	all := w.people(4)
	w.turns(w.ws, all, day, "cli", 1, 1, 1)
	w.group("Whoever", all)
	r := w.usage(5)
	if !r.Suppressed || r.Workspace != nil || len(r.Groups) != 0 {
		t.Fatalf("report = %+v", r)
	}
	body, _ := json.Marshal(r)
	if strings.Contains(string(body), "Whoever") || strings.Contains(string(body), `"value":4`) {
		t.Fatalf("a suppressed report leaks %s", body)
	}
	w.people(1)
	if r = w.usage(5); r.Suppressed || value(t, r.Workspace.Members) != 5 {
		t.Fatalf("at N members = %+v", r)
	}
}

func TestTheMinimumCannotBeSetBelowTheFloor(t *testing.T) {
	w := newWorld(t)
	w.people(2)
	for _, asked := range []int64{-5, 0, 1, 2} {
		if r := w.usage(asked); !r.Suppressed || r.MinGroup != MinGroupFloor {
			t.Fatalf("asked %d: %+v", asked, r)
		}
	}
	w.people(1)
	if r := w.usage(1); r.Suppressed || r.Workspace == nil {
		t.Fatalf("three members at the floor = %+v", r)
	}
}

func TestAnAgentFigureNeedsBothSidesOfTheSplitAtTheMinimum(t *testing.T) {
	w := newWorld(t)
	all := w.people(12)
	w.group("Everyone", all)
	w.turns(w.ws, ids(0, 4, all), day, "cli", 1, 1, 1)
	r := w.usage(5)
	wantSuppressed(t, "workspace agent users at N-1", r.Workspace.AgentUsers)
	wantSuppressed(t, "workspace turns", r.Workspace.Turns)
	wantSuppressed(t, "workspace tokens", r.Workspace.InputTokens)
	w.turns(w.ws, ids(4, 5, all), day, "cli", 1, 1, 1)
	if r = w.usage(5); value(t, r.Workspace.AgentUsers) != 5 {
		t.Fatalf("at N = %+v", r.Workspace)
	}
	w.turns(w.ws, ids(5, 8, all), day, "cli", 1, 1, 1)
	r = w.usage(5)
	wantSuppressed(t, "complement at N-1", r.Workspace.AgentUsers)
	wantSuppressed(t, "the group's, same people", r.Groups[0].Figures.AgentUsers)
}

func TestNoShownFigureGivesASuppressedOneBySubtractionFromAShownTotal(t *testing.T) {
	for _, limit := range []int64{4, 5} {
		w := newWorld(t)
		all := w.people(12)
		w.turns(w.ws, ids(0, 6, all), day, "cli", 1, 1, 1)
		w.group("Large", ids(0, 5, all))
		w.group("Pair", ids(5, 7, all))
		w.group("Overlap", ids(3, 8, all))
		r := w.usage(limit)
		total := r.Workspace
		for _, g := range r.Groups {
			if g.Status != StatusShown || g.Figures.AgentUsers.Status != StatusShown {
				continue
			}
			outside := value(t, total.Members) - value(t, g.Figures.Members)
			outsideAgents := value(t, total.AgentUsers) - value(t, g.Figures.AgentUsers)
			if outside != 0 && (outsideAgents < limit || outside-outsideAgents < limit) {
				t.Fatalf("N=%d: the total minus group %d leaves %d agent users of %d people", limit, g.Position, outsideAgents, outside)
			}
		}
	}
}

func TestAGroupsMemberCountIsHeldBackWhenTheWorkspaceMinusItIsSmall(t *testing.T) {
	for _, tc := range []struct {
		people, group int
		shown         bool
	}{{7, 5, false}, {9, 5, false}, {10, 5, true}, {5, 5, true}, {8, 5, false}, {12, 5, true}} {
		w := newWorld(t)
		all := w.people(tc.people)
		w.group("Held", ids(0, tc.group, all))
		r := w.usage(5)
		if r.Workspace == nil || value(t, r.Workspace.Members) != int64(tc.people) {
			t.Fatalf("%d people: workspace = %+v", tc.people, r.Workspace)
		}
		g := r.Groups[0]
		if g.Status != StatusShown || g.Figures == nil {
			t.Fatalf("%d people, group of %d: group = %+v", tc.people, tc.group, g)
		}
		if tc.shown {
			if value(t, g.Figures.Members) != int64(tc.group) {
				t.Fatalf("%d people, group of %d: members = %+v", tc.people, tc.group, g.Figures.Members)
			}
			continue
		}
		wantSuppressed(t, "the group's member count", g.Figures.Members)
		body, _ := json.Marshal(r)
		if strings.Contains(string(body), fmt.Sprintf(`"value":%d`, tc.group)) {
			t.Fatalf("%d people, group of %d: the group's count is in %s", tc.people, tc.group, body)
		}
	}
}

func TestASubgroupsMemberCountIsHeldBackWhenItsParentMinusItIsSmall(t *testing.T) {
	for _, tc := range []struct {
		child int
		shown bool
	}{{18, false}, {16, false}, {15, true}, {12, true}, {20, true}} {
		w := newWorld(t)
		all := w.people(60)
		w.group("Parent", ids(0, 20, all))
		w.group("Child", ids(0, tc.child, all))
		r := w.usage(5)
		parent, child := r.Groups[0], r.Groups[1]
		if value(t, parent.Figures.Members) != 20 {
			t.Fatalf("child %d: parent = %+v", tc.child, parent.Figures)
		}
		if tc.shown {
			if value(t, child.Figures.Members) != int64(tc.child) {
				t.Fatalf("child %d: members = %+v", tc.child, child.Figures.Members)
			}
			continue
		}
		wantSuppressed(t, "the subgroup's member count", child.Figures.Members)
	}
}

func TestASubgroupsAgentFiguresAreHeldBackWhenItsParentMinusItIsSmall(t *testing.T) {
	w := newWorld(t)
	all := w.people(40)
	var agents []int64
	for i := 0; i < 40; i += 2 {
		agents = append(agents, all[i])
	}
	w.turns(w.ws, agents, day, "cli", 1, 1, 1)
	w.group("Parent", ids(0, 20, all))
	w.group("Child", ids(0, 12, all))
	r := w.usage(5)
	parent, child := r.Groups[0], r.Groups[1]
	if value(t, parent.Figures.AgentUsers) != 10 {
		t.Fatalf("parent = %+v", parent.Figures)
	}
	if value(t, child.Figures.Members) != 12 {
		t.Fatalf("a subgroup still shows its member count: %+v", child.Figures)
	}
	wantSuppressed(t, "the subgroup's agent users", child.Figures.AgentUsers)
	wantSuppressed(t, "the subgroup's turns", child.Figures.Turns)
}

func TestAPersonInTwoGroupsCountsInBothAndOnceInTheWorkspace(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	w.turns(w.ws, ids(0, 10, all), day, "cli", 1, 1, 1)
	w.group("A", ids(0, 10, all), ids(10, 12, all))
	w.group("B", ids(0, 10, all), ids(12, 14, all))
	r := w.usage(5)
	if value(t, r.Workspace.AgentUsers) != 10 || value(t, r.Workspace.Members) != 20 {
		t.Fatalf("workspace = %+v", r.Workspace)
	}
	for _, g := range r.Groups {
		if value(t, g.Figures.Members) != 12 {
			t.Fatalf("group %d = %+v", g.Position, g.Figures)
		}
	}
}

func TestAMemberWhoLeftOrWasDisabledIsNotCountedThoughTheirRowsStay(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	w.turns(w.ws, ids(0, 10, all), day, "cli", 3, 7, 7)
	w.group("Team", all)
	before := w.usage(5)
	if value(t, before.Workspace.AgentUsers) != 10 || value(t, before.Workspace.Turns) != 30 {
		t.Fatalf("before = %+v", before.Workspace)
	}
	w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, all[0])
	w.exec(`UPDATE users SET disabled_at = '2026-12-17T00:00:00Z' WHERE id = ?`, all[1])
	after := w.usage(5)
	if value(t, after.Workspace.Members) != 18 || value(t, after.Workspace.AgentUsers) != 8 || value(t, after.Workspace.Turns) != 24 ||
		value(t, after.Groups[0].Figures.Members) != 18 {
		t.Fatalf("after = %+v group %+v", after.Workspace, after.Groups[0].Figures)
	}
	if rows := w.scalar(`SELECT count(*) FROM agent_usage_daily WHERE workspace_id = ?`, w.ws); rows != 10 {
		t.Fatalf("usage rows = %d, they stay until the sweep", rows)
	}
}

func TestADeletedAccountLeavesTheFiguresThroughTheCascade(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	w.turns(w.ws, ids(0, 10, all), day, "cli", 2, 1, 1)
	w.exec(`DELETE FROM memberships WHERE user_id = ?`, all[0])
	w.exec(`DELETE FROM spaces WHERE owner_id = ?`, all[0])
	w.exec(`DELETE FROM users WHERE id = ?`, all[0])
	if rows := w.scalar(`SELECT count(*) FROM agent_usage_daily WHERE user_id = ?`, all[0]); rows != 0 {
		t.Fatalf("the deleted account's usage rows = %d", rows)
	}
	r := w.usage(5)
	if value(t, r.Workspace.Members) != 19 || value(t, r.Workspace.AgentUsers) != 9 || value(t, r.Workspace.Turns) != 18 {
		t.Fatalf("workspace = %+v", r.Workspace)
	}
}

func TestOnlyCliAndAgentTurnsMakeAnAgentUser(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	for _, source := range []string{"dictation", "speech", "embeddings"} {
		w.turns(w.ws, ids(0, 10, all), day, source, 5, 1, 1)
	}
	w.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, turns)
		VALUES (NULL, ?, ?, 'embeddings', 'x', '', '', 9, 9, 9)`, w.ws, day)
	w.turns(w.ws, ids(10, 20, all), day, "cli", 0, 5, 5)
	r := w.usage(5)
	wantSuppressed(t, "agent users with only other sources", r.Workspace.AgentUsers)
	w.turns(w.ws, ids(0, 10, all), day, "agent", 1, 1, 1)
	r = w.usage(5)
	if value(t, r.Workspace.AgentUsers) != 10 || value(t, r.Workspace.Turns) != 10 || value(t, r.Workspace.InputTokens) != 10 {
		t.Fatalf("workspace = %+v", r.Workspace)
	}
}

func TestATokenCountNoEngineReportedStaysUnknownNeverZero(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	w.turns(w.ws, ids(0, 10, all), day, "cli", 1, nil, nil)
	r := w.usage(5)
	if value(t, r.Workspace.Turns) != 10 || r.Workspace.InputTokens.Status != StatusUnreported || r.Workspace.InputTokens.Value != nil {
		t.Fatalf("workspace = %+v", r.Workspace)
	}
	w.turns(w.ws, ids(0, 3, all), "2026-12-16", "agent", 1, 4, nil)
	r = w.usage(5)
	if value(t, r.Workspace.InputTokens) != 12 || r.Workspace.OutputTokens.Status != StatusUnreported {
		t.Fatalf("workspace = %+v", r.Workspace)
	}
}

func TestATurnAtTheUTCDayBoundaryFallsOnTheDayItsInstantIsIn(t *testing.T) {
	w := newWorld(t)
	all := w.people(12)
	record := func(user int64, at time.Time, turn string) {
		t.Helper()
		err := usage.Record(context.Background(), w.db, usage.Entry{User: user, Workspace: w.ws, Source: usage.SourceCLI, Engine: "claude", Input: 1, Output: 1, At: at, Turn: turn, Turns: 1})
		if err != nil {
			t.Fatal(err)
		}
	}
	for i, u := range ids(0, 3, all) {
		record(u, time.Date(2026, 12, 16, 23, 59, 59, 0, time.UTC), fmt.Sprintf("late-%d", i))
	}
	for i, u := range ids(3, 6, all) {
		record(u, time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), fmt.Sprintf("early-%d", i))
	}
	first := w.usageIn("2026-12-16", "2026-12-16", 3)
	second := w.usageIn("2026-12-17", "2026-12-17", 3)
	both := w.usageIn("2026-12-16", "2026-12-17", 3)
	if value(t, first.Workspace.AgentUsers) != 3 || value(t, second.Workspace.AgentUsers) != 3 || value(t, both.Workspace.AgentUsers) != 6 {
		t.Fatalf("first %+v second %+v both %+v", first.Workspace, second.Workspace, both.Workspace)
	}
}

func TestCountsThatSaturateStaySaturatedInsteadOfWrapping(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	const most = int64(9223372036854775807)
	w.turns(w.ws, ids(0, 10, all), day, "cli", 1, most, most)
	w.turns(w.ws, ids(0, 10, all), "2026-12-16", "cli", 1, most, most)
	w.turns(w.ws, ids(0, 10, all), "2026-12-15", "cli", most, 1, 1)
	w.turns(w.ws, ids(0, 10, all), "2026-12-14", "cli", most, 1, 1)
	w.turns(w.ws, ids(0, 10, all), "2026-12-13", "cli", 2, 1, 1)
	r := w.usage(5)
	if value(t, r.Workspace.InputTokens) != most || value(t, r.Workspace.OutputTokens) != most || value(t, r.Workspace.Turns) != most || value(t, r.Workspace.AgentUsers) != 10 {
		t.Fatalf("workspace = %+v", r.Workspace)
	}
}

func TestAnotherWorkspacesRowsWithTheSamePeopleNeverChangeANumber(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	w.turns(w.ws, ids(0, 10, all), day, "cli", 2, 3, 3)
	w.group("Team", ids(0, 12, all))
	before, _ := json.Marshal(w.usage(5))
	for _, u := range all {
		w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.two, u)
	}
	w.turns(w.two, all, day, "cli", 50, 90, 90)
	w.exec(`INSERT INTO scim_groups (workspace_id, display_name) VALUES (?, 'Other')`, w.two)
	after, _ := json.Marshal(w.usage(5))
	if string(before) != string(after) {
		t.Fatalf("a second workspace changed the report\n%s\n%s", before, after)
	}
}

func TestTheRangeStartsNoEarlierThan400DaysBackAndSpansAtMost92Days(t *testing.T) {
	w := newWorld(t)
	w.people(5)
	for _, tc := range []struct {
		from, to string
		ok       bool
	}{
		{"2026-12-01", "2026-12-17", true},
		{"2026-09-17", "2026-12-17", true},
		{"2026-09-16", "2026-12-17", false},
		{"2026-12-17", "2026-12-16", false},
		{"2025-11-13", "2025-11-13", true},
		{"2025-11-12", "2025-11-12", false},
		{"2026-12-1", "2026-12-17", false},
		{"", "2026-12-17", false},
		{"2026-12-01", "tomorrow", false},
	} {
		_, err := w.svc.Usage(context.Background(), w.ws, tc.from, tc.to, 5)
		if tc.ok != (err == nil) || (!tc.ok && !errors.Is(err, ErrRange)) {
			t.Errorf("%s..%s: err = %v, want ok=%v", tc.from, tc.to, err, tc.ok)
		}
	}
}

func TestTheReplyHoldsOnlyCountsLabelsAndGroupNames(t *testing.T) {
	allowed := []string{
		"Report.From", "Report.To", "Report.MinGroup", "Report.Suppressed", "Report.Workspace", "Report.Groups",
		"Figures.Members", "Figures.AgentUsers", "Figures.Turns", "Figures.InputTokens", "Figures.OutputTokens",
		"Figures.Estimate", "Estimate.Basis", "Estimate.MinutesPerTurn", "Estimate.Turns", "Estimate.Minutes", "Estimate.AtLeast",
		"Figure.Status", "Figure.Value",
		"Group.Position", "Group.Status", "Group.Name", "Group.Figures",
	}
	var found []string
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || seen[typ] {
			return
		}
		seen[typ] = true
		for f := range typ.Fields() {
			found = append(found, typ.Name()+"."+f.Name)
			walk(f.Type)
		}
	}
	walk(reflect.TypeOf(Report{}))
	slices.Sort(found)
	want := slices.Clone(allowed)
	slices.Sort(want)
	if !slices.Equal(found, want) {
		t.Fatalf("the reply's fields changed: add a field only if it is a count, a closed label or a shown group's name, never a person\nhave %v\nallowed %v", found, want)
	}
}

func TestASeededRunsJSONHoldsNoSeededNameOrEmailOrSuppressedGroupName(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	w.turns(w.ws, ids(0, 10, all), day, "cli", 2, 3, 3)
	w.group("Shown Team", ids(0, 12, all))
	w.group("Hidden Pair", ids(12, 14, all))
	body, err := json.Marshal(w.usage(5))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"Seeded Person", "seeded-", "example.test", "Hidden Pair", "Seed Workspace", `"id"`, `"user_id"`, `"email"`} {
		if strings.Contains(string(body), leak) {
			t.Fatalf("%q is in %s", leak, body)
		}
	}
	if !strings.Contains(string(body), "Shown Team") {
		t.Fatalf("a shown group's name is missing from %s", body)
	}
}

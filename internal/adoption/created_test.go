package adoption

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

type shelf struct {
	shared, private, board, personal int64
}

func (w *world) shelf(workspace int64, owner int64) shelf {
	w.t.Helper()
	var s shelf
	s.shared = w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Secret Project Space') RETURNING id`, workspace)
	s.board = w.scalar(`INSERT INTO boards (space_id, kind, name) VALUES (?, 'team', 'Team Board') RETURNING id`, s.shared)
	if owner != 0 {
		s.private = w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND kind = 'private' AND owner_id = ?`, workspace, owner)
		s.personal = w.scalar(`SELECT id FROM boards WHERE space_id = ? AND kind = 'personal'`, s.private)
	}
	return s
}

func (w *world) app(space int64, by int64, agent int, at string) {
	w.t.Helper()
	w.exec(`INSERT INTO apps (space_id, name, definition, created_by, created_by_agent, created_at) VALUES (?, 'Seeded App', '{}', ?, ?, ?)`,
		space, nullable(by), agent, at)
}

func (w *world) card(board int64, by int64, agent int, at string) {
	w.t.Helper()
	w.n++
	w.exec(`INSERT INTO cards (board_id, title, col, rank, created_by, created_by_agent, created_at) VALUES (?, 'Seeded Card', 'todo', ?, ?, ?, ?)`,
		board, fmt.Sprintf("r%06d", w.n), nullable(by), agent, at)
}

func (w *world) conversation(workspace, owner int64, kind string, at string) {
	w.t.Helper()
	w.n++
	origin := ""
	if kind != "" {
		origin = fmt.Sprintf("%s:%d", kind, w.n)
	}
	w.exec(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, origin, origin_kind, created_at) VALUES (?, ?, ?, 'Seeded Title', ?, ?, ?)`,
		workspace, owner, 1000+w.n, nullable(origin), nullable(kind), at)
}

func nullable[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

func (w *world) made(limit int64) MadeReport {
	w.t.Helper()
	return w.madeIn(span, day, limit)
}

func (w *world) madeIn(from, to string, limit int64) MadeReport {
	w.t.Helper()
	r, err := w.svc.Created(context.Background(), w.ws, from, to, limit)
	if err != nil {
		w.t.Fatal(err)
	}
	nonnull.Require(w.t, r)
	return r
}

const noon = "2026-12-10T12:00:00.000Z"

func (w *world) apps(s shelf, users []int64, agent int, n int) {
	for range n {
		for _, u := range users {
			w.app(s.shared, u, agent, noon)
		}
	}
}

func (w *world) cards(s shelf, users []int64, agent int, n int) {
	for range n {
		for _, u := range users {
			w.card(s.board, u, agent, noon)
		}
	}
}

func TestAppsAndCardsCreatedAreCountedByAgentAndByPersonForTheWorkspaceAndEachGroup(t *testing.T) {
	w := newWorld(t)
	all := w.people(40)
	s := w.shelf(w.ws, all[0])
	w.group("Engineering", ids(0, 12, all))
	makers := append(slices.Clone(ids(0, 6, all)), ids(20, 26, all)...)
	w.apps(s, makers, 0, 2)
	w.apps(s, makers, 1, 1)
	w.cards(s, makers, 0, 3)
	w.cards(s, makers, 1, 1)
	r := w.made(5)
	if r.Suppressed || r.Workspace == nil || len(r.Groups) != 1 || r.Groups[0].Figures == nil {
		t.Fatalf("report = %+v", r)
	}
	ws, g := r.Workspace, r.Groups[0].Figures
	if value(t, ws.Apps.Total) != 36 || value(t, ws.Apps.ByPerson) != 24 || value(t, ws.Apps.ByAgent) != 12 ||
		value(t, ws.Cards.Total) != 48 || value(t, ws.Cards.ByPerson) != 36 || value(t, ws.Cards.ByAgent) != 12 {
		t.Fatalf("workspace = %+v", ws)
	}
	if value(t, g.Apps.Total) != 18 || value(t, g.Apps.ByPerson) != 12 || value(t, g.Apps.ByAgent) != 6 ||
		value(t, g.Cards.Total) != 24 || value(t, g.Cards.ByPerson) != 18 || value(t, g.Cards.ByAgent) != 6 {
		t.Fatalf("group = %+v", g)
	}
}

func TestAPrivateSpacesAppsAndCardsAreNeverCountedAndASharedSpacesAre(t *testing.T) {
	w := newWorld(t)
	all := w.people(12)
	s := w.shelf(w.ws, all[0])
	for _, u := range ids(0, 6, all) {
		w.app(s.private, u, 0, noon)
		w.card(s.personal, u, 0, noon)
	}
	r := w.made(5)
	wantSuppressed(t, "apps of private spaces", r.Workspace.Apps.Total)
	wantSuppressed(t, "cards of personal boards", r.Workspace.Cards.Total)
	w.apps(s, ids(0, 6, all), 0, 1)
	w.cards(s, ids(0, 6, all), 0, 1)
	r = w.made(5)
	if value(t, r.Workspace.Apps.Total) != 6 || value(t, r.Workspace.Cards.Total) != 6 {
		t.Fatalf("workspace = %+v", r.Workspace)
	}
}

func TestAnArchivedAppStaysCountedAndADeletedOneAndADeletedCardAreGone(t *testing.T) {
	w := newWorld(t)
	all := w.people(12)
	s := w.shelf(w.ws, all[0])
	w.apps(s, ids(0, 6, all), 0, 1)
	w.cards(s, ids(0, 6, all), 0, 1)
	w.exec(`UPDATE apps SET archived_at = '2026-12-11T00:00:00.000Z'`)
	w.exec(`UPDATE cards SET col = 'archived', archived_from = 'todo'`)
	r := w.made(5)
	if value(t, r.Workspace.Apps.Total) != 6 || value(t, r.Workspace.Cards.Total) != 6 {
		t.Fatalf("archived = %+v", r.Workspace)
	}
	w.exec(`DELETE FROM apps WHERE id = (SELECT MIN(id) FROM apps)`)
	w.exec(`DELETE FROM cards WHERE id = (SELECT MIN(id) FROM cards)`)
	r = w.made(5)
	if value(t, r.Workspace.Apps.Total) != 5 || value(t, r.Workspace.Cards.Total) != 5 {
		t.Fatalf("after deleting one of each = %+v", r.Workspace)
	}
}

func TestConversationsAreCountedByOriginAndChildrenAreNot(t *testing.T) {
	w := newWorld(t)
	all := w.people(12)
	for _, u := range ids(0, 6, all) {
		w.conversation(w.ws, u, "", noon)
		w.conversation(w.ws, u, "app", noon)
		w.conversation(w.ws, u, "routine", noon)
		w.conversation(w.ws, u, "routine", noon)
		w.conversation(w.ws, u, "child", noon)
	}
	w.exec(`UPDATE conversations SET trashed_at = 1 WHERE id IN (SELECT id FROM conversations WHERE origin_kind IS NULL LIMIT 2)`)
	c := w.made(5).Conversations
	if c == nil || value(t, c.Total) != 24 || value(t, c.Manual) != 6 || value(t, c.App) != 6 || value(t, c.Routine) != 12 {
		t.Fatalf("conversations = %+v", c)
	}
}

func TestEachMetricStopsAtTheUTCDayBoundary(t *testing.T) {
	w := newWorld(t)
	all := w.people(12)
	s := w.shelf(w.ws, all[0])
	for _, at := range []string{"2026-12-09T23:59:59.999Z", "2026-12-10T00:00:00.000Z", "2026-12-10T23:59:59.999Z", "2026-12-11T00:00:00.000Z"} {
		for _, u := range ids(0, 6, all) {
			w.app(s.shared, u, 0, at)
			w.card(s.board, u, 1, at)
			w.conversation(w.ws, u, "app", at)
		}
	}
	r := w.madeIn("2026-12-10", "2026-12-10", 5)
	if value(t, r.Workspace.Apps.Total) != 12 || value(t, r.Workspace.Cards.Total) != 12 || value(t, r.Conversations.Total) != 12 {
		t.Fatalf("the day of 2026-12-10 = %+v %+v", r.Workspace, r.Conversations)
	}
}

func TestAnotherWorkspacesRowsNeverChangeANumber(t *testing.T) {
	w := newWorld(t)
	all := w.people(12)
	s := w.shelf(w.ws, all[0])
	w.apps(s, ids(0, 6, all), 0, 1)
	w.cards(s, ids(0, 6, all), 0, 1)
	for _, u := range ids(0, 6, all) {
		w.conversation(w.ws, u, "", noon)
	}
	before := w.made(5)
	other := w.shelf(w.two, 0)
	for _, u := range all {
		w.app(other.shared, u, 0, noon)
		w.card(other.board, u, 0, noon)
	}
	for _, u := range ids(0, 6, all) {
		w.conversation(w.two, u, "", noon)
		w.conversation(w.two, u, "", noon)
	}
	after := w.made(5)
	b, _ := json.Marshal(before)
	a, _ := json.Marshal(after)
	if string(a) != string(b) {
		t.Fatalf("before %s after %s", b, a)
	}
}

func TestACreatorWhoLeftOrWasDeletedIsNotCountedAnywhere(t *testing.T) {
	w := newWorld(t)
	all := w.people(40)
	s := w.shelf(w.ws, all[0])
	w.group("Engineering", ids(0, 12, all))
	makers := append(slices.Clone(ids(0, 6, all)), ids(20, 26, all)...)
	w.apps(s, makers, 0, 1)
	w.app(s.shared, all[39], 0, noon)
	w.app(s.shared, 0, 0, noon)
	w.exec(`DELETE FROM memberships WHERE user_id = ?`, all[39])
	r := w.made(5)
	if value(t, r.Workspace.Apps.Total) != 12 {
		t.Fatalf("workspace = %+v", r.Workspace.Apps)
	}
	if value(t, r.Groups[0].Figures.Apps.Total) != 6 {
		t.Fatalf("group = %+v", r.Groups[0].Figures.Apps)
	}
}

func wholeMembershipGroupWithOneOutsideCreator(t *testing.T, outside func(w *world, person int64)) MadeReport {
	t.Helper()
	w := newWorld(t)
	all := w.people(21)
	s := w.shelf(w.ws, all[0])
	w.group("Everyone", ids(0, 20, all))
	w.apps(s, ids(0, 8, all), 0, 1)
	w.cards(s, ids(0, 8, all), 0, 1)
	w.app(s.shared, all[20], 0, noon)
	w.card(s.board, all[20], 0, noon)
	outside(w, all[20])
	return w.made(5)
}

func requireTheWorkspaceFigureEqualsTheWholeMembershipGroups(t *testing.T, r MadeReport) {
	t.Helper()
	if r.Workspace == nil || len(r.Groups) != 1 || r.Groups[0].Figures == nil {
		t.Fatalf("report = %+v", r)
	}
	ws, g := r.Workspace, r.Groups[0].Figures
	if value(t, ws.Apps.Total) != 8 || value(t, g.Apps.Total) != 8 || value(t, ws.Cards.Total) != 8 || value(t, g.Cards.Total) != 8 {
		t.Fatalf("workspace = %+v group = %+v", ws, g)
	}
}

func TestAGroupThatIsTheWholeMembershipRevealsNothingOfADepartedCreator(t *testing.T) {
	r := wholeMembershipGroupWithOneOutsideCreator(t, func(w *world, person int64) {
		w.exec(`DELETE FROM memberships WHERE user_id = ?`, person)
	})
	requireTheWorkspaceFigureEqualsTheWholeMembershipGroups(t, r)
}

func TestAGroupThatIsTheWholeMembershipRevealsNothingOfADisabledCreator(t *testing.T) {
	r := wholeMembershipGroupWithOneOutsideCreator(t, func(w *world, person int64) {
		w.exec(`UPDATE users SET disabled_at = '2026-12-17T00:00:00Z' WHERE id = ?`, person)
	})
	requireTheWorkspaceFigureEqualsTheWholeMembershipGroups(t, r)
}

func TestAConversationOfADepartedOrDisabledOwnerIsNotCounted(t *testing.T) {
	w := newWorld(t)
	all := w.people(22)
	for _, u := range ids(0, 8, all) {
		w.conversation(w.ws, u, "", noon)
	}
	w.conversation(w.ws, all[20], "app", noon)
	w.conversation(w.ws, all[21], "routine", noon)
	w.exec(`DELETE FROM memberships WHERE user_id = ?`, all[20])
	w.exec(`UPDATE users SET disabled_at = '2026-12-17T00:00:00Z' WHERE id = ?`, all[21])
	r := w.made(5)
	if value(t, r.Conversations.Total) != 8 {
		t.Fatalf("conversations = %+v", r.Conversations)
	}
}

func TestAPersonInTwoGroupsIsCountedInBoth(t *testing.T) {
	w := newWorld(t)
	all := w.people(60)
	s := w.shelf(w.ws, all[0])
	w.group("One", ids(0, 20, all))
	w.group("Two", ids(10, 30, all))
	w.apps(s, ids(0, 5, all), 0, 1)
	w.apps(s, ids(10, 15, all), 0, 1)
	w.apps(s, ids(20, 25, all), 0, 1)
	w.apps(s, ids(30, 35, all), 0, 1)
	r := w.made(5)
	if value(t, r.Workspace.Apps.Total) != 20 {
		t.Fatalf("workspace = %+v", r.Workspace.Apps)
	}
	if value(t, r.Groups[0].Figures.Apps.Total) != 10 || value(t, r.Groups[1].Figures.Apps.Total) != 10 {
		t.Fatalf("groups = %+v", r.Groups)
	}
}

func TestAFigureNeedsBothItsMakersAndTheOthersAtTheMinimum(t *testing.T) {
	w := newWorld(t)
	all := w.people(12)
	s := w.shelf(w.ws, all[0])
	w.apps(s, ids(0, 4, all), 0, 9)
	r := w.made(5)
	wantSuppressed(t, "four makers", r.Workspace.Apps.Total)
	w.apps(s, ids(4, 5, all), 0, 1)
	if r = w.made(5); value(t, r.Workspace.Apps.Total) != 37 {
		t.Fatalf("five makers = %+v", r.Workspace.Apps)
	}
	w.apps(s, ids(5, 8, all), 0, 1)
	r = w.made(5)
	wantSuppressed(t, "four who made none", r.Workspace.Apps.Total)
}

func TestTheSplitShowsOnlyWhenEveryPartPassesAndOtherwiseOnlyTheTotal(t *testing.T) {
	w := newWorld(t)
	all := w.people(12)
	s := w.shelf(w.ws, all[0])
	w.apps(s, ids(0, 6, all), 0, 2)
	w.apps(s, ids(0, 3, all), 1, 1)
	r := w.made(5)
	if value(t, r.Workspace.Apps.Total) != 15 {
		t.Fatalf("total = %+v", r.Workspace.Apps)
	}
	wantSuppressed(t, "by agent", r.Workspace.Apps.ByAgent)
	wantSuppressed(t, "by person, which would give the agent part by subtraction", r.Workspace.Apps.ByPerson)
	w.apps(s, ids(3, 5, all), 1, 1)
	r = w.made(5)
	if value(t, r.Workspace.Apps.ByAgent) != 5 || value(t, r.Workspace.Apps.ByPerson) != 12 {
		t.Fatalf("split = %+v", r.Workspace.Apps)
	}
}

func TestAGroupsFiguresAreHeldBackWhenTheWorkspaceMinusItIsSmall(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	s := w.shelf(w.ws, all[0])
	w.group("Half", ids(0, 10, all))
	w.apps(s, ids(0, 5, all), 0, 1)
	w.apps(s, ids(10, 14, all), 0, 1)
	r := w.made(5)
	if value(t, r.Workspace.Apps.Total) != 9 {
		t.Fatalf("workspace = %+v", r.Workspace.Apps)
	}
	wantSuppressed(t, "the group, whose outside has four makers", r.Groups[0].Figures.Apps.Total)
	w.apps(s, ids(14, 15, all), 0, 1)
	r = w.made(5)
	if value(t, r.Groups[0].Figures.Apps.Total) != 5 {
		t.Fatalf("with five makers outside = %+v", r.Groups[0].Figures.Apps)
	}
}

func TestASubgroupsFiguresAreHeldBackWhenItsParentMinusItIsSmall(t *testing.T) {
	w := newWorld(t)
	all := w.people(40)
	s := w.shelf(w.ws, all[0])
	w.group("Parent", ids(0, 20, all))
	w.group("Child", ids(0, 10, all))
	w.apps(s, ids(0, 5, all), 0, 1)
	w.apps(s, ids(10, 14, all), 0, 1)
	w.apps(s, ids(20, 26, all), 0, 1)
	r := w.made(5)
	wantSuppressed(t, "the child, whose parent minus it has four makers", r.Groups[1].Figures.Apps.Total)
	w.apps(s, ids(14, 15, all), 0, 1)
	r = w.made(5)
	if value(t, r.Groups[1].Figures.Apps.Total) != 5 {
		t.Fatalf("child = %+v", r.Groups[1].Figures.Apps)
	}
}

func TestAGroupBelowTheMinimumIsSuppressedAndTheWholeReportBelowItToo(t *testing.T) {
	w := newWorld(t)
	all := w.people(12)
	s := w.shelf(w.ws, all[0])
	w.group("Hidden Pair", ids(0, 4, all))
	w.apps(s, ids(0, 6, all), 0, 1)
	r := w.made(5)
	if g := r.Groups[0]; g.Status != StatusSuppressed || g.Name != nil || g.Figures != nil {
		t.Fatalf("group = %+v", g)
	}
	small := newWorld(t)
	few := small.people(4)
	small.apps(small.shelf(small.ws, few[0]), few, 0, 3)
	if r = small.made(5); !r.Suppressed || r.Workspace != nil || r.Conversations != nil || len(r.Groups) != 0 {
		t.Fatalf("report = %+v", r)
	}
}

func TestNoShownMadeFigureGivesASuppressedOneBySubtraction(t *testing.T) {
	families := func(r MadeReport) [][]Figure {
		var out [][]Figure
		add := func(m *MadeFigures) {
			if m == nil {
				return
			}
			out = append(out, []Figure{m.Apps.Total, m.Apps.ByAgent, m.Apps.ByPerson}, []Figure{m.Cards.Total, m.Cards.ByAgent, m.Cards.ByPerson})
		}
		add(r.Workspace)
		for _, g := range r.Groups {
			add(g.Figures)
		}
		if c := r.Conversations; c != nil {
			out = append(out, []Figure{c.Total, c.Manual, c.App, c.Routine})
		}
		return out
	}
	for _, limit := range []int64{3, 4, 5} {
		for seed := range 40 {
			w := newWorld(t)
			all := w.people(24)
			s := w.shelf(w.ws, all[0])
			w.group("A", ids(0, 12, all))
			w.group("B", ids(6, 18, all))
			w.group("C", ids(0, 6, all))
			pick := func(offset int) []int64 { return ids((seed*offset)%12, (seed*offset)%12+1+(seed+offset)%11, all) }
			w.apps(s, pick(1), seed%2, 1)
			w.apps(s, pick(2), (seed+1)%2, 1)
			w.cards(s, pick(3), seed%2, 1)
			for i, kind := range []string{"", "app", "routine"} {
				for _, u := range pick(4 + i) {
					w.conversation(w.ws, u, kind, noon)
				}
			}
			for _, fam := range families(w.made(limit)) {
				hidden := 0
				for _, f := range fam {
					if f.Status != StatusShown {
						hidden++
					}
				}
				if hidden == 1 {
					t.Fatalf("limit %d seed %d: exactly one of %+v is suppressed, so the sum gives it", limit, seed, fam)
				}
				if hidden > 0 && hidden < len(fam) && fam[0].Status != StatusShown {
					t.Fatalf("limit %d seed %d: parts of %+v shown while the total is not", limit, seed, fam)
				}
			}
		}
	}
}

func TestTheMadeReplyHoldsOnlyCountsLabelsAndGroupNames(t *testing.T) {
	allowed := []string{
		"MadeReport.From", "MadeReport.To", "MadeReport.MinGroup", "MadeReport.Suppressed", "MadeReport.Workspace",
		"MadeReport.Conversations", "MadeReport.Groups",
		"MadeFigures.Apps", "MadeFigures.Cards",
		"Made.Total", "Made.ByAgent", "Made.ByPerson",
		"Started.Total", "Started.Manual", "Started.App", "Started.Routine",
		"Figure.Status", "Figure.Value",
		"MadeGroup.Position", "MadeGroup.Status", "MadeGroup.Name", "MadeGroup.Figures",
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
	walk(reflect.TypeOf(MadeReport{}))
	slices.Sort(found)
	want := slices.Clone(allowed)
	slices.Sort(want)
	if !slices.Equal(found, want) {
		t.Fatalf("the reply's fields changed: add a field only if it is a count, a closed label or a shown group's name, never a person\nhave %v\nallowed %v", found, want)
	}
}

func TestASeededMadeRunsJSONHoldsNoSeededTitleNameOrEmail(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	s := w.shelf(w.ws, all[0])
	w.group("Shown Team", ids(0, 12, all))
	w.group("Hidden Pair", ids(12, 14, all))
	w.apps(s, ids(0, 8, all), 0, 1)
	w.cards(s, ids(0, 8, all), 1, 1)
	for _, u := range ids(0, 8, all) {
		w.conversation(w.ws, u, "", noon)
	}
	body, err := json.Marshal(w.made(5))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"Seeded", "seeded-", "example.test", "Hidden Pair", "Seed Workspace", "Secret Project Space", "Team Board", "Mine", `"id"`, `"user_id"`, `"email"`, `"title"`} {
		if strings.Contains(string(body), leak) {
			t.Fatalf("%q is in %s", leak, body)
		}
	}
	if !strings.Contains(string(body), "Shown Team") {
		t.Fatalf("a shown group's name is missing from %s", body)
	}
}

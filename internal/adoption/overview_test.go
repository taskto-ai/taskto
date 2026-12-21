package adoption

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/audit/audittest"
)

func str(s string) *string { return &s }

func (w *world) admin(all []int64) int64 {
	w.t.Helper()
	w.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, w.ws, all[0])
	return all[0]
}

func (w *world) view(actor int64, in RangeInput) (Overview, error) {
	w.t.Helper()
	return w.svc.View(context.Background(), w.ws, actor, in)
}

func (w *world) viewed() int64 {
	w.t.Helper()
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'adoption_report_viewed'`)
}

func (w *world) seeded() ([]int64, int64) {
	w.t.Helper()
	all := w.people(20)
	admin := w.admin(all)
	w.turns(w.ws, ids(0, 10, all), day, "cli", 2, 3, 4)
	s := w.shelf(w.ws, 0)
	w.apps(s, ids(0, 10, all), 0, 1)
	w.cards(s, ids(0, 10, all), 1, 1)
	for _, u := range ids(0, 10, all) {
		w.conversation(w.ws, u, "", noon)
	}
	w.group("Shown Team", ids(0, 12, all))
	w.group("Hidden Pair", ids(12, 14, all))
	return all, admin
}

func TestTheOverviewIsTheUsageAndTheCreatedReportsOfOneSnapshotJoinedByGroup(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	w.minutesPerTurn(7)
	got, err := w.view(admin, RangeInput{From: str(span), To: str(day)})
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, got)
	usage, made := w.usage(5), w.made(5)
	if got.From != span || got.To != day || got.MinGroup != 5 || got.Suppressed {
		t.Fatalf("header = %+v", got)
	}
	if !reflect.DeepEqual(got.Workspace.Usage, *usage.Workspace) || !reflect.DeepEqual(got.Workspace.Created, *made.Workspace) || !reflect.DeepEqual(got.Workspace.Conversations, *made.Conversations) {
		t.Fatalf("workspace = %+v", got.Workspace)
	}
	if len(got.Groups) != 2 || got.Groups[0].Status != StatusShown || *got.Groups[0].Name != "Shown Team" ||
		!reflect.DeepEqual(got.Groups[0].Usage, usage.Groups[0].Figures) || !reflect.DeepEqual(got.Groups[0].Created, made.Groups[0].Figures) {
		t.Fatalf("groups = %+v", got.Groups)
	}
	if g := got.Groups[1]; g.Position != 2 || g.Status != StatusSuppressed || g.Name != nil || g.Usage != nil || g.Created != nil {
		t.Fatalf("the small group = %+v", g)
	}
	if got.Workspace.Usage.Estimate == nil || got.Workspace.Usage.Estimate.Basis != BasisEstimate || got.Workspace.Usage.Estimate.Minutes != 140 {
		t.Fatalf("estimate = %+v", got.Workspace.Usage.Estimate)
	}
}

func TestTheWorkspacesOwnSettingsDecideTheMinimumAndTheEstimate(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	got, err := w.view(admin, RangeInput{From: str(span), To: str(day)})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(got)
	if got.MinGroup != 5 || strings.Contains(string(body), "estimate") {
		t.Fatalf("defaults: min %d, body %s", got.MinGroup, body)
	}
	w.exec(`INSERT INTO adoption_settings (workspace_id, min_group_size, minutes_per_turn, version) VALUES (?, 11, NULL, 1)`, w.ws)
	got, err = w.view(admin, RangeInput{From: str(span), To: str(day)})
	if err != nil {
		t.Fatal(err)
	}
	if got.MinGroup != 11 || got.Groups[0].Status != StatusShown || got.Groups[0].Usage.Members.Status != StatusSuppressed {
		t.Fatalf("min 11: %+v", got.Groups[0])
	}
	w.exec(`UPDATE adoption_settings SET min_group_size = 25 WHERE workspace_id = ?`, w.ws)
	got, err = w.view(admin, RangeInput{From: str(span), To: str(day)})
	if err != nil || !got.Suppressed || got.Workspace != nil || got.Groups == nil || len(got.Groups) != 0 {
		t.Fatalf("min 25 = %+v, %v", got, err)
	}
}

func TestWithNoRangeTheLast30DaysEndingTodayAreRead(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	got, err := w.view(admin, RangeInput{})
	if err != nil {
		t.Fatal(err)
	}
	if got.From != "2026-11-19" || got.To != "2026-12-18" {
		t.Fatalf("range = %s..%s", got.From, got.To)
	}
	var details string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'adoption_report_viewed'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if details != `{"days":30}` {
		t.Fatalf("details = %s", details)
	}
	if got, err := w.view(admin, RangeInput{To: str("2026-12-10")}); err != nil || got.From != "2026-11-11" {
		t.Fatalf("only an end: %+v %v", got, err)
	}
}

func TestTheRangeIsAtMost92DaysAndNoneStartsBeforeTheLast400(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	cases := []struct {
		name     string
		from, to string
		ok       bool
		days     string
	}{
		{"92 days", "2026-09-18", "2026-12-18", true, `{"days":92}`},
		{"93 days", "2026-09-17", "2026-12-18", false, ""},
		{"one day", "2026-12-18", "2026-12-18", true, `{"days":1}`},
		{"the 400th day back", "2025-11-13", "2025-11-13", true, `{"days":1}`},
		{"the day before it", "2025-11-12", "2025-11-12", false, ""},
		{"backwards", "2026-12-18", "2026-12-17", false, ""},
		{"not a day", "2026-12-1", "2026-12-17", false, ""},
		{"a time", "2026-12-01T00:00:00Z", "2026-12-17", false, ""},
		{"nothing before an end", "", "2026-12-17", false, ""},
	}
	for _, tc := range cases {
		before := w.viewed()
		_, err := w.view(admin, RangeInput{From: str(tc.from), To: str(tc.to)})
		if tc.ok != (err == nil) || (!tc.ok && !errors.Is(err, ErrRange)) {
			t.Errorf("%s: err = %v", tc.name, err)
			continue
		}
		if !tc.ok {
			if w.viewed() != before {
				t.Errorf("%s: a refused range recorded an event", tc.name)
			}
			continue
		}
		var details string
		if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'adoption_report_viewed' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil || details != tc.days {
			t.Errorf("%s: details = %s, %v", tc.name, details, err)
		}
	}
}

func TestAViewIsRecordedOnceWithOnlyTheLengthOfTheRangeAndNoSecret(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	if _, err := w.view(admin, RangeInput{From: str(span), To: str(day)}); err != nil {
		t.Fatal(err)
	}
	if w.viewed() != 1 {
		t.Fatalf("%d events, want one", w.viewed())
	}
	var actor, target int64
	var targetType, details string
	if err := w.db.QueryRow(`SELECT actor_id, target_type, target_id, details FROM audit_events WHERE action = 'adoption_report_viewed'`).Scan(&actor, &targetType, &target, &details); err != nil {
		t.Fatal(err)
	}
	if actor != admin || targetType != "workspace" || target != w.ws || details != `{"days":17}` {
		t.Fatalf("row = %d %s %d %s", actor, targetType, target, details)
	}
	for _, leak := range []string{span, day, "Shown Team", "Hidden Pair", "Seeded"} {
		if strings.Contains(details, leak) {
			t.Fatalf("%q is in the event %s", leak, details)
		}
	}
	audittest.NoSecrets(t, w.db, map[string]string{"a member's email": "seeded-1@example.test", "a group's name": "Shown Team", "a person's name": "Seeded Person 2"})
}

func TestWhoIsNotAWorkspaceAdminGetsNoReportAndRecordsNothing(t *testing.T) {
	w := newWorld(t)
	all, _ := w.seeded()
	stranger := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('stranger@example.test', 'Stranger', 'x') RETURNING id`)
	otherAdmin := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('other@example.test', 'Other', 'x') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.two, otherAdmin)
	disabled := all[1]
	w.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, w.ws, disabled)
	w.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, disabled)
	for name, actor := range map[string]int64{"a member": all[2], "a stranger": stranger, "another workspace's admin": otherAdmin, "a disabled admin": disabled, "nobody": 0} {
		got, err := w.view(actor, RangeInput{From: str(span), To: str(day)})
		if !errors.Is(err, ErrNotAdmin) || !reflect.DeepEqual(got, Overview{}) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	if w.viewed() != 0 {
		t.Fatalf("a refused view recorded %d events", w.viewed())
	}
}

func TestAnAdminDemotedBeforeTheEventIsWrittenGetsNoReportAndNoEvent(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	if _, err := w.svc.readOverview(context.Background(), w.ws, admin, span, day); err != nil {
		t.Fatal(err)
	}
	w.exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, w.ws, admin)
	if err := w.svc.recordView(context.Background(), w.ws, admin, span, day); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("recordView = %v", err)
	}
	if w.viewed() != 0 {
		t.Fatal("an event was recorded for a demoted admin")
	}
}

func TestAnotherWorkspacesUsageAppsCardsAndConversationsNeverMoveAnOverviewNumber(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	before, err := w.view(admin, RangeInput{From: str(span), To: str(day)})
	if err != nil {
		t.Fatal(err)
	}
	s := w.shelf(w.two, 0)
	for i := range 12 {
		u := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES (?, 'Rae', 'x') RETURNING id`, fmt.Sprintf("rae-%d@example.test", i))
		w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.two, u)
		w.turns(w.two, []int64{u}, day, "cli", 9, 9, 9)
		w.conversation(w.two, u, "", noon)
		w.app(s.shared, u, 0, noon)
		w.card(s.board, u, 1, noon)
	}
	after, err := w.view(admin, RangeInput{From: str(span), To: str(day)})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("another workspace moved a number:\n%+v\n%+v", before.Workspace, after.Workspace)
	}
}

func TestTheOverviewReplyHoldsOnlyCountsLabelsAndGroupNames(t *testing.T) {
	allowed := []string{
		"Overview.From", "Overview.To", "Overview.MinGroup", "Overview.Suppressed", "Overview.Workspace", "Overview.Groups",
		"OverviewFigures.Usage", "OverviewFigures.Created", "OverviewFigures.Conversations",
		"OverviewGroup.Position", "OverviewGroup.Status", "OverviewGroup.Name", "OverviewGroup.Usage", "OverviewGroup.Created",
		"Figures.Members", "Figures.AgentUsers", "Figures.Turns", "Figures.InputTokens", "Figures.OutputTokens", "Figures.Estimate",
		"Estimate.Basis", "Estimate.MinutesPerTurn", "Estimate.Turns", "Estimate.Minutes", "Estimate.AtLeast",
		"MadeFigures.Apps", "MadeFigures.Cards", "Made.Total", "Made.ByAgent", "Made.ByPerson",
		"Started.Total", "Started.Manual", "Started.App", "Started.Routine",
		"Figure.Status", "Figure.Value",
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
	walk(reflect.TypeOf(Overview{}))
	slices.Sort(found)
	want := slices.Clone(allowed)
	slices.Sort(want)
	if !slices.Equal(found, want) {
		t.Fatalf("the reply's fields changed: add a field only if it is a count, a closed label or a shown group's name, never a person\nhave %v\nallowed %v", found, want)
	}
}

func TestASeededOverviewsJSONHoldsNoSeededNameEmailTitleOrSuppressedGroupName(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	got, err := w.view(admin, RangeInput{From: str(span), To: str(day)})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"Seeded Person", "seeded-", "example.test", "Hidden Pair", "Seed Workspace", "Secret Project Space", "Seeded Title", "Seeded App", "Seeded Card", `"id"`, `"user_id"`, `"email"`} {
		if strings.Contains(string(body), leak) {
			t.Fatalf("%q is in %s", leak, body)
		}
	}
	if !strings.Contains(string(body), "Shown Team") {
		t.Fatalf("a shown group's name is missing from %s", body)
	}
}

func TestJoiningTwoReadersThatDisagreeIsAnErrorAndNotAReport(t *testing.T) {
	who := str("Team")
	figures := &Figures{}
	made := &MadeFigures{}
	base := func() (Report, MadeReport) {
		return Report{From: span, To: day, MinGroup: 5, Workspace: figures, Groups: []Group{{Position: 1, Status: StatusShown, Name: who, Figures: figures}}},
			MadeReport{From: span, To: day, MinGroup: 5, Workspace: made, Conversations: &Started{}, Groups: []MadeGroup{{Position: 1, Status: StatusShown, Name: who, Figures: made}}}
	}
	if _, err := join(base()); err != nil {
		t.Fatalf("matching readers: %v", err)
	}
	cases := map[string]func(*Report, *MadeReport){
		"a different number of groups": func(_ *Report, m *MadeReport) { m.Groups = nil },
		"a different position":         func(_ *Report, m *MadeReport) { m.Groups[0].Position = 2 },
		"a different group status":     func(_ *Report, m *MadeReport) { m.Groups[0].Status = StatusSuppressed },
		"a different suppression":      func(_ *Report, m *MadeReport) { m.Suppressed = true },
		"no made workspace":            func(_ *Report, m *MadeReport) { m.Workspace = nil },
		"no conversations":             func(_ *Report, m *MadeReport) { m.Conversations = nil },
		"no usage workspace":           func(r *Report, _ *MadeReport) { r.Workspace = nil },
	}
	for name, change := range cases {
		r, m := base()
		change(&r, &m)
		if got, err := join(r, m); !errors.Is(err, errGroupsDiffer) || !reflect.DeepEqual(got, Overview{}) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

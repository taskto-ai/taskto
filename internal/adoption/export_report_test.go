package adoption

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit/audittest"
)

func (w *world) export(actor int64, format string, in RangeInput) (ExportFile, error) {
	w.t.Helper()
	return w.svc.Export(context.Background(), w.ws, actor, ExportInput{RangeInput: in, Format: &format})
}

func (w *world) exported() int64 {
	w.t.Helper()
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'adoption_report_exported'`)
}

func (w *world) csvRows(file ExportFile) [][]string {
	w.t.Helper()
	rows, err := csv.NewReader(bytes.NewReader(file.Body)).ReadAll()
	if err != nil {
		w.t.Fatal(err)
	}
	return rows
}

func TestTheJSONExportIsTheReportThePageShowsFigureForFigure(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	w.minutesPerTurn(7)
	in := RangeInput{From: str(span), To: str(day)}
	page, err := w.view(admin, in)
	if err != nil {
		t.Fatal(err)
	}
	file, err := w.export(admin, "json", in)
	if err != nil {
		t.Fatal(err)
	}
	var got Overview
	if err := json.Unmarshal(file.Body, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, page) || file.ContentType != "application/json" || file.Name != "adoption-report-"+span+"_"+day+".json" {
		t.Fatalf("export = %s %q\npage = %+v", file.Body, file.Name, page)
	}
	if got.Workspace.Usage.Estimate == nil || got.Workspace.Usage.Estimate.Basis != BasisEstimate {
		t.Fatalf("the estimate lost its basis: %+v", got.Workspace.Usage.Estimate)
	}
}

func TestTheCSVExportHasClosedColumnsAndEveryFigureOfThePage(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	w.minutesPerTurn(7)
	in := RangeInput{From: str(span), To: str(day)}
	page, err := w.view(admin, in)
	if err != nil {
		t.Fatal(err)
	}
	file, err := w.export(admin, "csv", in)
	if err != nil {
		t.Fatal(err)
	}
	rows := w.csvRows(file)
	if !reflect.DeepEqual(rows[0], csvHeader) || !strings.HasPrefix(file.ContentType, "text/csv") || file.Name != "adoption-report-"+span+"_"+day+".csv" {
		t.Fatalf("header = %v, type %q, name %q", rows[0], file.ContentType, file.Name)
	}
	type key struct{ scope, position, group, metric string }
	seen := map[key][]string{}
	for _, r := range rows[1:] {
		if len(r) != len(csvHeader) || r[0] != span || r[1] != day {
			t.Fatalf("row = %v", r)
		}
		seen[key{r[2], r[3], r[4], r[5]}] = r
	}
	check := func(scope, position, group, metric string, f Figure) {
		t.Helper()
		r, ok := seen[key{scope, position, group, metric}]
		if !ok {
			t.Fatalf("no row for %s %s %s %s", scope, position, group, metric)
		}
		want := string(f.Status)
		if f.Status == StatusShown {
			want = strconv.FormatInt(*f.Value, 10)
		}
		if r[6] != string(f.Status) || r[7] != want {
			t.Fatalf("%s %s %s: row %v, figure %+v", scope, group, metric, r, f)
		}
	}
	u, c, v := page.Workspace.Usage, page.Workspace.Created, page.Workspace.Conversations
	check("workspace", "", "", "members", u.Members)
	check("workspace", "", "", "agent_users", u.AgentUsers)
	check("workspace", "", "", "turns", u.Turns)
	check("workspace", "", "", "input_tokens", u.InputTokens)
	check("workspace", "", "", "output_tokens", u.OutputTokens)
	check("workspace", "", "", "apps_total", c.Apps.Total)
	check("workspace", "", "", "cards_by_person", c.Cards.ByPerson)
	check("workspace", "", "", "conversations_total", v.Total)
	check("workspace", "", "", "conversations_routine", v.Routine)
	g := page.Groups[0]
	check("group", "1", *g.Name, "members", g.Usage.Members)
	check("group", "1", *g.Name, "turns", g.Usage.Turns)
	check("group", "1", *g.Name, "apps_by_agent", g.Created.Apps.ByAgent)
	est := seen[key{"workspace", "", "", "estimate_minutes"}]
	if est == nil || est[8] != "estimate" || est[7] != strconv.FormatInt(u.Estimate.Minutes, 10) || est[9] != "false" {
		t.Fatalf("estimate row = %v", est)
	}
	if per := seen[key{"workspace", "", "", "estimate_minutes_per_turn"}]; per == nil || per[7] != "7" || per[8] != "estimate" {
		t.Fatalf("minutes per turn row = %v", per)
	}
}

func TestASuppressedFigureAndGroupAreTheTextSuppressedAndNeverEmptyOrZero(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	w.exec(`INSERT INTO adoption_settings (workspace_id, min_group_size, minutes_per_turn, version) VALUES (?, 11, NULL, 1)`, w.ws)
	for _, format := range []string{"csv", "json"} {
		file, err := w.export(admin, format, RangeInput{From: str(span), To: str(day)})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(file.Body), "Hidden Pair") {
			t.Fatalf("%s holds the name of a suppressed group", format)
		}
	}
	file, _ := w.export(admin, "csv", RangeInput{From: str(span), To: str(day)})
	suppressed := 0
	for _, r := range w.csvRows(file)[1:] {
		if r[7] == "" {
			t.Fatalf("an empty value: %v", r)
		}
		if r[6] == "suppressed" {
			suppressed++
			if r[7] != "suppressed" {
				t.Fatalf("a suppressed figure reads %q: %v", r[7], r)
			}
		}
	}
	if suppressed == 0 {
		t.Fatal("the seeded run suppressed nothing")
	}
	w.exec(`UPDATE adoption_settings SET min_group_size = 25 WHERE workspace_id = ?`, w.ws)
	file, err := w.export(admin, "csv", RangeInput{From: str(span), To: str(day)})
	if err != nil {
		t.Fatal(err)
	}
	rows := w.csvRows(file)
	if len(rows) != 3 || rows[2][2] != "workspace" || rows[2][5] != "workspace" || rows[2][6] != "suppressed" || rows[2][7] != "suppressed" {
		t.Fatalf("a suppressed workspace = %v", rows)
	}
}

func TestAGroupNameThatLooksLikeAFormulaIsWrittenAsText(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	admin := w.admin(all)
	w.turns(w.ws, ids(0, 10, all), day, "cli", 2, 3, 4)
	names := []string{"=HYPERLINK(\"http://x\")", "+SUM(1)", "-2+3", "@cmd", "\t=1", "\r=1", "  =1", "Plain"}
	for _, n := range names {
		w.group(n, ids(0, 10, all))
	}
	file, err := w.export(admin, "csv", RangeInput{From: str(span), To: str(day)})
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, r := range w.csvRows(file)[1:] {
		if r[2] != "group" {
			continue
		}
		cell := r[4]
		found[cell] = true
		if first := strings.TrimLeft(cell, " ")[0]; strings.ContainsRune("=+-@\t\r", rune(first)) {
			t.Fatalf("a cell starts with %q: %q", first, cell)
		}
	}
	for _, n := range names {
		want := n
		if n != "Plain" {
			want = "'" + n
		}
		if !found[want] {
			t.Fatalf("no cell %q in %v", want, found)
		}
	}
}

func TestTheExportsHoldNoSeededNameOrEmailAndEveryNameIsAShownGroupsOnly(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	for _, format := range []string{"json", "csv"} {
		file, err := w.export(admin, format, RangeInput{From: str(span), To: str(day)})
		if err != nil {
			t.Fatal(err)
		}
		body := string(file.Body)
		for _, banned := range []string{"seeded-", "Seeded Person", "example.test", "Hidden Pair"} {
			if strings.Contains(body, banned) {
				t.Fatalf("%s holds %q", format, banned)
			}
		}
		if !strings.Contains(body, "Shown Team") {
			t.Fatalf("%s lost the shown group", format)
		}
	}
	audittest.NoSecrets(t, w.db, map[string]string{"a member's email": "seeded-1@example.test", "a group's name": "Shown Team", "a person's name": "Seeded Person 2"})
}

func TestAnExportIsOneAuditEventWithTheFormatAndTheDaysAndNothingElse(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	if _, err := w.export(admin, "csv", RangeInput{From: str(span), To: str(day)}); err != nil {
		t.Fatal(err)
	}
	if w.exported() != 1 || w.viewed() != 0 {
		t.Fatalf("%d exports, %d views", w.exported(), w.viewed())
	}
	var actor, target int64
	var targetType, details string
	if err := w.db.QueryRow(`SELECT actor_id, target_type, target_id, details FROM audit_events WHERE action = 'adoption_report_exported'`).Scan(&actor, &targetType, &target, &details); err != nil {
		t.Fatal(err)
	}
	if actor != admin || targetType != "workspace" || target != w.ws || details != `{"days":17,"format":"csv"}` {
		t.Fatalf("event = %d %s %d %s", actor, targetType, target, details)
	}
}

func TestARefusedExportRecordsNothingAndGivesNoFile(t *testing.T) {
	w := newWorld(t)
	all, admin := w.seeded()
	member := all[5]
	bad := []struct {
		name   string
		actor  int64
		format *string
		in     RangeInput
		want   error
	}{
		{"a member", member, str("csv"), RangeInput{}, ErrNotAdmin},
		{"no format", admin, nil, RangeInput{}, ErrFormat},
		{"an unknown format", admin, str("xml"), RangeInput{}, ErrFormat},
		{"an upper case format", admin, str("CSV"), RangeInput{}, ErrFormat},
		{"a range too long", admin, str("json"), RangeInput{From: str("2026-01-01"), To: str(day)}, ErrRange},
		{"a start after the end", admin, str("json"), RangeInput{From: str(day), To: str(span)}, ErrRange},
		{"a stranger", 999999, str("json"), RangeInput{From: str(span), To: str(day)}, ErrNotAdmin},
	}
	for _, c := range bad {
		file, err := w.svc.Export(context.Background(), w.ws, c.actor, ExportInput{RangeInput: c.in, Format: c.format})
		if !errors.Is(err, c.want) || file.Body != nil {
			t.Errorf("%s: %v, %d bytes", c.name, err, len(file.Body))
		}
	}
	if w.exported() != 0 {
		t.Fatalf("%d events for refused requests", w.exported())
	}
}

func TestAnAdminWhoLostTheRoleGetsNoExportAndTheRoleIsReadInTheTransaction(t *testing.T) {
	w := newWorld(t)
	_, admin := w.seeded()
	w.exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, w.ws, admin)
	if _, err := w.export(admin, "json", RangeInput{From: str(span), To: str(day)}); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("err = %v", err)
	}
	w.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, w.ws, admin)
	w.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00Z' WHERE id = ?`, admin)
	if _, err := w.export(admin, "json", RangeInput{From: str(span), To: str(day)}); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("a disabled admin: %v", err)
	}
	if w.exported() != 0 {
		t.Fatal("a refusal recorded an event")
	}
}

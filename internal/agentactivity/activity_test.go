package agentactivity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

var today = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

type world struct {
	t     *testing.T
	db    *sql.DB
	svc   *Service
	ann   int64
	bob   int64
	cy    int64
	ws    int64
	other int64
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
	w.ann = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('ann@example.com', 'Ann', 'x') RETURNING id`)
	w.bob = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'bob', 'x') RETURNING id`)
	w.cy = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('cy@example.com', 'Cy', 'x') RETURNING id`)
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	w.other = w.scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, w.ann)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.bob)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.cy)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.other, w.bob)
	w.exec(`UPDATE workspaces SET agent_activity_by_name = 1`)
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

func (w *world) usage(user any, workspace int64, day, source, engine string, in, out, read, write any, turns int) {
	w.t.Helper()
	w.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, turns)
		VALUES (?, ?, ?, ?, ?, '', '', ?, ?, ?, ?, ?)`, user, workspace, day, source, engine, in, out, read, write, turns)
}

func (w *world) funded(user any, workspace int64, day, source, engine, funding string) {
	w.t.Helper()
	w.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, turns)
		VALUES (?, ?, ?, ?, ?, '', ?, 1, 1, 1)`, user, workspace, day, source, engine, funding)
}

func (w *world) report(from, to string) Report {
	w.t.Helper()
	r, err := w.svc.View(context.Background(), w.ws, w.ann, from, to)
	if err != nil {
		w.t.Fatal(err)
	}
	nonnull.Require(w.t, r)
	return r
}

func member(r Report, name string) Member {
	for _, m := range r.Members {
		if m.Name == name {
			return m
		}
	}
	return Member{}
}

func TestAReportHoldsEachMembersDaysByNameWithUnknownCountsAsNull(t *testing.T) {
	w := newWorld(t)
	w.usage(w.bob, w.ws, "2026-12-17", "cli", "claude", 100, 50, 10, nil, 2)
	w.usage(w.bob, w.ws, "2026-12-17", "agent", "pi", 7, 3, nil, nil, 1)
	w.usage(w.bob, w.ws, "2026-12-18", "agent", "pi", nil, nil, nil, nil, 1)
	w.usage(w.cy, w.ws, "2026-12-17", "agent", "pi", 1, 2, nil, nil, 1)
	w.usage(w.bob, w.other, "2026-12-17", "agent", "elsewhere", 9000, 9000, 9000, 9000, 9)
	r := w.report("2026-12-01", "2026-12-18")

	if len(r.Members) != 3 || r.Members[0].Name != "Ann" || r.Members[1].Name != "bob" || r.Members[2].Name != "Cy" {
		t.Fatalf("members = %+v", r.Members)
	}
	bob := member(r, "bob")
	if bob.ID != w.bob || len(bob.Days) != 2 {
		t.Fatalf("bob = %+v", bob)
	}
	first := bob.Days[0]
	if first.Day != "2026-12-17" || first.Turns != 3 || *first.InputTokens != 107 || *first.OutputTokens != 53 || *first.CacheReadTokens != 10 || first.CacheWriteTokens != nil {
		t.Fatalf("first day = %+v", first)
	}
	if !slices.Equal(first.Engines, []string{"claude", "openai-compatible"}) {
		t.Fatalf("engines = %v", first.Engines)
	}
	second := bob.Days[1]
	if second.InputTokens != nil || second.OutputTokens != nil || second.CacheReadTokens != nil || second.CacheWriteTokens != nil || second.Turns != 1 {
		t.Fatalf("unknown counts must be null, never zero: %+v", second)
	}
	if got := member(r, "Ann"); len(got.Days) != 0 {
		t.Fatalf("a member with no activity has days: %+v", got)
	}
	if len(r.Workspace.Days) != 0 {
		t.Fatalf("another workspace's usage reached this report: %+v", r.Workspace)
	}
}

func TestUsageWithNoPersonIsTheWorkspacesOwnBucketNeverAPerson(t *testing.T) {
	w := newWorld(t)
	w.usage(nil, w.ws, "2026-12-17", "embeddings", "openai", 500, 0, nil, nil, 0)
	w.usage(nil, w.other, "2026-12-17", "embeddings", "openai", 999, 0, nil, nil, 0)
	w.usage(w.bob, w.ws, "2026-12-17", "agent", "pi", 1, 1, nil, nil, 1)
	r := w.report("2026-12-17", "2026-12-17")
	if len(r.Workspace.Days) != 1 || *r.Workspace.Days[0].InputTokens != 500 || !slices.Equal(r.Workspace.Days[0].Engines, []string{"openai-compatible"}) {
		t.Fatalf("workspace bucket = %+v", r.Workspace)
	}
	for _, m := range r.Members {
		for _, d := range m.Days {
			if d.InputTokens != nil && *d.InputTokens == 500 {
				t.Fatalf("workspace spend credited to %s", m.Name)
			}
		}
	}
	if len(member(r, "bob").Days) != 1 {
		t.Fatalf("bob = %+v", member(r, "bob"))
	}
}

func TestToolCallsAndDenialsAreCountedPerPersonPerDay(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for range 3 {
		if err := w.svc.ToolCall(ctx, w.ws, w.bob, "read_doc"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.svc.ToolCall(ctx, w.ws, w.bob, "write_doc"); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.ToolCall(ctx, w.ws, w.cy, "read_doc"); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.ToolCall(ctx, w.other, w.bob, "read_doc"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := w.svc.Denial(ctx, w.ws, w.bob, agentpolicy.ReasonToolClass); err != nil {
			t.Fatal(err)
		}
	}
	r := w.report("2026-12-18", "2026-12-18")
	bob := member(r, "bob")
	if len(bob.Days) != 1 || bob.Days[0].Day != "2026-12-18" {
		t.Fatalf("bob = %+v", bob)
	}
	d := bob.Days[0]
	if !slices.Equal(d.Tools, []ToolCount{{"read_doc", 3}, {"write_doc", 1}}) || !slices.Equal(d.Denials, []DenialCount{{"tool_class_denied", 2}}) {
		t.Fatalf("counts = %+v", d)
	}
	if d.InputTokens != nil || d.Turns != 0 {
		t.Fatalf("a day with only tool calls invents usage: %+v", d)
	}
	if got := member(r, "Cy").Days[0].Tools; !slices.Equal(got, []ToolCount{{"read_doc", 1}}) {
		t.Fatalf("cy = %+v", got)
	}
}

func TestOnlyRegisteredShapesAreCounted(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for name, err := range map[string]error{
		"empty tool":     w.svc.ToolCall(ctx, w.ws, w.bob, ""),
		"long tool":      w.svc.ToolCall(ctx, w.ws, w.bob, strings.Repeat("a", maxNameLength+1)),
		"no person":      w.svc.ToolCall(ctx, w.ws, 0, "read_doc"),
		"no workspace":   w.svc.ToolCall(ctx, 0, w.bob, "read_doc"),
		"unknown rule":   w.svc.Denial(ctx, w.ws, w.bob, agentpolicy.Reason("a prompt someone typed")),
		"denial no user": w.svc.Denial(ctx, w.ws, 0, agentpolicy.ReasonModel),
	} {
		if !errors.Is(err, errInvalid) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if n := w.scalar(`SELECT count(*) FROM agent_activity_daily`); n != 0 {
		t.Fatalf("%d rows from refused counters", n)
	}
}

func TestACallNeverPrunesAndTheSweepKeepsExactly400DaysForEveryone(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	old := today.AddDate(0, 0, -401).Format(dayFormat)
	kept := today.AddDate(0, 0, -400).Format(dayFormat)
	w.exec(`INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (?, ?, ?, 'tool', 'read_doc', 4), (?, ?, ?, 'tool', 'read_doc', 4)`,
		w.bob, w.ws, old, w.bob, w.ws, kept)
	w.exec(`INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (?, ?, ?, 'tool', 'read_doc', 4)`, w.cy, w.ws, old)
	if err := w.svc.ToolCall(ctx, w.ws, w.bob, "read_doc"); err != nil {
		t.Fatal(err)
	}
	if n := w.scalar(`SELECT count(*) FROM agent_activity_daily WHERE day = ?`, old); n != 2 {
		t.Fatalf("a call pruned: %d old rows left, want 2", n)
	}
	removed, err := w.svc.Sweep(ctx)
	if err != nil || removed != 2 {
		t.Fatalf("sweep = %d, %v", removed, err)
	}
	if n := w.scalar(`SELECT count(*) FROM agent_activity_daily WHERE day = ?`, old); n != 0 {
		t.Fatal("the sweep left a row older than 400 days, of a member who made no call")
	}
	if n := w.scalar(`SELECT count(*) FROM agent_activity_daily WHERE day = ?`, kept); n != 1 {
		t.Fatal("a row of exactly 400 days was removed")
	}
	if n := w.scalar(`SELECT count(*) FROM agent_activity_daily WHERE day = ?`, today.Format(dayFormat)); n != 1 {
		t.Fatal("today's counter was removed")
	}
}

func TestTheSweepRemovesInBatchesUntilNothingIsOld(t *testing.T) {
	w := newWorld(t)
	old := today.AddDate(0, 0, -500)
	for i := range pruneBatch*2 + 5 {
		w.exec(`INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (?, ?, ?, 'tool', ?, 1)`,
			w.bob, w.ws, old.Format(dayFormat), "tool_"+strconv.Itoa(i))
	}
	removed, err := w.svc.Sweep(context.Background())
	if err != nil || removed != pruneBatch*2+5 {
		t.Fatalf("sweep = %d, %v", removed, err)
	}
	if n := w.scalar(`SELECT count(*) FROM agent_activity_daily`); n != 0 {
		t.Fatalf("%d rows left", n)
	}
}

func TestRetainSweepsOnStartAndStopsWithItsContext(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (?, ?, ?, 'tool', 'read_doc', 1)`,
		w.cy, w.ws, today.AddDate(0, 0, -450).Format(dayFormat))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.svc.Retain(ctx, time.Hour)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for w.scalar(`SELECT count(*) FROM agent_activity_daily`) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the retention loop did not sweep")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the retention loop did not stop")
	}
}

func TestCountersGoWithThePersonAndTheWorkspace(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	dan := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('dan@example.com', 'Dan', 'x') RETURNING id`)
	if err := w.svc.ToolCall(ctx, w.ws, dan, "read_doc"); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM users WHERE id = ?`, dan)
	if n := w.scalar(`SELECT count(*) FROM agent_activity_daily WHERE user_id = ?`, dan); n != 0 {
		t.Fatalf("%d counters outlived the account", n)
	}
	if err := w.svc.ToolCall(ctx, w.ws, w.bob, "read_doc"); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.ws)
	if n := w.scalar(`SELECT count(*) FROM agent_activity_daily`); n != 0 {
		t.Fatalf("%d counters outlived the workspace", n)
	}
}

func TestEnginesAreAClosedSetNeverAMembersChosenName(t *testing.T) {
	w := newWorld(t)
	day := "2026-12-17"
	w.funded(w.bob, w.ws, day, "agent", "u"+strconv.FormatInt(w.bob, 10)+"-Bobs-SECRET-endpoint", "personal_provider")
	w.funded(w.bob, w.ws, day, "agent", "ws"+strconv.FormatInt(w.ws, 10)+"-Company-SECRET-key", "workspace_key")
	w.funded(w.bob, w.ws, day, "agent", "my-custom-SECRET", "")
	w.funded(w.bob, w.ws, day, "cli", "claude", "personal_cli_login")
	w.funded(w.bob, w.ws, day, "cli", "codex", "workspace_cli_account")
	w.funded(w.bob, w.ws, day, "cli", "not-a-cli-SECRET", "paired_computer")
	w.funded(w.bob, w.ws, day, "dictation", "api", "workspace_key")
	w.funded(w.bob, w.ws, day, "speech", "SECRET-engine", "")
	w.funded(nil, w.ws, day, "embeddings", "ws"+strconv.FormatInt(w.ws, 10)+"-Embedder-SECRET", "workspace_key")
	r := w.report(day, day)
	want := []string{
		"api:workspace", "claude:personal", "cli:personal", "codex:workspace",
		"openai-compatible", "openai-compatible:personal", "openai-compatible:workspace", "other",
	}
	got := member(r, "bob").Days[0].Engines
	if !slices.Equal(got, want) {
		t.Fatalf("engines = %v, want %v", got, want)
	}
	if !slices.Equal(r.Workspace.Days[0].Engines, []string{"openai-compatible:workspace"}) {
		t.Fatalf("workspace engines = %v", r.Workspace.Days[0].Engines)
	}
	body, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "SECRET") || strings.Contains(string(body), "Bobs") || strings.Contains(string(body), "Company") {
		t.Fatalf("a chosen name reached the reply: %s", body)
	}
}

func TestTheReplySaysRefusalsAreRecorded(t *testing.T) {
	w := newWorld(t)
	if r := w.report("2026-12-17", "2026-12-17"); !r.DenialsRecorded {
		t.Fatal("the reply says refusals are not recorded")
	}
	body, err := json.Marshal(w.report("2026-12-17", "2026-12-17"))
	if err != nil || !strings.Contains(string(body), `"denials_recorded":true`) {
		t.Fatalf("body = %s, %v", body, err)
	}
}

func TestRoutineStateIsCountsOnly(t *testing.T) {
	w := newWorld(t)
	add := func(owner int64, paused, reason string) {
		var at any
		if paused != "" {
			at = paused
		}
		w.exec(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify, paused_at, paused_reason)
			VALUES (?, ?, 'SECRET-TITLE', 'SECRET-PROMPT', '{}', 'always', ?, ?)`, w.ws, owner, at, reason)
	}
	add(w.bob, "", "")
	add(w.bob, "", "")
	add(w.bob, "2026-12-01T00:00:00.000Z", "")
	add(w.bob, "2026-12-01T00:00:00.000Z", "calls")
	add(w.bob, "2026-12-01T00:00:00.000Z", "failures")
	add(w.bob, "2026-12-01T00:00:00.000Z", "admin")
	add(w.cy, "", "")
	r := w.report("2026-12-01", "2026-12-18")
	want := RoutineState{Active: 2, Paused: 4, PausedByCalls: 1, PausedByFailures: 1, PausedByAdmin: 1}
	if got := member(r, "bob").Routines; got != want {
		t.Fatalf("bob's routines = %+v", got)
	}
	if got := member(r, "Cy").Routines; got != (RoutineState{Active: 1}) {
		t.Fatalf("cy's routines = %+v", got)
	}
	if got := member(r, "Ann").Routines; got != (RoutineState{}) {
		t.Fatalf("ann's routines = %+v", got)
	}
}

func TestOnlyAnAdminOfTheWorkspaceReadsAReport(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for name, c := range map[string]struct{ ws, user int64 }{
		"a member":              {w.ws, w.bob},
		"no user":               {w.ws, 0},
		"an admin of the other": {w.other, w.ann},
	} {
		if _, err := w.svc.View(ctx, c.ws, c.user, "2026-12-01", "2026-12-18"); !errors.Is(err, ErrNotAdmin) {
			t.Errorf("%s = %v", name, err)
		}
	}
	w.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.ann)
	if _, err := w.svc.View(ctx, w.ws, w.ann, "2026-12-01", "2026-12-18"); !errors.Is(err, ErrNotAdmin) {
		t.Errorf("a disabled admin = %v", err)
	}
}

func TestTheDateRangeIsBounded(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct {
		req      viewRequest
		from, to string
		bad      bool
	}{
		{viewRequest{}, "2026-11-19", "2026-12-18", false},
		{viewRequest{From: "", To: "2026-06-30"}, "2026-06-01", "2026-06-30", false},
		{viewRequest{From: "2026-12-01", To: ""}, "2026-12-01", "2026-12-18", false},
		{viewRequest{From: "2026-09-18", To: "2026-12-18"}, "2026-09-18", "2026-12-18", false},
		{viewRequest{From: "2026-09-17", To: "2026-12-18"}, "", "", true},
		{viewRequest{From: "2025-11-13", To: "2025-11-13"}, "2025-11-13", "2025-11-13", false},
		{viewRequest{From: "2025-11-12", To: "2025-11-12"}, "", "", true},
		{viewRequest{From: "2026-12-18", To: "2026-12-17"}, "", "", true},
		{viewRequest{From: "2026-12-18", To: "2026-12-18"}, "2026-12-18", "2026-12-18", false},
		{viewRequest{From: "yesterday", To: ""}, "", "", true},
		{viewRequest{From: "", To: "2026-13-01"}, "", "", true},
		{viewRequest{From: "2026-1-1", To: ""}, "", "", true},
		{viewRequest{From: "2026-12-01T00:00:00Z", To: ""}, "", "", true},
		{viewRequest{From: "2026-01-01", To: ""}, "", "", true},
	} {
		from, to, err := w.svc.dayRange(c.req)
		if c.bad {
			var api *apierr.Error
			if !errors.As(err, &api) || api.Code != apierr.CodeAgentActivityRange {
				t.Errorf("%+v = %q %q %v", c.req, from, to, err)
			}
			continue
		}
		if err != nil || from != c.from || to != c.to {
			t.Errorf("%+v = %q %q %v, want %q %q", c.req, from, to, err, c.from, c.to)
		}
	}
}

func TestTheReplyHoldsOnlyMetadataFields(t *testing.T) {
	allowed := []string{
		"Report.From", "Report.To", "Report.DenialsRecorded", "Report.ByName", "Report.Members", "Report.Workspace", "Report.Totals",
		"WorkspaceBucket.Days", "Totals.Routines", "Totals.PendingApprovals", "Totals.Days",
		"Member.ID", "Member.Name", "Member.Routines", "Member.PendingApprovals", "Member.Days",
		"ApprovalCount.Class", "ApprovalCount.Asked", "ApprovalCount.Allowed", "ApprovalCount.Denied", "ApprovalCount.Expired", "ApprovalCount.Unavailable", "ApprovalCount.Busy",
		"RoutineState.Active", "RoutineState.Paused", "RoutineState.PausedByCalls", "RoutineState.PausedByFailures", "RoutineState.PausedByAdmin",
		"Day.Day", "Day.Turns", "Day.InputTokens", "Day.OutputTokens", "Day.CacheReadTokens", "Day.CacheWriteTokens", "Day.Engines", "Day.Tools", "Day.Denials", "Day.Approvals", "Day.CloudFiles",
		"CloudFileCount.Source", "CloudFileCount.Listed", "CloudFileCount.Searched", "CloudFileCount.Read", "CloudFileCount.Sent",
		"ToolCount.Tool", "ToolCount.Calls",
		"DenialCount.Rule", "DenialCount.Count",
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
		t.Fatalf("the reply's fields changed: add a field only if it is a count, a name of a person or a closed code, never content\nhave %v\nallowed %v", found, want)
	}
}

func TestAViewRecordsOneEventWithTheNumberOfDaysAndARefusedViewRecordsNone(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	count := func() int64 {
		return w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_activity_viewed'`)
	}
	if count() != 0 {
		t.Fatalf("%d events before any view", count())
	}
	if _, err := w.svc.View(ctx, w.ws, w.ann, "2026-12-01", "2026-12-18"); err != nil {
		t.Fatal(err)
	}
	var details string
	var actor, target int64
	if err := w.db.QueryRow(`SELECT details, actor_id, target_id FROM audit_events WHERE action = 'agent_activity_viewed'`).Scan(&details, &actor, &target); err != nil {
		t.Fatal(err)
	}
	if details != `{"days":18}` || actor != w.ann || target != w.ws {
		t.Fatalf("event = %s actor %d target %d", details, actor, target)
	}
	for name, c := range map[string]struct{ ws, user int64 }{
		"a member": {w.ws, w.bob}, "a stranger": {w.ws, 9999}, "an admin of another workspace": {w.other, w.ann},
	} {
		if _, err := w.svc.View(ctx, c.ws, c.user, "2026-12-01", "2026-12-18"); !errors.Is(err, ErrNotAdmin) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if got := count(); got != 1 {
		t.Fatalf("%d events after refused views", got)
	}
}

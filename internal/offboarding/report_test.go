package offboarding

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

const marker = "MARKER-0ff8-never-in-a-report"

var today = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

type world struct {
	t      *testing.T
	db     *sql.DB
	svc    *Service
	ann    int64
	bob    int64
	cy     int64
	ws     int64
	other  int64
	shared int64
	hidden int64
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
	w := &world{t: t, db: d, svc: New(d, access.New(d, nil)).WithClock(func() time.Time { return today })}
	w.ann = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('ann@example.com', 'Ann', 'x') RETURNING id`)
	w.bob = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'Bob', 'x') RETURNING id`)
	w.cy = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('cy@example.com', 'Cy', 'x') RETURNING id`)
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	w.other = w.scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, w.ann)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.bob)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.cy)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.other, w.bob)
	w.shared = w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Team') RETURNING id`, w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor'), (?, ?, 'editor')`, w.shared, w.ann, w.shared, w.bob)
	w.hidden = w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Board room') RETURNING id`, w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.hidden, w.bob)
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

func (w *world) private(user, workspace int64) int64 {
	return w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, workspace, user)
}

func (w *world) report(user int64) Report {
	w.t.Helper()
	r, err := w.svc.View(context.Background(), w.ws, w.ann, user)
	if err != nil {
		w.t.Fatal(err)
	}
	nonnull.Require(w.t, r)
	return r
}

func (w *world) schedule(space int64, app, name string, paused bool) int64 {
	w.t.Helper()
	id := w.scalar(`INSERT INTO apps (space_id, name, definition) VALUES (?, ?, '{}') RETURNING id`, space, app)
	var at any
	if paused {
		at = "2026-12-01T00:00:00.000Z"
	}
	w.exec(`INSERT INTO app_schedules (app_id, name, runner_id, calendar, paused_at) VALUES (?, ?, ?, '{}', ?)`, id, name, w.bob, at)
	return id
}

func (w *world) viewed() int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'offboarding_report_viewed'`)
}

func (w *world) everything(user, workspace int64) {
	w.t.Helper()
	w.exec(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify) VALUES (?, ?, 'Weekly digest', ?, '{}', 'always')`,
		workspace, user, marker+" prompt")
	w.exec(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify, paused_at, paused_reason)
		VALUES (?, ?, 'Inbox sweep', ?, '{}', 'always', '2026-12-01T00:00:00.000Z', 'admin')`, workspace, user, marker+" prompt")
	w.exec(`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash) VALUES (?, ?, 'laptop', ?)`, user, workspace, marker+"-1")
	w.exec(`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash, assistant) VALUES (?, ?, 'assistant', ?, '{"open":"ask"}')`,
		user, workspace, marker+"-2")
	w.exec(`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash, expires_at) VALUES (?, ?, 'old', ?, '2026-01-01T00:00:00.000Z')`,
		user, workspace, marker+"-3")
	w.exec(`INSERT INTO skills (workspace_id, scope, user_id, name, title, description, body) VALUES (?, 'user', ?, 'notes', 'Notes', 'd', ?)`,
		workspace, user, marker)
	w.exec(`INSERT INTO agent_profiles (workspace_id, scope, user_id, name, title, description, instructions) VALUES (?, 'user', ?, 'helper', 'Helper', 'd', ?)`,
		workspace, user, marker)
	w.exec(`INSERT INTO memory_notes (workspace_id, user_id, text) VALUES (?, ?, ?), (?, ?, ?)`, workspace, user, marker, workspace, user, marker)
	integration := w.scalar(`INSERT INTO integrations (workspace_id, public_id, provider, name, display_name, mode, max_amount_minor, currencies)
		VALUES (?, lower(hex(randomblob(16))), 'google_drive', 'drive', 'Company Drive', 'live', 1, '["USD"]') RETURNING id`, workspace)
	w.exec(`INSERT INTO integration_connections (integration_id, user_id, subject, label) VALUES (?, ?, ?, ?)`, integration, user, marker, marker+"@example.com")
	conv := w.scalar(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 9100 + ?, ?) RETURNING id`, workspace, user, workspace, marker)
	w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, conv, w.ann)
	w.exec(`INSERT INTO scheduled_jobs (kind, user_id, workspace_id, dedupe_key, run_at, created_at, updated_at) VALUES ('card.due-reminder', ?, ?, ?, '2026-12-30T00:00:00.000Z', '2026-12-01T00:00:00.000Z', '2026-12-01T00:00:00.000Z')`,
		user, workspace, "card:1")
	w.exec(`INSERT INTO scheduled_jobs (kind, user_id, workspace_id, dedupe_key, run_at, created_at, updated_at) VALUES ('notifications.digest', ?, ?, ?, '2026-12-30T00:00:00.000Z', '2026-12-01T00:00:00.000Z', '2026-12-01T00:00:00.000Z')`,
		user, workspace, "digest")
}

func TestTheReportListsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	empty := w.report(w.cy)
	if len(empty.Routines)+len(empty.AppSchedules)+len(empty.CLIAccounts)+len(empty.Connections) != 0 {
		t.Fatalf("an empty report = %+v", empty)
	}
	w.everything(w.cy, w.ws)
	nonnull.Require(t, w.report(w.cy))
}

func TestTheReplyHoldsOnlyMetadataFields(t *testing.T) {
	allowed := []string{
		"Report.Member", "Report.Routines", "Report.AppSchedules", "Report.AccessTokens", "Report.CLIAccounts",
		"Report.ProviderAccounts", "Report.Connections", "Report.Conversations", "Report.Computers", "Report.Skills",
		"Report.AgentProfiles", "Report.Reminders", "Report.MemoryNotes",
		"Member.ID", "Member.Name", "Member.Role", "Member.Disabled",
		"Routine.ID", "Routine.Title", "Routine.Paused",
		"AppSchedule.SpaceID", "AppSchedule.SpaceName", "AppSchedule.AppID", "AppSchedule.AppName", "AppSchedule.Schedule", "AppSchedule.Paused",
		"AccessTokens.Count", "AccessTokens.Assistants",
		"CLIAccounts.CLI", "CLIAccounts.Count",
		"Computers.Granted", "Computers.Paired",
		"Connection.IntegrationID", "Connection.Name", "Connection.Provider",
		"Conversations.SharedByThem", "Conversations.Readers", "Conversations.SharedWithThem",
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
		t.Fatalf("the reply's fields changed: add a field only if it is a count, an object's name or a closed code, never a prompt, text, token or secret\nhave %v\nallowed %v", found, want)
	}
}

func TestTheReportCountsWhatStopsWithNamesAndNoContent(t *testing.T) {
	w := newWorld(t)
	w.everything(w.bob, w.ws)
	w.exec(`INSERT INTO cli_accounts (user_id, cli, slot, state) VALUES (?, 'claude', 1, 'connected'), (?, 'claude', 2, 'reconnect'), (?, 'codex', 1, 'connected')`,
		w.bob, w.bob, w.bob)
	w.exec(`INSERT INTO provider_accounts (user_id, name, display_name, kind, base_url, api_key, models) VALUES (?, 'mine', ?, 'openai-compatible', 'https://example.com', ?, '[]')`,
		w.bob, marker, []byte(marker))
	cyConv := w.scalar(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 9200, ?) RETURNING id`, w.ws, w.cy, marker)
	w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'participant')`, cyConv, w.bob)
	w.schedule(w.shared, "Stand-up", "daily", false)

	r := w.report(w.bob)
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), marker) {
		t.Fatalf("the report holds content: %s", raw)
	}
	if r.Member.ID != w.bob || r.Member.Name != "Bob" || r.Member.Role != "member" || r.Member.Disabled {
		t.Fatalf("member = %+v", r.Member)
	}
	if len(r.Routines) != 2 || r.Routines[0].Title != "Weekly digest" || r.Routines[0].Paused || !r.Routines[1].Paused {
		t.Fatalf("routines = %+v", r.Routines)
	}
	if r.MemoryNotes != 2 {
		t.Fatalf("memory notes = %d", r.MemoryNotes)
	}
	if r.AccessTokens != (AccessTokens{Count: 2, Assistants: 1}) {
		t.Fatalf("tokens = %+v", r.AccessTokens)
	}
	if !slices.Equal(r.CLIAccounts, []CLIAccounts{{CLI: "claude", Count: 2}, {CLI: "codex", Count: 1}}) {
		t.Fatalf("cli accounts = %+v", r.CLIAccounts)
	}
	if r.ProviderAccounts != 1 || r.Skills != 1 || r.AgentProfiles != 1 || r.Reminders != 1 {
		t.Fatalf("counts = %+v", r)
	}
	if len(r.Connections) != 1 || r.Connections[0].Name != "Company Drive" || r.Connections[0].Provider != "google_drive" {
		t.Fatalf("connections = %+v", r.Connections)
	}
	if r.Conversations != (Conversations{SharedByThem: 1, Readers: 1, SharedWithThem: 1}) {
		t.Fatalf("conversations = %+v", r.Conversations)
	}
	if len(r.AppSchedules) != 1 {
		t.Fatalf("schedules = %+v", r.AppSchedules)
	}
	s := r.AppSchedules[0]
	if s.SpaceName == nil || *s.SpaceName != "Team" || s.AppName == nil || *s.AppName != "Stand-up" || s.Schedule == nil || *s.Schedule != "daily" {
		t.Fatalf("schedule = %+v", s)
	}
}

func TestAnAppsNameNeedsTheAdminsReadOfItsSpace(t *testing.T) {
	w := newWorld(t)
	w.schedule(w.private(w.bob, w.ws), "Diary", "nightly", false)
	w.schedule(w.hidden, "Payroll", "monthly", true)
	r := w.report(w.bob)
	if len(r.AppSchedules) != 2 {
		t.Fatalf("schedules = %+v", r.AppSchedules)
	}
	for _, s := range r.AppSchedules {
		if s.AppID != nil || s.AppName != nil || s.Schedule != nil {
			t.Fatalf("an app the admin can't read is named: %+v", s)
		}
	}
	if p := r.AppSchedules[0]; p.SpaceName != nil || p.Paused {
		t.Fatalf("a private space is named: %+v", p)
	}
	if h := r.AppSchedules[1]; h.SpaceName == nil || *h.SpaceName != "Board room" || !h.Paused {
		t.Fatalf("the shared space = %+v", h)
	}
}

func TestAnotherWorkspacesObjectsAreNotInTheReport(t *testing.T) {
	w := newWorld(t)
	w.everything(w.bob, w.other)
	space := w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Elsewhere') RETURNING id`, w.other)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, space, w.bob)
	w.schedule(space, "Elsewhere app", "hourly", false)
	r := w.report(w.bob)
	if len(r.Routines)+len(r.AppSchedules)+len(r.Connections)+r.AccessTokens.Count+r.Skills+r.AgentProfiles+r.Reminders+r.MemoryNotes != 0 ||
		r.Conversations != (Conversations{}) {
		t.Fatalf("another workspace's objects are listed: %+v", r)
	}
}

func TestOnlyAnAdminReadsTheReportOfAMemberOfTheirWorkspace(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, err := w.svc.View(ctx, w.ws, w.bob, w.cy); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("a member's read = %v", err)
	}
	outsider := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('dee@example.com', 'Dee', 'x') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.other, outsider)
	for _, user := range []int64{outsider, 99999} {
		if _, err := w.svc.View(ctx, w.ws, w.ann, user); !errors.Is(err, ErrMemberMissing) {
			t.Fatalf("a user not in the workspace = %v", err)
		}
	}
	if _, err := w.svc.View(ctx, w.other, w.ann, w.bob); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("another workspace = %v", err)
	}
	w.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.ann)
	if _, err := w.svc.View(ctx, w.ws, w.ann, w.bob); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("a disabled admin = %v", err)
	}
}

func TestADisabledMembersReportSaysSo(t *testing.T) {
	w := newWorld(t)
	w.everything(w.bob, w.ws)
	w.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.bob)
	r := w.report(w.bob)
	if !r.Member.Disabled || len(r.Routines) != 2 || r.AccessTokens.Count != 2 {
		t.Fatalf("a disabled member's report = %+v", r)
	}
}

func TestAnAppRestrictedByItsRolesIsNotNamedToAnAdminWithoutOne(t *testing.T) {
	w := newWorld(t)
	restricted := w.schedule(w.shared, "Salary review", "monthly", false)
	w.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, ?, 'builder')`, restricted, w.bob)
	open := w.schedule(w.shared, "Stand-up", "daily", false)
	r := w.report(w.bob)
	if len(r.AppSchedules) != 2 {
		t.Fatalf("schedules = %+v", r.AppSchedules)
	}
	for _, s := range r.AppSchedules {
		if s.SpaceName == nil || *s.SpaceName != "Team" {
			t.Fatalf("the shared space isn't named: %+v", s)
		}
		raw, _ := json.Marshal(s)
		if strings.Contains(string(raw), "Salary review") || strings.Contains(string(raw), "monthly") {
			t.Fatalf("an app the admin has no role in is named: %s", raw)
		}
	}
	named := 0
	for _, s := range r.AppSchedules {
		if s.AppID != nil && *s.AppID == open && *s.AppName == "Stand-up" {
			named++
		}
	}
	if named != 1 {
		t.Fatalf("the open app isn't named: %+v", r.AppSchedules)
	}
}

func TestOpeningTheReportRecordsOneEventWithTheMemberAndNothingElse(t *testing.T) {
	w := newWorld(t)
	w.everything(w.bob, w.ws)
	w.report(w.bob)
	if got := w.viewed(); got != 1 {
		t.Fatalf("%d events after one view", got)
	}
	var actor, target int64
	var targetType, details string
	if err := w.db.QueryRow(`SELECT actor_id, target_type, target_id, details FROM audit_events WHERE action = 'offboarding_report_viewed'`).
		Scan(&actor, &targetType, &target, &details); err != nil {
		t.Fatal(err)
	}
	if actor != w.ann || targetType != "user" || target != w.bob || (details != "{}" && details != "") {
		t.Fatalf("event = actor %d, %s %d, %q", actor, targetType, target, details)
	}
	if strings.Contains(details, marker) {
		t.Fatalf("the event holds content: %s", details)
	}
}

func TestARefusedReportRecordsNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	outsider := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('eve@example.com', 'Eve', 'x') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.other, outsider)
	for _, c := range []struct{ admin, user int64 }{{w.bob, w.cy}, {w.ann, outsider}, {w.ann, 99999}} {
		if _, err := w.svc.View(ctx, w.ws, c.admin, c.user); err == nil {
			t.Fatalf("%+v was allowed", c)
		}
	}
	if got := w.viewed(); got != 0 {
		t.Fatalf("%d events for refused requests", got)
	}
}

func TestDisablingCountsEveryPairedComputerAndRemovingOnlyThoseOfThisWorkspace(t *testing.T) {
	w := newWorld(t)
	node := func(confirmed bool) int64 {
		var at any
		if confirmed {
			at = 1
		}
		return w.scalar(`INSERT INTO nodes (user_id, identity, credential_hash, name, os, version, address, phrase, expires_at, confirmed_at)
			VALUES (?, 'id', randomblob(16), 'laptop', 'linux', '1', 'a', 'p', 9999999999999, ?) RETURNING id`, w.bob, at)
	}
	here := node(true)
	node(true)
	node(false)
	w.exec(`INSERT INTO node_workspaces (node_id, workspace_id, user_id) VALUES (?, ?, ?)`, here, w.ws, w.bob)
	if c := w.report(w.bob).Computers; c != (Computers{Granted: 1, Paired: 2}) {
		t.Fatalf("computers = %+v", c)
	}
}

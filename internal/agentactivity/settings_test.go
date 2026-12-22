package agentactivity

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func (w *world) byNameEvents() int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_activity_by_name_changed'`)
}

func (w *world) byName(workspace int64) bool {
	return w.scalar(`SELECT agent_activity_by_name FROM workspaces WHERE id = ?`, workspace) == 1
}

func jsonKeys(v any, path string, into map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			into[path+"."+k] = true
			jsonKeys(child, path+"."+k, into)
		}
	case []any:
		for _, child := range x {
			jsonKeys(child, path+"[]", into)
		}
	}
}

func TestANewWorkspaceShowsNoActivityByName(t *testing.T) {
	w := newWorld(t)
	fresh := w.scalar(`INSERT INTO workspaces (name) VALUES ('Fresh') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, fresh, w.ann)
	if w.byName(fresh) {
		t.Fatal("a new workspace shows its members' activity by name")
	}
	got, err := w.svc.Settings(context.Background(), fresh, w.ann)
	if err != nil || got.ByName {
		t.Fatalf("settings = %+v %v", got, err)
	}
}

func TestWhileOffTheReplyNamesNobodyAndHoldsOnlyTheWorkspacesTotals(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.exec(`UPDATE workspaces SET agent_activity_by_name = 0 WHERE id = ?`, w.ws)
	w.usage(w.bob, w.ws, "2026-12-18", "agent", "pi", 100, 50, nil, nil, 2)
	w.usage(w.cy, w.ws, "2026-12-18", "agent", "pi", 7, 3, nil, nil, 1)
	w.usage(nil, w.ws, "2026-12-18", "embeddings", "openai", 1, 1, nil, nil, 1)
	w.usage(w.bob, w.other, "2026-12-17", "agent", "pi", 9000, 9000, nil, nil, 9)
	for _, user := range []int64{w.bob, w.cy} {
		if err := w.svc.ApprovalAsked(ctx, w.ws, user, "write"); err != nil {
			t.Fatal(err)
		}
		if err := w.svc.ToolCall(ctx, w.ws, user, "read_doc"); err != nil {
			t.Fatal(err)
		}
		if err := w.svc.CloudFile(ctx, w.ws, user, "read", "google_drive"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.svc.ApprovalDenied(ctx, w.ws, w.cy, "write"); err != nil {
		t.Fatal(err)
	}
	w.approval(approvalID('a'), w.ws, w.bob, w.conversation(w.bob, w.ws), "pending", today.Add(time.Hour))
	w.exec(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify) VALUES (?, ?, 'r', 'p', '{}', 'always')`, w.ws, w.cy)

	r := w.report("2026-12-01", "2026-12-18")
	if r.ByName || len(r.Members) != 0 {
		t.Fatalf("an off view lists members: %+v", r)
	}
	if len(r.Totals.Days) != 1 {
		t.Fatalf("totals = %+v", r.Totals)
	}
	d := r.Totals.Days[0]
	if d.Turns != 4 || *d.InputTokens != 108 || len(d.Tools) != 1 || d.Tools[0].Calls != 2 {
		t.Fatalf("the day's totals = %+v", d)
	}
	if len(d.Approvals) != 1 || d.Approvals[0].Asked != 2 || d.Approvals[0].Denied != 1 {
		t.Fatalf("the approval totals = %+v", d.Approvals)
	}
	if len(d.CloudFiles) != 1 || d.CloudFiles[0].Source != "google_drive" || d.CloudFiles[0].Read != 2 {
		t.Fatalf("the cloud file totals = %+v", d.CloudFiles)
	}
	if r.Totals.PendingApprovals != 1 || r.Totals.Routines.Active != 1 {
		t.Fatalf("totals = %+v", r.Totals)
	}

	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"Ann", "bob", "Cy", `"id"`, `"name"`, "9000"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("an off reply holds %q: %s", leak, raw)
		}
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	jsonKeys(decoded, "", found)
	var keys []string
	for k := range found {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	day := []string{"day", "turns", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "engines", "tools", "denials", "approvals", "cloud_files"}
	allowed := []string{".from", ".to", ".denials_recorded", ".by_name", ".members", ".workspace", ".workspace.days", ".totals", ".totals.routines", ".totals.pending_approvals", ".totals.days"}
	for _, f := range []string{"active", "paused", "paused_by_calls", "paused_by_failures", "paused_by_admin"} {
		allowed = append(allowed, ".totals.routines."+f)
	}
	for _, prefix := range []string{".workspace.days[].", ".totals.days[]."} {
		for _, f := range day {
			allowed = append(allowed, prefix+f)
		}
		allowed = append(allowed, prefix+"tools[].tool", prefix+"tools[].calls")
		for _, f := range []string{"class", "asked", "allowed", "denied", "expired", "unavailable", "busy"} {
			allowed = append(allowed, prefix+"approvals[]."+f)
		}
		for _, f := range []string{"source", "listed", "searched", "read", "sent"} {
			allowed = append(allowed, prefix+"cloud_files[]."+f)
		}
	}
	for _, k := range keys {
		if !slices.Contains(allowed, k) {
			t.Errorf("an off reply has the field %s", k)
		}
	}
}

func TestTurningTheViewOnNeedsTheMembersToldAndEachChangeIsOneEvent(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.exec(`UPDATE workspaces SET agent_activity_by_name = 0`)
	yes, no := true, false

	if _, err := w.svc.SetSettings(ctx, w.ws, w.ann, SettingsInput{MembersTold: true}); !errors.Is(err, ErrByNameMissing) {
		t.Fatalf("no by_name = %v", err)
	}
	if _, err := w.svc.SetSettings(ctx, w.ws, w.ann, SettingsInput{ByName: &yes}); !errors.Is(err, ErrMembersNotTold) {
		t.Fatalf("on without the confirmation = %v", err)
	}
	for name, c := range map[string]struct{ ws, user int64 }{
		"a member": {w.ws, w.bob}, "a stranger": {w.ws, 9999}, "an admin of another workspace": {w.other, w.ann},
	} {
		if _, err := w.svc.SetSettings(ctx, c.ws, c.user, SettingsInput{ByName: &yes, MembersTold: true}); !errors.Is(err, ErrNotAdmin) {
			t.Errorf("%s = %v", name, err)
		}
		if _, err := w.svc.Settings(ctx, c.ws, c.user); !errors.Is(err, ErrNotAdmin) {
			t.Errorf("%s read = %v", name, err)
		}
	}
	if w.byNameEvents() != 0 || w.byName(w.ws) || w.byName(w.other) {
		t.Fatal("a refused change changed or recorded something")
	}

	got, err := w.svc.SetSettings(ctx, w.ws, w.ann, SettingsInput{ByName: &yes, MembersTold: true})
	if err != nil || !got.ByName || !w.byName(w.ws) || w.byName(w.other) {
		t.Fatalf("on = %+v %v", got, err)
	}
	if _, err := w.svc.SetSettings(ctx, w.ws, w.ann, SettingsInput{ByName: &yes, MembersTold: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.SetSettings(ctx, w.ws, w.ann, SettingsInput{ByName: &no}); err != nil || w.byName(w.ws) {
		t.Fatalf("off = %v", err)
	}
	rows, err := w.db.Query(`SELECT actor_id, target_id, details FROM audit_events WHERE action = 'agent_activity_by_name_changed' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var actor, target int64
		var d string
		if err := rows.Scan(&actor, &target, &d); err != nil {
			t.Fatal(err)
		}
		if actor != w.ann || target != w.ws {
			t.Fatalf("event actor %d target %d", actor, target)
		}
		details = append(details, d)
	}
	if !slices.Equal(details, []string{`{"by_name":true,"members_told":true}`, `{"by_name":false}`}) {
		t.Fatalf("events = %v", details)
	}
	r := w.report("2026-12-01", "2026-12-18")
	nonnull.Require(t, r)
	if r.ByName || len(r.Members) != 0 {
		t.Fatalf("after off = %+v", r)
	}
}

package agentactivity

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func (w *world) mine(workspace, user int64) Mine {
	w.t.Helper()
	m, err := w.svc.Mine(context.Background(), workspace, user, "2026-12-01", "2026-12-18")
	if err != nil {
		w.t.Fatal(err)
	}
	nonnull.Require(w.t, m)
	return m
}

func (w *world) busyMembers() {
	w.t.Helper()
	ctx := context.Background()
	for i, user := range []int64{w.bob, w.cy} {
		n := i + 1
		w.usage(user, w.ws, "2026-12-17", "cli", "claude", 100*n, 50*n, 10*n, nil, 2*n)
		w.usage(user, w.ws, "2026-12-18", "agent", "pi", nil, nil, nil, nil, n)
		for range n {
			for _, err := range []error{
				w.svc.ToolCall(ctx, w.ws, user, "read_doc"),
				w.svc.Denial(ctx, w.ws, user, agentpolicy.Reasons()[0]),
				w.svc.ApprovalAsked(ctx, w.ws, user, "write"),
				w.svc.ApprovalAllowed(ctx, w.ws, user, "write"),
				w.svc.ApprovalUnavailable(ctx, w.ws, user, "external"),
				w.svc.CloudFile(ctx, w.ws, user, "read", "google_drive"),
			} {
				if err != nil {
					w.t.Fatal(err)
				}
			}
			w.exec(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify) VALUES (?, ?, 'r', 'p', '{}', 'always')`, w.ws, user)
		}
	}
	w.approval(approvalID('a'), w.ws, w.bob, w.conversation(w.bob, w.ws), "pending", today.Add(time.Hour))
	w.usage(nil, w.ws, "2026-12-18", "embeddings", "openai", 4321, 1, nil, nil, 1)
	w.usage(w.bob, w.other, "2026-12-17", "agent", "pi", 9000, 9000, nil, nil, 9)
	if err := w.svc.ToolCall(ctx, w.other, w.bob, "other_tool"); err != nil {
		w.t.Fatal(err)
	}
}

func TestAMembersOwnFiguresAreTheRowTheAdminsSeeForThem(t *testing.T) {
	w := newWorld(t)
	w.busyMembers()
	r := w.report("2026-12-01", "2026-12-18")
	for name, user := range map[string]int64{"Ann": w.ann, "bob": w.bob, "Cy": w.cy} {
		mine := w.mine(w.ws, user)
		if row := member(r, name); mine.Member.ID != user || !reflect.DeepEqual(mine.Member, row) {
			t.Errorf("%s sees %+v, the admins see %+v", name, mine.Member, row)
		}
		if mine.From != r.From || mine.To != r.To || mine.DenialsRecorded != r.DenialsRecorded || !mine.ByName {
			t.Errorf("%s's reply = %+v", name, mine)
		}
	}
	bob := w.mine(w.ws, w.bob).Member
	if len(bob.Days) != 2 || len(bob.Days[1].Denials) != 1 || len(bob.Days[1].Tools) != 1 || len(bob.Days[1].Approvals) != 2 || len(bob.Days[1].CloudFiles) != 1 || bob.PendingApprovals != 1 || bob.Routines.Active != 1 {
		t.Fatalf("bob's own figures leave something out: %+v", bob)
	}
}

func TestAMembersOwnFiguresHoldNobodyElsesAndNoOtherWorkspaces(t *testing.T) {
	w := newWorld(t)
	w.busyMembers()
	raw, err := json.Marshal(w.mine(w.ws, w.bob))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"Ann", "Cy", "9000", "other_tool", `"input_tokens":200`, `"input_tokens":300`, "4321"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("bob's reply holds %q: %s", leak, raw)
		}
	}
	other := w.mine(w.other, w.bob).Member
	if len(other.Days) != 2 || *other.Days[0].InputTokens != 9000 || other.PendingApprovals != 0 || other.Routines.Active != 0 {
		t.Fatalf("bob in the other workspace = %+v", other)
	}
	for name, c := range map[string]struct{ ws, user int64 }{"a stranger": {w.ws, 9999}, "a member of another workspace": {w.other, w.cy}} {
		if _, err := w.svc.Mine(context.Background(), c.ws, c.user, "2026-12-01", "2026-12-18"); !errors.Is(err, ErrNotMember) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if n := w.scalar(`SELECT count(*) FROM audit_events`); n != 0 {
		t.Fatalf("reading one's own figures recorded %d events", n)
	}
}

func TestAMembersOwnFiguresAreTheSameWhileTheViewByNameIsOff(t *testing.T) {
	w := newWorld(t)
	w.busyMembers()
	on := w.mine(w.ws, w.bob)
	w.exec(`UPDATE workspaces SET agent_activity_by_name = 0`)
	off := w.mine(w.ws, w.bob)
	if off.ByName || !reflect.DeepEqual(on.Member, off.Member) {
		t.Fatalf("off = %+v, on = %+v", off, on)
	}
}

func TestTheOwnReplyHasOnlyTheListedFields(t *testing.T) {
	w := newWorld(t)
	w.busyMembers()
	raw, err := json.Marshal(w.mine(w.ws, w.bob))
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	jsonKeys(decoded, "", found)
	want := map[string]bool{}
	add := func(prefix string, fields ...string) {
		for _, f := range fields {
			want[prefix+f] = true
		}
	}
	add(".", "from", "to", "denials_recorded", "by_name", "member")
	add(".member.", "id", "name", "routines", "pending_approvals", "days")
	add(".member.routines.", "active", "paused", "paused_by_calls", "paused_by_failures", "paused_by_admin")
	add(".member.days[].", "day", "turns", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "engines", "tools", "denials", "approvals", "cloud_files")
	add(".member.days[].tools[].", "tool", "calls")
	add(".member.days[].denials[].", "rule", "count")
	add(".member.days[].approvals[].", "class", "asked", "allowed", "denied", "expired", "unavailable", "busy")
	add(".member.days[].cloud_files[].", "source", "listed", "searched", "read", "sent")
	if !reflect.DeepEqual(found, want) {
		t.Fatalf("fields = %v, want %v", found, want)
	}
}

func (w *world) notice(workspace, user int64) Notice {
	w.t.Helper()
	n, err := w.svc.Notice(context.Background(), workspace, user)
	if err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) turn(on bool) {
	w.t.Helper()
	if _, err := w.svc.SetSettings(context.Background(), w.ws, w.ann, SettingsInput{ByName: &on, MembersTold: on}); err != nil {
		w.t.Fatal(err)
	}
}

func TestTheNoticeIsDueAtFirstAndAgainAfterEachChangeOfTheSwitch(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.exec(`UPDATE workspaces SET agent_activity_by_name = 0`)
	confirm := func(user int64) {
		t.Helper()
		n, err := w.svc.AcknowledgeNotice(ctx, w.ws, user, w.notice(w.ws, user).Version)
		if err != nil || n.Due {
			t.Fatalf("confirm = %+v %v", n, err)
		}
	}
	if n := w.notice(w.ws, w.bob); !n.Due || n.ByName || n.RetentionDays != 400 {
		t.Fatalf("at first = %+v", n)
	}
	confirm(w.bob)
	if n := w.notice(w.ws, w.cy); !n.Due {
		t.Fatal("bob's confirmation counted for Cy")
	}
	if n := w.notice(w.other, w.bob); !n.Due {
		t.Fatal("bob's confirmation counted in another workspace")
	}

	w.turn(true)
	if n := w.notice(w.ws, w.bob); !n.Due || !n.ByName {
		t.Fatalf("after on = %+v", n)
	}
	confirm(w.bob)
	w.turn(true)
	if n := w.notice(w.ws, w.bob); n.Due {
		t.Fatal("a request that changed nothing made the notice due")
	}
	w.turn(false)
	if n := w.notice(w.ws, w.bob); !n.Due || n.ByName {
		t.Fatalf("after off = %+v", n)
	}
	confirm(w.bob)
	w.turn(true)
	w.turn(false)
	if n := w.notice(w.ws, w.bob); !n.Due {
		t.Fatal("a member who missed the view being on for a while is not told")
	}
}

func TestOnlyTheCurrentNoticeCanBeConfirmedAndReadingWritesNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	stale := w.notice(w.ws, w.bob).Version
	w.turn(false)
	seen := func() int64 {
		return w.scalar(`SELECT agent_activity_notice_seen FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob)
	}
	for _, version := range []int64{-1, 0, stale, stale + 2} {
		n, err := w.svc.AcknowledgeNotice(ctx, w.ws, w.bob, version)
		if err != nil || !n.Due || n.ByName || n.Version != stale+1 || seen() != 0 {
			t.Fatalf("confirming %d = %+v %v", version, n, err)
		}
	}
	_ = w.notice(w.ws, w.bob)
	if seen() != 0 {
		t.Fatal("reading the notice confirmed it")
	}
	if _, err := w.svc.AcknowledgeNotice(ctx, w.other, w.cy, 1); !errors.Is(err, ErrNotMember) {
		t.Fatalf("a stranger confirmed: %v", err)
	}
	if _, err := w.svc.Notice(ctx, w.other, w.cy); !errors.Is(err, ErrNotMember) {
		t.Fatalf("a stranger read the notice: %v", err)
	}
}

func TestAMemberWhoLeavesKeepsTheirRowsAndIsToldAgainOnReturn(t *testing.T) {
	w := newWorld(t)
	w.busyMembers()
	if _, err := w.svc.AcknowledgeNotice(context.Background(), w.ws, w.bob, w.notice(w.ws, w.bob).Version); err != nil {
		t.Fatal(err)
	}
	before := w.mine(w.ws, w.bob).Member.Days
	w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob)
	if slices.ContainsFunc(w.report("2026-12-01", "2026-12-18").Members, func(m Member) bool { return m.ID == w.bob }) {
		t.Fatal("a member who left is listed")
	}
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.bob)
	if after := w.mine(w.ws, w.bob).Member.Days; !reflect.DeepEqual(before, after) {
		t.Fatalf("the rows changed on leaving: %+v, before %+v", after, before)
	}
	if !w.notice(w.ws, w.bob).Due {
		t.Fatal("a member who came back is not told")
	}
}

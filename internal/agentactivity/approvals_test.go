package agentactivity

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

type approvalWrite func(*Service, context.Context, int64, int64, string) error

var approvalWrites = map[string]approvalWrite{
	"asked":       (*Service).ApprovalAsked,
	"allowed":     (*Service).ApprovalAllowed,
	"denied":      (*Service).ApprovalDenied,
	"expired":     (*Service).ApprovalExpired,
	"unavailable": (*Service).ApprovalUnavailable,
	"busy":        (*Service).ApprovalBusy,
}

func (w *world) approvalRows() (rows, total int64) {
	w.t.Helper()
	if err := w.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(count), 0) FROM agent_activity_daily WHERE kind LIKE 'approval\_%' ESCAPE '\'`).Scan(&rows, &total); err != nil {
		w.t.Fatal(err)
	}
	return rows, total
}

func (w *world) auditRows() int64 {
	w.t.Helper()
	return w.scalar(`SELECT count(*) FROM audit_events`)
}

func (w *world) conversation(owner, workspace int64) int64 {
	w.t.Helper()
	return w.scalar(`INSERT INTO conversations (workspace_id, owner_id, agent_id) VALUES (?, ?, 9000 + (SELECT count(*) FROM conversations)) RETURNING id`, workspace, owner)
}

func (w *world) approval(id string, workspace, user, conversation int64, state string, expires time.Time) {
	w.t.Helper()
	created := expires.Add(-time.Minute).UnixMilli()
	w.exec(`INSERT INTO agent_tool_approvals (id, workspace_id, user_id, conversation_id, tool, class, args_hash, targets, summary, state, created_at, expires_at)
		VALUES (?, ?, ?, ?, 'write_doc', 'write', ?, '', 'x', 'pending', ?, ?)`,
		id, workspace, user, conversation, strings.Repeat(id[len(id)-1:], 64), created, expires.UnixMilli())
	switch state {
	case "pending":
	case "allowed", "denied":
		w.exec(`UPDATE agent_tool_approvals SET state = ?, answered_at = created_at WHERE id = ?`, state, id)
	default:
		w.exec(`UPDATE agent_tool_approvals SET state = ? WHERE id = ?`, state, id)
	}
}

func approvalID(c byte) string { return "ta_" + strings.Repeat(string(c), 32) }

func TestEachApprovalKindIsCountedPerClassPersonAndDay(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for name, write := range approvalWrites {
		for _, class := range []string{"write", "destructive"} {
			if err := write(w.svc, ctx, w.ws, w.bob, class); err != nil {
				t.Fatalf("%s %s: %v", name, class, err)
			}
		}
		if err := write(w.svc, ctx, w.ws, w.bob, "write"); err != nil {
			t.Fatal(err)
		}
		if err := write(w.svc, ctx, w.ws, w.cy, "browser"); err != nil {
			t.Fatal(err)
		}
		if err := write(w.svc, ctx, w.other, w.bob, "write"); err != nil {
			t.Fatal(err)
		}
	}
	r := w.report("2026-12-18", "2026-12-18")
	bob := member(r, "bob")
	if len(bob.Days) != 1 {
		t.Fatalf("bob = %+v", bob)
	}
	want := []ApprovalCount{
		{Class: "destructive", Asked: 1, Allowed: 1, Denied: 1, Expired: 1, Unavailable: 1, Busy: 1},
		{Class: "write", Asked: 2, Allowed: 2, Denied: 2, Expired: 2, Unavailable: 2, Busy: 2},
	}
	if !slices.Equal(bob.Days[0].Approvals, want) {
		t.Fatalf("bob's approvals = %+v, want %+v", bob.Days[0].Approvals, want)
	}
	if got := member(r, "Cy").Days[0].Approvals; !slices.Equal(got, []ApprovalCount{{Class: "browser", Asked: 1, Allowed: 1, Denied: 1, Expired: 1, Unavailable: 1, Busy: 1}}) {
		t.Fatalf("cy's approvals = %+v", got)
	}
	if len(bob.Days[0].Tools) != 0 || len(bob.Days[0].Denials) != 0 {
		t.Fatalf("an approval was counted as a tool or a refusal: %+v", bob.Days[0])
	}
	nonnull.Require(t, r)
}

func TestOnlyAnApprovableClassOfARealPersonIsCounted(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for name, write := range approvalWrites {
		for label, err := range map[string]error{
			"the read class":   write(w.svc, ctx, w.ws, w.bob, "read"),
			"a tool's name":    write(w.svc, ctx, w.ws, w.bob, "write_doc"),
			"an empty class":   write(w.svc, ctx, w.ws, w.bob, ""),
			"a free text":      write(w.svc, ctx, w.ws, w.bob, "a summary someone typed"),
			"nobody":           write(w.svc, ctx, w.ws, 0, "write"),
			"no workspace":     write(w.svc, ctx, 0, w.bob, "write"),
			"a class in caps":  write(w.svc, ctx, w.ws, w.bob, "WRITE"),
			"a class with pad": write(w.svc, ctx, w.ws, w.bob, "write "),
		} {
			if !errors.Is(err, errInvalid) {
				t.Errorf("%s, %s = %v", name, label, err)
			}
		}
	}
	if rows, _ := w.approvalRows(); rows != 0 {
		t.Fatalf("%d rows from refused counters", rows)
	}
}

func TestARefusedAskCountsOneEventNotAWrite(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	svc := New(w.db).WithClock(func() time.Time { return today }).Coalescing()
	for range 300 {
		if err := svc.ApprovalUnavailable(ctx, w.ws, w.bob, "write"); err != nil {
			t.Fatal(err)
		}
	}
	if rows, total := w.approvalRows(); rows != 0 || total != 0 {
		t.Fatalf("before the flush: %d rows, %d counted, want none written", rows, total)
	}
	if err := svc.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, total := w.approvalRows(); rows != 1 || total != 300 {
		t.Fatalf("after the flush: %d rows, %d counted, want 1 row and 300", rows, total)
	}
	if err := svc.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, total := w.approvalRows(); rows != 1 || total != 300 {
		t.Fatalf("after a second flush: %d rows, %d counted", rows, total)
	}
}

func TestNoApprovalCounterWritesAnAuditEvent(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	before := w.auditRows()
	coalescing := New(w.db).WithClock(func() time.Time { return today }).Coalescing()
	for name, write := range approvalWrites {
		if err := write(w.svc, ctx, w.ws, w.bob, "write"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := write(coalescing, ctx, w.ws, w.bob, "write"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if err := coalescing.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, _ := w.approvalRows(); rows != 6 {
		t.Fatalf("%d rows, want 6", rows)
	}
	if after := w.auditRows(); after != before {
		t.Fatalf("%d audit events written by counters", after-before)
	}
}

func TestApprovalCountersAreSweptAndGoWithThePersonAndTheWorkspace(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	old := today.AddDate(0, 0, -401).Format(dayFormat)
	kept := today.AddDate(0, 0, -400).Format(dayFormat)
	w.exec(`INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES
		(?, ?, ?, 'approval_asked', 'write', 1), (?, ?, ?, 'approval_unavailable', 'write', 1), (?, ?, ?, 'approval_denied', 'write', 1)`,
		w.bob, w.ws, old, w.cy, w.ws, old, w.bob, w.ws, kept)
	removed, err := w.svc.Sweep(ctx)
	if err != nil || removed != 2 {
		t.Fatalf("sweep = %d, %v", removed, err)
	}
	if rows, _ := w.approvalRows(); rows != 1 {
		t.Fatalf("%d approval rows left, want the one of exactly 400 days", rows)
	}
	dan := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('dan@example.com', 'Dan', 'x') RETURNING id`)
	if err := w.svc.ApprovalAsked(ctx, w.ws, dan, "write"); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM agent_activity_daily WHERE user_id <> ?`, dan)
	w.exec(`DELETE FROM users WHERE id = ?`, dan)
	if rows, _ := w.approvalRows(); rows != 0 {
		t.Fatalf("%d approval counters outlived the account", rows)
	}
	if err := w.svc.ApprovalAsked(ctx, w.ws, w.cy, "write"); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.ws)
	if rows, _ := w.approvalRows(); rows != 0 {
		t.Fatalf("%d approval counters outlived the workspace", rows)
	}
}

func TestPendingApprovalsAreAMembersOwnLiveRowsOfThisWorkspaceOnly(t *testing.T) {
	w := newWorld(t)
	now := today
	live := now.Add(10 * time.Minute)
	bobHere := w.conversation(w.bob, w.ws)
	bobElsewhere := w.conversation(w.bob, w.other)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.other, w.cy)
	cyHere := w.conversation(w.cy, w.ws)
	w.approval(approvalID('a'), w.ws, w.bob, bobHere, "pending", live)
	w.approval(approvalID('b'), w.ws, w.bob, bobHere, "allowed", live)
	w.approval(approvalID('c'), w.ws, w.bob, bobHere, "denied", live)
	w.approval(approvalID('d'), w.ws, w.bob, bobHere, "pending", now.Add(-time.Minute))
	w.approval(approvalID('e'), w.other, w.bob, bobElsewhere, "pending", live)
	w.approval(approvalID('f'), w.ws, w.cy, cyHere, "pending", live)
	r := w.report("2026-12-01", "2026-12-18")
	if got := member(r, "bob").PendingApprovals; got != 1 {
		t.Fatalf("bob has %d pending, want 1: only his own live pending row of this workspace", got)
	}
	if got := member(r, "Cy").PendingApprovals; got != 1 {
		t.Fatalf("cy has %d pending, want 1", got)
	}
	if got := member(r, "Ann").PendingApprovals; got != 0 {
		t.Fatalf("ann has %d pending", got)
	}
	if got := w.reportOf(w.other, w.bob, "2026-12-01", "2026-12-18"); member(got, "bob").PendingApprovals != 1 || member(got, "Cy").PendingApprovals != 0 {
		t.Fatalf("the other workspace's report = %+v", got.Members)
	}
}

func (w *world) reportOf(workspace, admin int64, from, to string) Report {
	w.t.Helper()
	r, err := w.svc.Report(context.Background(), workspace, admin, from, to)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func TestAnotherWorkspacesApprovalCountsNeverAppearInAReport(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if err := w.svc.ApprovalAsked(ctx, w.other, w.bob, "write"); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.ApprovalUnavailable(ctx, w.other, w.bob, "write"); err != nil {
		t.Fatal(err)
	}
	r := w.report("2026-12-01", "2026-12-18")
	if len(member(r, "bob").Days) != 0 {
		t.Fatalf("bob = %+v", member(r, "bob"))
	}
	if r2 := w.reportOf(w.other, w.bob, "2026-12-01", "2026-12-18"); len(member(r2, "bob").Days) != 1 || member(r2, "bob").Days[0].Approvals[0].Asked != 1 {
		t.Fatalf("the other workspace's own admin sees %+v", member(r2, "bob"))
	}
}

func TestAMemberReadsNoApprovalCounts(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if err := w.svc.ApprovalAsked(ctx, w.ws, w.bob, "write"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Report(ctx, w.ws, w.bob, "2026-12-01", "2026-12-18"); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("a member's read = %v", err)
	}
}

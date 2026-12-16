package conversations

import (
	"fmt"
	"testing"
)

func TestTrashWaitsForAChildTheServerHasYetToSettle(t *testing.T) {
	f := newChildEnv(t)
	id := f.queue("a")
	f.tick()
	agent := f.expect(id, "running")
	var child int64
	if err := f.db.QueryRow(`SELECT id FROM conversations WHERE agent_id = ?`, agent).Scan(&child); err != nil {
		t.Fatal(err)
	}
	one := trashPath(f.p.Workspace, child)
	f.finish(agent)
	f.owner.expectCode(409, "conversation_busy", "POST", one+"/trash", map[string]any{})
	f.tick()
	f.expect(id, "done")
	f.owner.expect(204, "POST", one+"/trash", map[string]any{})
}

func (e *env) appTurn(conversation int64, turn, effect string) {
	e.t.Helper()
	ctx := e.t.Context()
	conn, err := e.db.Conn(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		e.t.Fatal(err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`) }()
	if _, err := conn.ExecContext(ctx, `INSERT INTO app_agent_turns (effect_id, app_id, record_id, user_id, provider, model_id, conversation_id, submission_id, state, created_at)
		VALUES (900, 1, 1, 1, 'p', 'm', ?, 1, ?, '2026-01-01T00:00:00.000Z')`, conversation, turn); err != nil {
		e.t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO app_effects (id, app_id, operation_id, position, kind, record_id, record_revision, action_kind, payload, state, next_attempt_at)
		VALUES (900, 1, 1, 0, 'run_agent', 1, 1, 'insert', '{}', ?, '2026-01-01T00:00:00.000Z')`, effect); err != nil {
		e.t.Fatal(err)
	}
}

func TestTrashWaitsForAnAppsReplyToBeWrittenBack(t *testing.T) {
	for _, tc := range []struct {
		name, turn, effect string
		status             int
	}{
		{"waiting for the reply", "started", "running", 409},
		{"queued again", "started", "pending", 409},
		{"written back", "done", "done", 204},
		{"effect failed", "started", "failed", 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			var id int64
			if err := e.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, origin, origin_kind, origin_app_id)
				VALUES (?, ?, 777, 'App turn', 'app-effect:900', 'app', 1) RETURNING id`, ws, owner.id).Scan(&id); err != nil {
				t.Fatal(err)
			}
			e.appTurn(id, tc.turn, tc.effect)
			owner.expect(tc.status, "POST", trashPath(ws, id)+"/trash", map[string]any{})
			want := 0
			if tc.status == 204 {
				want = 1
			}
			if got := e.count(`SELECT count(*) FROM conversations WHERE id = ? AND trashed_at IS NOT NULL`, id); got != want {
				t.Fatalf("trashed = %d, want %d", got, want)
			}
		})
	}
}

func TestTrashAndRestoreAreAudited(t *testing.T) {
	e := newEnv(t, false)
	admin, ws := e.setup()
	owner := e.invite(admin, ws, "member@example.com")
	c := owner.create(ws, map[string]any{"title": privateTitle})
	one := trashPath(ws, c.ID)
	want := func(action string, rows int) {
		t.Helper()
		got := e.auditRows(action)
		if len(got) != rows {
			t.Fatalf("%s: %v", action, got)
		}
		if rows == 1 && got[0] != fmt.Sprintf("actor=%d workspace=%d conversation=%d {}", owner.id, ws, c.ID) {
			t.Fatalf("%s: %v", action, got)
		}
	}
	admin.expect(404, "POST", one+"/trash", map[string]any{})
	want("conversation_trashed", 0)
	e.rt.busy = map[int64]bool{c.agentIDForTest(t, e): true}
	owner.expect(409, "POST", one+"/trash", map[string]any{})
	want("conversation_trashed", 0)
	e.rt.busy = nil
	owner.expect(204, "POST", one+"/trash", map[string]any{})
	want("conversation_trashed", 1)
	owner.expect(404, "POST", one+"/trash", map[string]any{})
	want("conversation_trashed", 1)
	admin.expect(404, "POST", one+"/restore", map[string]any{})
	want("conversation_restored", 0)
	owner.expect(204, "POST", one+"/restore", map[string]any{})
	want("conversation_restored", 1)
	owner.expect(404, "POST", one+"/restore", map[string]any{})
	want("conversation_restored", 1)
}

func TestExpiredRestoreIsNotAudited(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	one := trashPath(ws, c.ID)
	owner.expect(204, "POST", one+"/trash", map[string]any{})
	if _, err := e.db.Exec(`UPDATE conversations SET trashed_at = 1 WHERE id = ?`, c.ID); err != nil {
		t.Fatal(err)
	}
	owner.expect(404, "POST", one+"/restore", map[string]any{})
	if got := e.auditRows("conversation_restored"); len(got) != 0 {
		t.Fatal(got)
	}
}

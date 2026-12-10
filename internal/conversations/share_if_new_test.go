package conversations

import (
	"fmt"
	"net/http"
	"testing"
)

func TestACreateOnlyShareLeavesAnExistingParticipantAlone(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	conv := owner.create(ws, nil)
	one := path(ws, fmt.Sprintf("/%d/members/%d", conv.ID, reader.id))
	if _, err := e.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'participant', ?)`,
		conv.ID, reader.id, owner.id); err != nil {
		t.Fatal(err)
	}
	notices := e.count(`SELECT count(*) FROM notifications`)

	owner.expectCode(http.StatusConflict, "conversation_member_exists", http.MethodPut, one, map[string]any{"role": "viewer", "if_new": true})

	if got := members(t, owner, ws, conv.ID); len(got) != 1 || got[0].Role != "participant" {
		t.Fatalf("members after a create-only share = %+v", got)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action LIKE 'conversation_%'`); n != 0 {
		t.Fatalf("a create-only share of an existing member recorded %d events", n)
	}
	if n := e.count(`SELECT count(*) FROM notifications`); n != notices {
		t.Fatalf("a create-only share of an existing member made %d notifications", n-notices)
	}

	got := decode[Member](t, owner.expect(http.StatusOK, http.MethodPut, one, map[string]any{"role": "viewer"}))
	if got.Role != "viewer" {
		t.Fatalf("a share without if_new = %+v, want the role changed as before", got)
	}
	if rows := e.auditRows("conversation_share_changed"); len(rows) != 1 {
		t.Fatalf("audit rows = %q", rows)
	}
}

func TestACreateOnlyShareOfANewPersonRecordsTheSameEventAsAShare(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	plain := e.invite(owner, ws, "plain@example.com")
	careful := e.invite(owner, ws, "careful@example.com")
	conv := owner.create(ws, nil)
	share := func(user int64) string { return path(ws, fmt.Sprintf("/%d/members/%d", conv.ID, user)) }

	owner.expect(http.StatusOK, http.MethodPut, share(plain.id), map[string]any{"role": "viewer"})
	got := decode[Member](t, owner.expect(http.StatusOK, http.MethodPut, share(careful.id), map[string]any{"role": "viewer", "if_new": true}))
	if got.User.ID != careful.id || got.Role != "viewer" {
		t.Fatalf("create-only share = %+v", got)
	}
	rows := e.auditRows("conversation_shared")
	want := []string{
		fmt.Sprintf(`actor=%d workspace=%d conversation=%d {"role":"viewer","user_id":%d}`, owner.id, ws, conv.ID, plain.id),
		fmt.Sprintf(`actor=%d workspace=%d conversation=%d {"role":"viewer","user_id":%d}`, owner.id, ws, conv.ID, careful.id),
	}
	if len(rows) != 2 || rows[0] != want[0] || rows[1] != want[1] {
		t.Fatalf("audit rows = %q, want %q", rows, want)
	}
	if n := e.count(`SELECT count(*) FROM notifications WHERE user_id = ? AND kind = 'conversation_shared'`, careful.id); n != 1 {
		t.Fatalf("the person added create-only has %d notifications", n)
	}
}

func TestOnlyTheOwnerCanUseTheCreateOnlyShare(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	outsider := e.invite(owner, ws, "outsider@example.com")
	other := e.invite(owner, ws, "other@example.com")
	conv := owner.create(ws, nil)
	share := func(user int64) string { return path(ws, fmt.Sprintf("/%d/members/%d", conv.ID, user)) }
	owner.expect(http.StatusOK, http.MethodPut, share(reader.id), map[string]any{"role": "viewer"})
	body := map[string]any{"role": "viewer", "if_new": true}

	outsider.expectCode(http.StatusNotFound, "conversation_not_found", http.MethodPut, share(other.id), body)
	outsider.expectCode(http.StatusNotFound, "conversation_not_found", http.MethodPut, share(reader.id), body)
	reader.expectCode(http.StatusForbidden, "conversation_read_only", http.MethodPut, share(other.id), body)
	reader.expectCode(http.StatusForbidden, "conversation_read_only", http.MethodPut, share(reader.id), body)
	if got := members(t, owner, ws, conv.ID); len(got) != 1 || got[0].User.ID != reader.id {
		t.Fatalf("members after refused create-only shares = %+v", got)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action LIKE 'conversation_%'`); n != 1 {
		t.Fatalf("%d audit events after refused create-only shares", n)
	}
}

func TestACreateOnlyShareOfAnExistingMemberOnACLIModelIsAMemberConflictNotACLIRefusal(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	viewer := e.invite(owner, ws, "viewer@example.com")
	newcomer := e.invite(owner, ws, "newcomer@example.com")
	conv := owner.create(ws, nil)
	l := liveEnv{env: e, owner: owner, poster: viewer, ws: ws, conv: conv}
	l.setRuntimeModel("cli-claude")
	one := func(user int64) string { return path(ws, fmt.Sprintf("/%d/members/%d", conv.ID, user)) }
	owner.expect(http.StatusOK, http.MethodPut, one(viewer.id), map[string]any{"role": "viewer"})
	events := e.count(`SELECT count(*) FROM audit_events WHERE action LIKE 'conversation_%'`)
	notices := e.count(`SELECT count(*) FROM notifications`)

	owner.expectCode(http.StatusConflict, "conversation_member_exists", http.MethodPut, one(viewer.id), map[string]any{"role": "participant", "if_new": true})
	owner.expectCode(http.StatusConflict, "conversation_shared_cli", http.MethodPut, one(viewer.id), map[string]any{"role": "participant"})
	owner.expectCode(http.StatusConflict, "conversation_shared_cli", http.MethodPut, one(newcomer.id), map[string]any{"role": "participant", "if_new": true})

	if got := members(t, owner, ws, conv.ID); len(got) != 1 || got[0].User.ID != viewer.id || got[0].Role != "viewer" {
		t.Fatalf("members = %+v", got)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action LIKE 'conversation_%'`); n != events {
		t.Fatalf("the refusals recorded %d events", n-events)
	}
	if n := e.count(`SELECT count(*) FROM notifications`); n != notices {
		t.Fatalf("the refusals made %d notifications", n-notices)
	}
}

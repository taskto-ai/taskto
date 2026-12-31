package conversations

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
)

func (e *env) storedPermissions(id int64) string {
	e.t.Helper()
	var p string
	if err := e.db.QueryRow(`SELECT cli_permissions FROM conversations WHERE id = ?`, id).Scan(&p); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func TestSwitchingAllowEverythingIsAudited(t *testing.T) {
	e := newEnv(t, false)
	admin, ws := e.setup()
	owner := e.invite(admin, ws, "member@example.com")
	conv := owner.create(ws, map[string]any{"title": privateTitle})
	one := path(ws, fmt.Sprintf("/%d", conv.ID))

	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"cli_permissions": "ask"})
	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"title": "renamed"})
	if got := e.auditRows(audit.ConversationPermissionsChanged); len(got) != 0 {
		t.Fatalf("unchanged permissions recorded %v", got)
	}

	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"cli_permissions": "allow_all"})
	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"cli_permissions": "allow_all"})
	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"cli_permissions": "ask"})
	want := []string{
		fmt.Sprintf(`actor=%d workspace=%d user=%d {"permissions":"allow_all"}`, owner.id, ws, owner.id),
		fmt.Sprintf(`actor=%d workspace=%d user=%d {"permissions":"ask"}`, owner.id, ws, owner.id),
	}
	if got := e.auditRows(audit.ConversationPermissionsChanged); !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action = ? AND conversation_id = ?`, audit.ConversationPermissionsChanged, conv.ID); n != len(want) {
		t.Fatalf("%d of %d events keep the chat they are about", n, len(want))
	}
	audittest.NoSecrets(t, e.db, map[string]string{"the conversation's title": privateTitle})
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action = ? AND details LIKE '%renamed%'`, audit.ConversationPermissionsChanged); n != 0 {
		t.Fatalf("%d events carry conversation text", n)
	}
}

func TestOnlyTheOwnerChangesAndAuditsPermissions(t *testing.T) {
	e := newEnv(t, false)
	admin, ws := e.setup()
	owner := e.invite(admin, ws, "member@example.com")
	reader := e.invite(admin, ws, "reader@example.com")
	other := e.invite(admin, ws, "other@example.com")
	conv := owner.create(ws, nil)
	one := path(ws, fmt.Sprintf("/%d", conv.ID))
	owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/members/%d", conv.ID, reader.id)), map[string]any{"role": "viewer"})
	body := map[string]any{"cli_permissions": "allow_all"}

	reader.expectCode(http.StatusForbidden, "conversation_read_only", http.MethodPatch, one, body)
	admin.expectCode(http.StatusNotFound, "conversation_not_found", http.MethodPatch, one, body)
	other.expectCode(http.StatusNotFound, "conversation_not_found", http.MethodPatch, one, body)
	owner.expect(http.StatusBadRequest, http.MethodPatch, one, map[string]any{"cli_permissions": "everything"})
	if p := e.storedPermissions(conv.ID); p != "ask" {
		t.Fatalf("a refused request stored %q", p)
	}
	if got := e.auditRows(audit.ConversationPermissionsChanged); len(got) != 0 {
		t.Fatalf("refused requests recorded %v", got)
	}

	owner.expect(http.StatusOK, http.MethodPatch, one, body)
	admin.expectCode(http.StatusNotFound, "conversation_not_found", http.MethodPatch, one, map[string]any{"cli_permissions": "ask"})
	reader.expectCode(http.StatusForbidden, "conversation_read_only", http.MethodPatch, one, map[string]any{"cli_permissions": "ask"})
	if p := e.storedPermissions(conv.ID); p != "allow_all" {
		t.Fatalf("someone else's request changed the permission to %q", p)
	}
	if got := e.auditRows(audit.ConversationPermissionsChanged); len(got) != 1 {
		t.Fatalf("events = %v", got)
	}
}

func TestARefusedAllowEverythingRecordsNoEvent(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	policy := policytest.Recording(e.db)
	e.svc.SetPolicy(policy)
	conv := owner.create(ws, nil)
	one := path(ws, fmt.Sprintf("/%d", conv.ID))
	policytest.Put(t, policy, ws, owner.id, nil, "never")

	owner.expectCode(http.StatusForbidden, "agent_allow_all_denied", http.MethodPatch, one, map[string]any{"cli_permissions": "allow_all"})
	if got := e.auditRows(audit.ConversationPermissionsChanged); len(got) != 0 {
		t.Fatalf("a refused change recorded %v", got)
	}
	if p := e.storedPermissions(conv.ID); p != "ask" {
		t.Fatalf("stored %q", p)
	}
}

func TestThePermissionAndItsEventAreOneTransaction(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	one := path(ws, fmt.Sprintf("/%d", conv.ID))
	body := map[string]any{"cli_permissions": "allow_all"}

	e.exec(`CREATE TRIGGER fail_permission_event BEFORE INSERT ON audit_events
		WHEN NEW.action = 'conversation_permissions_changed' BEGIN SELECT RAISE(ABORT, 'no event'); END`)
	owner.expect(http.StatusInternalServerError, http.MethodPatch, one, body)
	if p := e.storedPermissions(conv.ID); p != "ask" {
		t.Fatalf("a failing event left the update: %q", p)
	}
	e.exec(`DROP TRIGGER fail_permission_event`)

	e.exec(`CREATE TRIGGER fail_permission_update BEFORE UPDATE OF cli_permissions ON conversations BEGIN SELECT RAISE(ABORT, 'no update'); END`)
	owner.expect(http.StatusInternalServerError, http.MethodPatch, one, body)
	if got := e.auditRows(audit.ConversationPermissionsChanged); len(got) != 0 {
		t.Fatalf("a failing update left an event: %v", got)
	}
	e.exec(`DROP TRIGGER fail_permission_update`)

	owner.expect(http.StatusOK, http.MethodPatch, one, body)
	if got := e.auditRows(audit.ConversationPermissionsChanged); len(got) != 1 {
		t.Fatalf("events = %v", got)
	}
}

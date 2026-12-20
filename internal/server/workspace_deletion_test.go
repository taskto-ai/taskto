package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/workspacedeletion"
)

func (s *stack) wsDeletionPath(ws int64) string {
	return fmt.Sprintf("/api/workspaces/%d/deletion", ws)
}

func (s *stack) text(q string, args ...any) string {
	s.t.Helper()
	var v string
	if err := s.db.QueryRow(q, args...).Scan(&v); err != nil {
		s.t.Fatal(err)
	}
	return v
}

func (s *stack) wsDeletionBody(extra map[string]any) map[string]any {
	body := map[string]any{"name": "Two", "created_at": s.text(`SELECT created_at FROM workspaces WHERE id = ?`, s.two), "password": fakePassword}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

func (s *stack) wsDeletionRows() int64 { return s.scalar(`SELECT count(*) FROM workspace_deletions`) }

func (s *stack) wsDeletionAudits() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action LIKE 'workspace_deletion_%'`)
}

func (s *stack) assertNoWorkspaceDeletion(why string) {
	s.t.Helper()
	if s.wsDeletionRows() != 0 || s.wsDeletionAudits() != 0 {
		s.t.Fatalf("%s: %d rows, %d audit rows", why, s.wsDeletionRows(), s.wsDeletionAudits())
	}
}

func (s *stack) requestWorkspaceDeletion() map[string]any {
	s.t.Helper()
	code, reply := s.browser(s.alice.cookie, http.MethodPost, s.wsDeletionPath(s.two), s.wsDeletionBody(nil))
	if code != http.StatusCreated {
		s.t.Fatalf("request = %d %v", code, reply)
	}
	return reply
}

func (s *stack) workspaceTwoTeam(members ...person) {
	s.t.Helper()
	for i, p := range members {
		role := "member"
		if i == 0 {
			role = "admin"
		}
		s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, ?)`, s.two, p.id, role)
	}
}

func TestOnlyTheOperatorsSessionReadsAsksOrCancelsAWorkspaceDeletion(t *testing.T) {
	s := holdsStack(t)
	s.workspaceTwoTeam(s.bob, s.carol)
	third := s.createWorkspace(s.alice.cookie, "Three")
	s.exec(`INSERT INTO organizations (name, created_at) VALUES ('Org', '2026-01-01T00:00:00.000Z')`)
	s.exec(`INSERT INTO organization_admins (organization_id, user_id, granted_at) VALUES (1, ?, '2026-01-01T00:00:00.000Z')`, s.bob.id)
	token, _ := s.newToken(s.alice.cookie, s.two, "agent")
	type call struct {
		method string
		body   any
	}
	calls := []call{
		{http.MethodGet, nil},
		{http.MethodPost, s.wsDeletionBody(nil)},
		{http.MethodDelete, map[string]any{"password": fakePassword}},
	}
	for _, c := range calls {
		path := s.wsDeletionPath(s.two)
		s.refused(s.bob.cookie, c.method, path, c.body, http.StatusForbidden, "operator_only")
		s.refused(s.carol.cookie, c.method, path, c.body, http.StatusForbidden, "operator_only")
		s.refused("", c.method, path, c.body, http.StatusUnauthorized, "not_logged_in")
		s.refused(s.bob.cookie, c.method, s.wsDeletionPath(third), c.body, http.StatusForbidden, "operator_only")
		s.refused(s.alice.cookie, c.method, s.wsDeletionPath(999999), c.body, http.StatusNotFound, "workspace_not_found")
		if code, reply := s.api(token, c.method, path, c.body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("a token reached %s: %d %v", c.method, code, reply)
		}
	}
	s.refused(s.bob.cookie, http.MethodPost, s.wsDeletionPath(s.one), s.wsDeletionBody(map[string]any{"name": "One"}), http.StatusForbidden, "operator_only")
	s.assertNoWorkspaceDeletion("a refused caller")
}

func TestTheOperatorAsksAndCancelsWithoutBeingAMemberOfTheWorkspace(t *testing.T) {
	s := holdsStack(t)
	s.workspaceTwoTeam(s.bob, s.carol)
	s.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, s.two, s.alice.id)
	path := s.wsDeletionPath(s.two)
	if code, _ := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces", s.two), nil); code != http.StatusNotFound {
		t.Fatalf("the operator is still a member: %d", code)
	}
	s.refused(s.bob.cookie, http.MethodPost, path, s.wsDeletionBody(nil), http.StatusForbidden, "operator_only")
	s.assertNoWorkspaceDeletion("an admin of the workspace who is not the operator")

	asked := s.requestWorkspaceDeletion()
	if by, _ := asked["requested_by"].(map[string]any); id(by["id"]) != s.alice.id {
		t.Fatalf("requested_by = %v", asked["requested_by"])
	}
	if code, again := s.browser(s.alice.cookie, http.MethodGet, path, nil); code != http.StatusOK || id(again["id"]) != id(asked["id"]) {
		t.Fatalf("read = %d %v", code, again)
	}
	s.refused(s.bob.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword}, http.StatusForbidden, "operator_only")
	code, cancelled := s.browser(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword})
	if code != http.StatusOK || cancelled["state"] != "cancelled" {
		t.Fatalf("cancel = %d %v", code, cancelled)
	}
}

func TestAnyOperatorCancelsAfterTheRequesterIsGone(t *testing.T) {
	s := holdsStack(t)
	s.workspaceTwoTeam(s.bob)
	s.exec(`INSERT OR REPLACE INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, s.one, s.carol.id)
	asked := s.requestWorkspaceDeletion()
	s.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, s.two, s.alice.id)
	s.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, s.one, s.alice.id)
	code, cancelled := s.browser(s.carol.cookie, http.MethodDelete, s.wsDeletionPath(s.two), map[string]any{"password": fakePassword})
	if code != http.StatusOK || cancelled["state"] != "cancelled" || id(cancelled["id"]) != id(asked["id"]) {
		t.Fatalf("cancel by another operator = %d %v", code, cancelled)
	}
	if by, _ := cancelled["cancelled_by"].(map[string]any); id(by["id"]) != s.carol.id {
		t.Fatalf("cancelled_by = %v", cancelled["cancelled_by"])
	}
}

func TestAskingNeedsThePasswordTheNameAndTheCreationTimeAndNeverForTheSetupWorkspace(t *testing.T) {
	s := holdsStack(t)
	path := s.wsDeletionPath(s.two)
	for name, body := range map[string]map[string]any{
		"no password":  s.wsDeletionBody(map[string]any{"password": nil}),
		"a wrong one":  s.wsDeletionBody(map[string]any{"password": "fake-wrong-password"}),
		"an empty one": s.wsDeletionBody(map[string]any{"password": ""}),
	} {
		code, reply := s.browser(s.alice.cookie, http.MethodPost, path, body)
		if code < 400 || (reply["code"] != "current_password_required" && reply["code"] != "wrong_password") {
			t.Errorf("%s: %d %v", name, code, reply)
		}
	}
	s.refused(s.alice.cookie, http.MethodPost, path, s.wsDeletionBody(map[string]any{"name": "two"}), http.StatusBadRequest, "workspace_deletion_name")
	s.refused(s.alice.cookie, http.MethodPost, path, s.wsDeletionBody(map[string]any{"name": " Two"}), http.StatusBadRequest, "workspace_deletion_name")
	s.refused(s.alice.cookie, http.MethodPost, path, s.wsDeletionBody(map[string]any{"name": ""}), http.StatusBadRequest, "workspace_deletion_name")
	s.refused(s.alice.cookie, http.MethodPost, path, s.wsDeletionBody(map[string]any{"created_at": "2020-01-01T00:00:00.000Z"}), http.StatusConflict, "workspace_deletion_identity")
	s.refused(s.alice.cookie, http.MethodPost, path, s.wsDeletionBody(map[string]any{"created_at": ""}), http.StatusConflict, "workspace_deletion_identity")
	s.refused(s.alice.cookie, http.MethodPost, path, s.wsDeletionBody(map[string]any{"nope": 1}), http.StatusBadRequest, "invalid_json")
	setup := s.wsDeletionBody(map[string]any{"name": "One", "created_at": s.text(`SELECT created_at FROM workspaces WHERE id = ?`, s.one)})
	s.refused(s.alice.cookie, http.MethodPost, s.wsDeletionPath(s.one), setup, http.StatusConflict, "workspace_deletion_setup")
	s.assertNoWorkspaceDeletion("a refused request")
	if s.scalar(`SELECT count(*) FROM workspaces`) != 2 {
		t.Fatal("a refused request removed a workspace")
	}
}

func TestALegalHoldInForceAnywhereInTheWorkspaceRefusesARequest(t *testing.T) {
	s := holdsStack(t)
	code, held := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.two, ""),
		map[string]any{"kind": "audit_range", "from": "2026-01-01T00:00:00.000Z", "password": fakePassword})
	if code != http.StatusCreated {
		t.Fatalf("hold = %d %v", code, held)
	}
	s.refused(s.alice.cookie, http.MethodPost, s.wsDeletionPath(s.two), s.wsDeletionBody(nil), http.StatusConflict, "workspace_deletion_held")
	s.assertNoWorkspaceDeletion("a held workspace")
	if code, reply := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.two, fmt.Sprintf("/%d/release", id(held["id"]))), map[string]any{"password": fakePassword}); code != http.StatusOK {
		t.Fatalf("release = %d %v", code, reply)
	}
	s.requestWorkspaceDeletion()
}

func TestARequestSuspendsTheWorkspaceAndIsAuditedInTheSetupWorkspacesLog(t *testing.T) {
	s := holdsStack(t)
	path := s.wsDeletionPath(s.two)
	s.refused(s.alice.cookie, http.MethodGet, path, nil, http.StatusNotFound, "workspace_deletion_not_found")
	s.refused(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword}, http.StatusNotFound, "workspace_deletion_not_found")

	asked := s.requestWorkspaceDeletion()
	if asked["state"] != "requested" || id(asked["workspace_id"]) != s.two || asked["cancelled_at"] != nil || asked["workspace_created_at"] != s.text(`SELECT created_at FROM workspaces WHERE id = ?`, s.two) {
		t.Fatalf("request = %v", asked)
	}
	if by, _ := asked["requested_by"].(map[string]any); id(by["id"]) != s.alice.id || by["name"] != "Alice" {
		t.Fatalf("requested_by = %v", asked["requested_by"])
	}
	requested, err := time.Parse("2006-01-02T15:04:05.000Z", asked["requested_at"].(string))
	if err != nil {
		t.Fatal(err)
	}
	purge, err := time.Parse("2006-01-02T15:04:05.000Z", asked["purge_after"].(string))
	if err != nil || purge.Sub(requested) != 30*24*time.Hour {
		t.Fatalf("purge_after %v is not 30 days after %v: %v", purge, requested, err)
	}
	if code, again := s.browser(s.alice.cookie, http.MethodGet, path, nil); code != http.StatusOK || id(again["id"]) != id(asked["id"]) {
		t.Fatalf("read = %d %v", code, again)
	}
	s.refused(s.alice.cookie, http.MethodPost, path, s.wsDeletionBody(nil), http.StatusConflict, "workspace_deletion_pending")

	if s.wsDeletionRows() != 1 || s.wsDeletionAudits() != 1 {
		t.Fatalf("%d rows and %d audit rows, want one each", s.wsDeletionRows(), s.wsDeletionAudits())
	}
	var in, target sql.NullInt64
	var action, details, created string
	if err := s.db.QueryRow(`SELECT workspace_id, action, target_id, details, target_created_at FROM audit_events WHERE action LIKE 'workspace_deletion_%'`).
		Scan(&in, &action, &target, &details, &created); err != nil {
		t.Fatal(err)
	}
	if in.Int64 != s.one || action != "workspace_deletion_requested" || target.Int64 != s.two || details != "{}" || created != asked["workspace_created_at"] {
		t.Fatalf("audit = workspace %v %s target %v %s created %s", in, action, target, details, created)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE workspace_id = ? AND action LIKE 'workspace_deletion_%'`, s.two); n != 0 {
		t.Fatalf("%d events in the deleted workspace's own log", n)
	}
	if strings.Contains(s.text(`SELECT group_concat(coalesce(details, '') || coalesce(client_addr, '')) FROM audit_events WHERE action LIKE 'workspace_deletion_%'`), "Two") {
		t.Fatal("the audit event keeps the workspace's name")
	}
}

func TestACancelRestoresTheWorkspaceAndIsAuditedAndARefusedCancelRecordsNothing(t *testing.T) {
	s := holdsStack(t)
	s.workspaceTwoTeam(s.bob, s.carol)
	token, _ := s.newToken(s.alice.cookie, s.two, "agent")
	spaces := fmt.Sprintf("/api/workspaces/%d/spaces", s.two)
	if code, _ := s.api(token, http.MethodGet, spaces, nil); code != http.StatusOK {
		t.Fatalf("token before = %d", code)
	}
	asked := s.requestWorkspaceDeletion()
	path := s.wsDeletionPath(s.two)

	s.refused(s.bob.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword}, http.StatusForbidden, "operator_only")
	s.refused(s.carol.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword}, http.StatusForbidden, "operator_only")
	if code, reply := s.api(token, http.MethodDelete, path, map[string]any{"password": fakePassword}); code != http.StatusForbidden || reply["code"] != "token_refused" {
		t.Fatalf("a token cancelled: %d %v", code, reply)
	}
	code, reply := s.browser(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": "fake-wrong-password"})
	if code < 400 || reply["code"] != "wrong_password" {
		t.Fatalf("wrong password cancel = %d %v", code, reply)
	}
	if s.wsDeletionAudits() != 1 || s.text(`SELECT state FROM workspace_deletions`) != "requested" {
		t.Fatal("a refused cancel changed something")
	}

	code, cancelled := s.browser(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword})
	if code != http.StatusOK || cancelled["state"] != "cancelled" || cancelled["cancelled_at"] == nil || id(asked["id"]) != id(cancelled["id"]) {
		t.Fatalf("cancel = %d %v", code, cancelled)
	}
	if by, _ := cancelled["cancelled_by"].(map[string]any); id(by["id"]) != s.alice.id {
		t.Fatalf("cancelled_by = %v", cancelled["cancelled_by"])
	}
	if s.scalar(`SELECT count(*) FROM audit_events WHERE workspace_id = ? AND action = 'workspace_deletion_cancelled' AND target_id = ?`, s.one, s.two) != 1 {
		t.Fatal("the cancel is not in the setup workspace's log")
	}
	s.refused(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword}, http.StatusNotFound, "workspace_deletion_not_found")

	if code, _ := s.browser(s.bob.cookie, http.MethodGet, spaces, nil); code != http.StatusOK {
		t.Fatalf("an admin after the cancel = %d", code)
	}
	if code, _ := s.browser(s.carol.cookie, http.MethodGet, spaces, nil); code != http.StatusOK {
		t.Fatalf("a member after the cancel = %d", code)
	}
	if code, _ := s.api(token, http.MethodGet, spaces, nil); code != http.StatusOK {
		t.Fatalf("a token after the cancel = %d", code)
	}
	if code, again := s.browser(s.alice.cookie, http.MethodGet, path, nil); code != http.StatusOK || again["state"] != "cancelled" {
		t.Fatalf("read after = %d %v", code, again)
	}
	if again := s.requestWorkspaceDeletion(); id(again["id"]) == id(asked["id"]) {
		t.Fatal("a second request reused the cancelled row")
	}
}

func TestACancelThatChangesNoRowIsRefusedAndRecordsNothing(t *testing.T) {
	s := holdsStack(t)
	s.requestWorkspaceDeletion()
	s.exec(`CREATE TRIGGER test_ignore_cancel BEFORE UPDATE ON workspace_deletions BEGIN SELECT RAISE(IGNORE); END`)
	s.refused(s.alice.cookie, http.MethodDelete, s.wsDeletionPath(s.two), map[string]any{"password": fakePassword}, http.StatusNotFound, "workspace_deletion_not_found")
	if s.wsDeletionAudits() != 1 || s.text(`SELECT state FROM workspace_deletions`) != "requested" {
		t.Fatal("a cancel that changed no row was recorded")
	}
}

func TestACancelAfterThePurgeStartedIsRefused(t *testing.T) {
	s := holdsStack(t)
	s.requestWorkspaceDeletion()
	s.exec(`UPDATE workspace_deletions SET state = 'purging', purge_started_at = '2999-01-01T00:00:00.000Z'`)
	s.refused(s.alice.cookie, http.MethodDelete, s.wsDeletionPath(s.two), map[string]any{"password": fakePassword}, http.StatusConflict, "workspace_deletion_purging")
	s.refused(s.alice.cookie, http.MethodPost, s.wsDeletionPath(s.two), s.wsDeletionBody(nil), http.StatusConflict, "workspace_deletion_pending")
	if s.wsDeletionAudits() != 1 || s.text(`SELECT state FROM workspace_deletions`) != "purging" {
		t.Fatal("a refused cancel changed something")
	}
	spaces := fmt.Sprintf("/api/workspaces/%d/spaces", s.two)
	s.refused(s.alice.cookie, http.MethodGet, spaces, nil, http.StatusForbidden, "workspace_suspended")
}

func TestASuspendedWorkspaceRefusesEverySurfaceButTheOperatorsCancelAndAHold(t *testing.T) {
	s := holdsStack(t)
	s.workspaceTwoTeam(s.bob, s.carol)
	mcp, _ := s.newToken(s.alice.cookie, s.two, "agent")
	other, _ := s.newToken(s.alice.cookie, s.one, "elsewhere")
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	if got := s.mcpCall(mcp, http.MethodPost, initialize); got != http.StatusOK {
		t.Fatalf("MCP before = %d", got)
	}
	s.requestWorkspaceDeletion()

	for _, cookie := range []string{s.carol.cookie, s.bob.cookie, s.alice.cookie} {
		for _, tail := range []string{"/spaces", "/members", "/tokens", "/skills", "/audit"} {
			s.refused(cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d%s", s.two, tail), nil, http.StatusForbidden, "workspace_suspended")
		}
		s.refused(cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces/%d", s.two, s.alicePrivate2), nil, http.StatusForbidden, "workspace_suspended")
	}
	if code, reply := s.api(mcp, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces", s.two), nil); code != http.StatusUnauthorized || reply["code"] != "token_invalid" {
		t.Fatalf("a token = %d %v", code, reply)
	}
	if got := s.mcpCall(mcp, http.MethodPost, initialize); got != http.StatusUnauthorized {
		t.Fatalf("MCP of a suspended workspace = %d, want 401", got)
	}
	if got := s.mcpCall(other, http.MethodPost, initialize); got != http.StatusOK {
		t.Fatalf("MCP of another workspace = %d", got)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces", s.one), nil); code != http.StatusOK {
		t.Fatalf("the setup workspace = %d", code)
	}
	code, me := s.browser(s.carol.cookie, http.MethodGet, "/api/me", nil)
	if code != http.StatusOK || len(me["workspaces"].([]any)) != 2 {
		t.Fatalf("a member's account is untouched: %d %v", code, me)
	}

	checker := access.New(s.db, nil)
	_, err := checker.Check(context.Background(), s.alice.id, s.alicePrivate2)
	if !errors.Is(err, access.ErrSuspended) || !errors.Is(err, access.ErrDisabled) || !errors.Is(err, access.ErrNotFound) {
		t.Fatalf("Check of a suspended workspace's space = %v, want ErrSuspended, an ErrDisabled and an ErrNotFound", err)
	}
	for _, user := range []int64{s.alice.id, s.bob.id, s.carol.id} {
		list, err := checker.Readable(context.Background(), user, s.two)
		if err != nil || len(list) != 0 {
			t.Fatalf("Readable for %d = %v, %v", user, list, err)
		}
	}
	if _, err := checker.Check(context.Background(), s.alice.id, s.alice.private); err != nil {
		t.Fatalf("a space of the setup workspace = %v", err)
	}
	if suspended, err := checker.Suspended(context.Background(), s.two); err != nil || !suspended {
		t.Fatalf("Suspended = %v, %v", suspended, err)
	}

	if code, held := s.browser(s.bob.cookie, http.MethodPost, s.holdsPath(s.two, ""),
		map[string]any{"kind": "audit_range", "from": "2026-01-01T00:00:00.000Z", "password": fakePassword}); code != http.StatusCreated {
		t.Fatalf("a hold placed while suspended = %d %v", code, held)
	}
}

func TestTheServiceChecksTheOperatorAndTheWorkspaceInItsOwnTransaction(t *testing.T) {
	s := holdsStack(t)
	s.workspaceTwoTeam(s.bob, s.carol)
	svc := workspacedeletion.New(s.db, 0)
	created := s.text(`SELECT created_at FROM workspaces WHERE id = ?`, s.two)
	request := func(user, workspace int64, in workspacedeletion.Request) error {
		return s.inTx(func(ctx context.Context, tx *sql.Tx) error {
			_, err := svc.RequestTx(ctx, tx, user, workspace, in)
			return err
		})
	}
	wantCode := func(who string, err error, code apierr.Code) {
		t.Helper()
		var api *apierr.Error
		if !errors.As(err, &api) || api.Code != code {
			t.Fatalf("%s: err = %v, want %s", who, err, code)
		}
	}
	in := workspacedeletion.Request{Name: "Two", CreatedAt: created}
	wantCode("an admin who is not the operator", request(s.bob.id, s.two, in), apierr.CodeOperatorOnly)
	wantCode("a member", request(s.carol.id, s.two, in), apierr.CodeOperatorOnly)
	wantCode("someone outside", request(s.bob.id, s.one, workspacedeletion.Request{Name: "One"}), apierr.CodeOperatorOnly)
	wantCode("a workspace that isn't there", request(s.alice.id, 999999, in), apierr.CodeWorkspaceNotFound)
	wantCode("a changed creation time", request(s.alice.id, s.two, workspacedeletion.Request{Name: "Two", CreatedAt: "2020-01-01T00:00:00.000Z"}), apierr.CodeWorkspaceDeletionIdentity)
	wantCode("a changed name", request(s.alice.id, s.two, workspacedeletion.Request{Name: "Three", CreatedAt: created}), apierr.CodeWorkspaceDeletionName)
	wantCode("the setup workspace", request(s.alice.id, s.one, workspacedeletion.Request{Name: "One", CreatedAt: s.text(`SELECT created_at FROM workspaces WHERE id = ?`, s.one)}), apierr.CodeWorkspaceDeletionSetup)
	s.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, s.alice.id)
	wantCode("a disabled operator", request(s.alice.id, s.two, in), apierr.CodeOperatorOnly)
	s.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, s.alice.id)
	s.assertNoWorkspaceDeletion("a refused service call")
	if err := request(s.alice.id, s.two, in); err != nil {
		t.Fatal(err)
	}
	cancel := func(user int64) error {
		return s.inTx(func(ctx context.Context, tx *sql.Tx) error {
			_, err := svc.CancelTx(ctx, tx, user, s.two)
			return err
		})
	}
	wantCode("a cancel by an admin who is not the operator", cancel(s.bob.id), apierr.CodeOperatorOnly)
	wantCode("a cancel by a member", cancel(s.carol.id), apierr.CodeOperatorOnly)
	if s.wsDeletionAudits() != 1 {
		t.Fatalf("%d audit rows after refused cancels", s.wsDeletionAudits())
	}
	if err := cancel(s.alice.id); err != nil {
		t.Fatal(err)
	}
}

func TestTheWorkspaceLedgerIsEnforcedByTheSchema(t *testing.T) {
	s := holdsStack(t)
	created := s.text(`SELECT created_at FROM workspaces WHERE id = ?`, s.two)
	insert := func(workspace int64, createdAt string) error {
		_, err := s.db.Exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_by, requested_at, purge_after)
			VALUES (?, ?, ?, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z')`, workspace, createdAt, s.alice.id)
		return err
	}
	replace := func(workspace int64, createdAt string) error {
		_, err := s.db.Exec(`INSERT OR REPLACE INTO workspace_deletions (workspace_id, workspace_created_at, requested_by, requested_at, purge_after)
			VALUES (?, ?, ?, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z')`, workspace, createdAt, s.alice.id)
		return err
	}
	mustFail := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s was accepted", what)
		}
	}
	mustFail("the setup workspace", insert(s.one, s.text(`SELECT created_at FROM workspaces WHERE id = ?`, s.one)))
	mustFail("a workspace that does not exist", insert(999999, created))
	mustFail("a wrong creation time", insert(s.two, "2020-01-01T00:00:00.000Z"))
	if err := insert(s.two, created); err != nil {
		t.Fatal(err)
	}
	mustFail("a second pending request", insert(s.two, created))
	mustFail("a replaced request", replace(s.two, created))
	_, err := s.db.Exec(`INSERT INTO workspace_deletions (id, workspace_id, workspace_created_at, requested_at, purge_after)
		VALUES (1, ?, ?, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z')`, s.two, created)
	mustFail("a named id", err)
	_, err = s.db.Exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, state, requested_at, purge_after, cancelled_at)
		VALUES (?, ?, 'cancelled', '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z', '2030-01-02T00:00:00.000Z')`, s.two, created)
	mustFail("a row that starts cancelled", err)

	update := func(statement string, args ...any) error { _, err := s.db.Exec(statement, args...); return err }
	mustFail("a move to purged", update(`UPDATE workspace_deletions SET state = 'purged', purge_started_at = '2031-01-01T00:00:00.000Z', purged_at = '2031-01-01T00:00:00.000Z'`))
	mustFail("a purge before purge_after", update(`UPDATE workspace_deletions SET state = 'purging', purge_started_at = '2030-01-30T00:00:00.000Z'`))
	mustFail("a new purge_after", update(`UPDATE workspace_deletions SET purge_after = '2031-01-01T00:00:00.000Z'`))
	mustFail("another workspace", update(`UPDATE workspace_deletions SET workspace_id = ?`, s.one))
	mustFail("another creation time", update(`UPDATE workspace_deletions SET workspace_created_at = '2020-01-01T00:00:00.000Z'`))
	mustFail("another requester", update(`UPDATE workspace_deletions SET requested_by = ?`, s.bob.id))
	mustFail("a delete while the workspace exists", func() error { _, err := s.db.Exec(`DELETE FROM workspace_deletions`); return err }())

	if err := update(`UPDATE workspace_deletions SET state = 'purging', purge_started_at = '2030-02-01T00:00:00.000Z'`); err != nil {
		t.Fatal(err)
	}
	mustFail("a move back to requested", update(`UPDATE workspace_deletions SET state = 'requested', purge_started_at = NULL`))
	mustFail("a cancel of a purging request", update(`UPDATE workspace_deletions SET state = 'cancelled', purge_started_at = NULL, cancelled_at = '2030-02-02T00:00:00.000Z'`))
	if err := update(`UPDATE workspace_deletions SET state = 'purged', purged_at = '2030-02-02T00:00:00.000Z'`); err != nil {
		t.Fatal(err)
	}
	mustFail("a change of a purged request", update(`UPDATE workspace_deletions SET purged_at = '2030-02-03T00:00:00.000Z'`))
	_, err = s.db.Exec(`INSERT OR REPLACE INTO workspace_deletions (id, workspace_id, workspace_created_at, requested_at, purge_after)
		VALUES (1, ?, ?, '2030-03-01T00:00:00.000Z', '2030-03-31T00:00:00.000Z')`, s.two, created)
	mustFail("a replace of a purged row by its id", err)
	if s.text(`SELECT state FROM workspace_deletions WHERE id = 1`) != "purged" {
		t.Fatal("the purged row was replaced")
	}
	if err := insert(s.two, created); err != nil {
		t.Fatalf("a request after a purged one: %v", err)
	}
	s.exec(`DELETE FROM workspaces WHERE id = ?`, s.two)
	if s.wsDeletionRows() != 2 {
		t.Fatalf("the ledger has %d rows after its workspace went, want 2", s.wsDeletionRows())
	}
	s.exec(`DELETE FROM workspace_deletions`)
	if s.wsDeletionRows() != 0 {
		t.Fatal("the ledger can't be deleted after its workspace is gone")
	}
}

func TestARequestForAWorkspaceThatIsGoneDoesNotSuspendAnotherThatGotItsID(t *testing.T) {
	s := holdsStack(t)
	s.workspaceTwoTeam(s.bob)
	s.requestWorkspaceDeletion()
	checker := access.New(s.db, nil)
	if suspended, err := checker.Suspended(context.Background(), s.two); err != nil || !suspended {
		t.Fatalf("Suspended before = %v, %v", suspended, err)
	}
	s.exec(`DELETE FROM workspaces WHERE id = ?`, s.two)
	s.exec(`INSERT INTO workspaces (id, name, created_at) VALUES (?, 'Reborn', '2031-01-01T00:00:00.000Z')`, s.two)
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, s.two, s.bob.id)
	if s.wsDeletionRows() != 1 || s.text(`SELECT state FROM workspace_deletions`) != "requested" {
		t.Fatal("the stale request is not in the ledger")
	}
	if suspended, err := checker.Suspended(context.Background(), s.two); err != nil || suspended {
		t.Fatalf("Suspended after the id was reused = %v, %v", suspended, err)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces", s.two), nil); code != http.StatusOK {
		t.Fatalf("a member of the workspace that got the id = %d", code)
	}
}

func TestARequestEndsTheLiveStreamsOfTheWorkspaceAtOnce(t *testing.T) {
	l := newLiveStackWith(t, func(l *liveStack, o *Options) {
		key, err := serverkey.Load(o.BackupDataDir)
		if err != nil {
			t.Fatal(err)
		}
		o.Auth.Key = key
	})
	url := fmt.Sprintf("%s/api/workspaces/%d/spaces/%d/rooms/7/live", l.base, l.two, l.alicePrivate2)
	stream := l.connectTo(l.alice.cookie, url)
	other := l.connect(l.alice.cookie, l.alice.private)
	l.requestWorkspaceDeletion()
	stream.ended()
	if got := l.status(l.alice.cookie, url); got != http.StatusForbidden {
		t.Fatalf("connect to a suspended workspace = %d, want 403", got)
	}
	if got := l.post(l.alice.cookie, l.alice.private); got != http.StatusNoContent {
		t.Fatalf("the setup workspace's room = %d", got)
	}
	if ev := other.next(); ev.Type != "stroke" {
		t.Fatalf("a stream of another workspace got %+v", ev)
	}
}

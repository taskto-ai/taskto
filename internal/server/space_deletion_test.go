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
	"taskto.ai/taskto/internal/spacedeletion"
)

func (s *stack) deletionPath(ws, space int64) string {
	return fmt.Sprintf("/api/workspaces/%d/spaces/%d/deletion", ws, space)
}

func (s *stack) deletionBody(extra map[string]any) map[string]any {
	body := map[string]any{"name": "Team", "generation": s.scalar(`SELECT generation FROM spaces WHERE id = ?`, s.team), "password": fakePassword}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

func (s *stack) deletionRows() int64 { return s.scalar(`SELECT count(*) FROM space_deletions`) }

func (s *stack) deletionAudits() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action LIKE 'space_deletion_%'`)
}

func (s *stack) archivedAt(space int64) string {
	s.t.Helper()
	var at *string
	if err := s.db.QueryRow(`SELECT archived_at FROM spaces WHERE id = ?`, space).Scan(&at); err != nil {
		s.t.Fatal(err)
	}
	if at == nil {
		return ""
	}
	return *at
}

func (s *stack) assertNothingDeleted(why string) {
	s.t.Helper()
	if s.deletionRows() != 0 || s.deletionAudits() != 0 || s.archivedAt(s.team) != "" {
		s.t.Fatalf("%s: %d rows, %d audit rows, archived %q", why, s.deletionRows(), s.deletionAudits(), s.archivedAt(s.team))
	}
}

func TestOnlyAnAdminSessionReadsAsksOrCancelsASpaceDeletion(t *testing.T) {
	s := holdsStack(t)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	type call struct {
		method string
		body   any
	}
	calls := []call{
		{http.MethodGet, nil},
		{http.MethodPost, s.deletionBody(nil)},
		{http.MethodDelete, map[string]any{"password": fakePassword}},
	}
	for _, c := range calls {
		path := s.deletionPath(s.one, s.team)
		s.refused(s.bob.cookie, c.method, path, c.body, http.StatusForbidden, "admin_only")
		s.refused(s.carol.cookie, c.method, path, c.body, http.StatusForbidden, "admin_only")
		s.refused("", c.method, path, c.body, http.StatusUnauthorized, "not_logged_in")
		if code, reply := s.api(token, c.method, path, c.body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("a token reached %s: %d %v", c.method, code, reply)
		}
	}
	s.assertNothingDeleted("a refused caller")
}

func TestAnAdminOfAnotherWorkspaceCannotDeleteThisWorkspacesSpace(t *testing.T) {
	s := holdsStack(t)
	s.exec(`UPDATE memberships SET role = 'member' WHERE user_id = ? AND workspace_id = ?`, s.alice.id, s.one)
	s.refused(s.alice.cookie, http.MethodPost, s.deletionPath(s.one, s.team), s.deletionBody(nil), http.StatusForbidden, "admin_only")
	s.refused(s.alice.cookie, http.MethodDelete, s.deletionPath(s.one, s.team), map[string]any{"password": fakePassword}, http.StatusForbidden, "admin_only")
	s.refused(s.alice.cookie, http.MethodPost, s.deletionPath(s.two, s.team), s.deletionBody(nil), http.StatusNotFound, "space_not_found")
	s.refused(s.alice.cookie, http.MethodDelete, s.deletionPath(s.two, s.team), map[string]any{"password": fakePassword}, http.StatusNotFound, "space_deletion_not_found")
	s.assertNothingDeleted("another workspace's admin")
}

func TestAskingNeedsThePasswordTheNameAndTheGenerationAndOnlyForASharedSpace(t *testing.T) {
	s := holdsStack(t)
	path := s.deletionPath(s.one, s.team)
	generation := s.scalar(`SELECT generation FROM spaces WHERE id = ?`, s.team)
	for name, body := range map[string]map[string]any{
		"no password":  s.deletionBody(map[string]any{"password": nil}),
		"a wrong one":  s.deletionBody(map[string]any{"password": "fake-wrong-password"}),
		"an empty one": s.deletionBody(map[string]any{"password": ""}),
	} {
		code, reply := s.browser(s.alice.cookie, http.MethodPost, path, body)
		if code < 400 || (reply["code"] != "current_password_required" && reply["code"] != "wrong_password") {
			t.Errorf("%s: %d %v", name, code, reply)
		}
	}
	s.refused(s.alice.cookie, http.MethodPost, path, s.deletionBody(map[string]any{"name": "team"}), http.StatusBadRequest, "space_deletion_name")
	s.refused(s.alice.cookie, http.MethodPost, path, s.deletionBody(map[string]any{"name": " Team"}), http.StatusBadRequest, "space_deletion_name")
	s.refused(s.alice.cookie, http.MethodPost, path, s.deletionBody(map[string]any{"name": ""}), http.StatusBadRequest, "space_deletion_name")
	s.refused(s.alice.cookie, http.MethodPost, path, s.deletionBody(map[string]any{"generation": generation + 1}), http.StatusConflict, "space_deletion_generation")
	s.refused(s.alice.cookie, http.MethodPost, path, s.deletionBody(map[string]any{"generation": 0}), http.StatusConflict, "space_deletion_generation")
	s.refused(s.alice.cookie, http.MethodPost, path, s.deletionBody(map[string]any{"nope": 1}), http.StatusBadRequest, "invalid_json")
	s.refused(s.alice.cookie, http.MethodPost, s.deletionPath(s.one, s.alice.private), s.deletionBody(map[string]any{"name": "Alice"}), http.StatusNotFound, "space_not_found")
	s.refused(s.alice.cookie, http.MethodPost, s.deletionPath(s.one, s.bob.private), s.deletionBody(nil), http.StatusNotFound, "space_not_found")
	s.refused(s.alice.cookie, http.MethodPost, s.deletionPath(s.one, 999999), s.deletionBody(nil), http.StatusNotFound, "space_not_found")
	s.refused(s.alice.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/spaces/abc/deletion", s.one), s.deletionBody(nil), http.StatusNotFound, "space_not_found")
	s.assertNothingDeleted("a refused request")
	if s.archivedAt(s.alice.private) != "" || s.archivedAt(s.bob.private) != "" {
		t.Fatal("a private space was archived")
	}
}

func TestARequestArchivesTheSpaceAndACancelRestoresIt(t *testing.T) {
	s := holdsStack(t)
	path := s.deletionPath(s.one, s.team)
	s.refused(s.alice.cookie, http.MethodGet, path, nil, http.StatusNotFound, "space_deletion_not_found")
	s.refused(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword}, http.StatusNotFound, "space_deletion_not_found")

	code, asked := s.browser(s.alice.cookie, http.MethodPost, path, s.deletionBody(nil))
	if code != http.StatusCreated || asked["state"] != "requested" || asked["was_archived"] != false || id(asked["space_id"]) != s.team {
		t.Fatalf("request = %d %v", code, asked)
	}
	if by, _ := asked["requested_by"].(map[string]any); id(by["id"]) != s.alice.id || by["name"] != "Alice" || asked["cancelled_at"] != nil {
		t.Fatalf("requested = %v", asked)
	}
	requested, err := time.Parse("2006-01-02T15:04:05.000Z", asked["requested_at"].(string))
	if err != nil {
		t.Fatal(err)
	}
	purge, err := time.Parse("2006-01-02T15:04:05.000Z", asked["purge_after"].(string))
	if err != nil || purge.Sub(requested) != 30*24*time.Hour {
		t.Fatalf("purge_after %v is not 30 days after %v: %v", purge, requested, err)
	}
	if s.archivedAt(s.team) == "" || s.deletionAudits() != 1 {
		t.Fatalf("archived %q, %d audit rows", s.archivedAt(s.team), s.deletionAudits())
	}
	if code, got := s.browser(s.alice.cookie, http.MethodGet, path, nil); code != http.StatusOK || id(got["id"]) != id(asked["id"]) {
		t.Fatalf("get = %d %v", code, got)
	}
	_, space := s.browser(s.bob.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces/%d", s.one, s.team), nil)
	if space["archived_at"] == nil {
		t.Fatalf("the space isn't archived for its members: %v", space)
	}
	s.refused(s.alice.cookie, http.MethodPost, path, s.deletionBody(nil), http.StatusConflict, "space_deletion_pending")
	patch := fmt.Sprintf("/api/workspaces/%d/spaces/%d", s.one, s.team)
	s.refused(s.alice.cookie, http.MethodPatch, patch, map[string]any{"archived": false}, http.StatusConflict, "space_deletion_locked")
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, patch, map[string]any{"archived": true}); code != http.StatusOK {
		t.Fatalf("archiving an archived space = %d", code)
	}
	if s.archivedAt(s.team) == "" || s.deletionAudits() != 1 {
		t.Fatal("a refused or repeated change altered the request")
	}

	s.refused(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": "fake-wrong-password"}, http.StatusForbidden, "wrong_password")
	if s.scalar(`SELECT count(*) FROM space_deletions WHERE state = 'requested'`) != 1 {
		t.Fatal("a cancel with a wrong password changed the request")
	}
	s.refused(s.bob.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword}, http.StatusForbidden, "admin_only")
	code, cancelled := s.browser(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword})
	if code != http.StatusOK || cancelled["state"] != "cancelled" || cancelled["cancelled_at"] == nil {
		t.Fatalf("cancel = %d %v", code, cancelled)
	}
	if by, _ := cancelled["cancelled_by"].(map[string]any); id(by["id"]) != s.alice.id {
		t.Fatalf("cancelled = %v", cancelled)
	}
	if s.archivedAt(s.team) != "" || s.deletionAudits() != 2 {
		t.Fatalf("archived %q, %d audit rows after the cancel", s.archivedAt(s.team), s.deletionAudits())
	}
	s.refused(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword}, http.StatusNotFound, "space_deletion_not_found")
	if code, got := s.browser(s.alice.cookie, http.MethodGet, path, nil); code != http.StatusOK || got["state"] != "cancelled" {
		t.Fatalf("get after the cancel = %d %v", code, got)
	}
	if code, again := s.browser(s.alice.cookie, http.MethodPost, path, s.deletionBody(nil)); code != http.StatusCreated || id(again["id"]) == id(asked["id"]) {
		t.Fatalf("a new request after a cancel = %d %v", code, again)
	}
}

func TestACancelLeavesASpaceArchivedThatWasArchivedBefore(t *testing.T) {
	s := holdsStack(t)
	patch := fmt.Sprintf("/api/workspaces/%d/spaces/%d", s.one, s.team)
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, patch, map[string]any{"archived": true}); code != http.StatusOK {
		t.Fatalf("archive = %d", code)
	}
	before := s.archivedAt(s.team)
	path := s.deletionPath(s.one, s.team)
	code, asked := s.browser(s.alice.cookie, http.MethodPost, path, s.deletionBody(nil))
	if code != http.StatusCreated || asked["was_archived"] != true || s.archivedAt(s.team) != before {
		t.Fatalf("request = %d %v, archived %q was %q", code, asked, s.archivedAt(s.team), before)
	}
	if code, cancelled := s.browser(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword}); code != http.StatusOK {
		t.Fatalf("cancel = %d %v", code, cancelled)
	}
	if s.archivedAt(s.team) != before {
		t.Fatalf("archived %q after the cancel, was %q", s.archivedAt(s.team), before)
	}
}

func TestALegalHoldRefusesARequestButNotACancel(t *testing.T) {
	s := holdsStack(t)
	path := s.deletionPath(s.one, s.team)
	code, held := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), s.spaceHold(nil))
	if code != http.StatusCreated {
		t.Fatalf("place = %d %v", code, held)
	}
	s.refused(s.alice.cookie, http.MethodPost, path, s.deletionBody(nil), http.StatusConflict, "space_deletion_held")
	s.assertNothingDeleted("a held space")
	release := s.holdsPath(s.one, fmt.Sprintf("/%d/release", id(held["id"])))
	if code, reply := s.browser(s.alice.cookie, http.MethodPost, release, map[string]any{"password": fakePassword}); code != http.StatusOK {
		t.Fatalf("release = %d %v", code, reply)
	}
	if code, asked := s.browser(s.alice.cookie, http.MethodPost, path, s.deletionBody(nil)); code != http.StatusCreated {
		t.Fatalf("request after the release = %d %v", code, asked)
	}
	if code, second := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), s.spaceHold(nil)); code != http.StatusCreated {
		t.Fatalf("place during the grace period = %d %v", code, second)
	}
	if code, cancelled := s.browser(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword}); code != http.StatusOK {
		t.Fatalf("cancel under a hold = %d %v", code, cancelled)
	}
	if s.archivedAt(s.team) != "" {
		t.Fatal("the cancel left the space archived")
	}
}

func TestAHoldOnAnotherGenerationOrKindOrSpaceDoesNotRefuseARequest(t *testing.T) {
	s := holdsStack(t)
	other := s.scalar(`SELECT id FROM spaces WHERE id = ?`, s.secret)
	s.exec(`INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation, label) VALUES (?, 'space', ?, ?, '')`, s.one, other, s.scalar(`SELECT generation FROM spaces WHERE id = ?`, other))
	s.exec(`INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation, label) VALUES (?, 'space', ?, 9999, '')`, s.one, s.team)
	s.exec(`INSERT INTO legal_holds (workspace_id, kind, range_from, label) VALUES (?, 'audit_range', '2026-01-01T00:00:00.000Z', '')`, s.one)
	if code, asked := s.browser(s.alice.cookie, http.MethodPost, s.deletionPath(s.one, s.team), s.deletionBody(nil)); code != http.StatusCreated {
		t.Fatalf("request = %d %v", code, asked)
	}
}

func TestTheGraceIsTheOperatorsSettingAndTheAuditEventKeepsNoName(t *testing.T) {
	s := newStackWith(t, func(o *Options) {
		key, err := serverkey.Load(o.BackupDataDir)
		if err != nil {
			t.Fatal(err)
		}
		o.Auth.Key = key
		o.SpaceDeleteGrace = 7 * 24 * time.Hour
	})
	code, asked := s.browser(s.alice.cookie, http.MethodPost, s.deletionPath(s.one, s.team), s.deletionBody(nil))
	if code != http.StatusCreated {
		t.Fatalf("request = %d %v", code, asked)
	}
	requested, _ := time.Parse("2006-01-02T15:04:05.000Z", asked["requested_at"].(string))
	purge, _ := time.Parse("2006-01-02T15:04:05.000Z", asked["purge_after"].(string))
	if purge.Sub(requested) != 7*24*time.Hour {
		t.Fatalf("grace = %v", purge.Sub(requested))
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'space_deletion_requested'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(details, "Team") || !strings.Contains(details, `"purge_days":7`) {
		t.Fatalf("details = %s", details)
	}
}

func TestADisabledAdminCannotAskForADeletion(t *testing.T) {
	s := holdsStack(t)
	s.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, s.alice.id)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		if code, reply := s.browser(s.alice.cookie, method, s.deletionPath(s.one, s.team), s.deletionBody(nil)); code < 400 {
			t.Errorf("a disabled admin reached %s: %d %v", method, code, reply)
		}
	}
	s.assertNothingDeleted("a disabled admin")
}

func TestTheLedgerAndTheLockAreEnforcedByTheSchema(t *testing.T) {
	s := holdsStack(t)
	path := s.deletionPath(s.one, s.team)
	if code, asked := s.browser(s.alice.cookie, http.MethodPost, path, s.deletionBody(nil)); code != http.StatusCreated {
		t.Fatalf("request = %d %v", code, asked)
	}
	for name, q := range map[string]string{
		"unarchiving the space":        `UPDATE spaces SET archived_at = NULL WHERE id = ?`,
		"moving the purge date":        `UPDATE space_deletions SET purge_after = '2999-01-01T00:00:00.000Z' WHERE space_id = ?`,
		"naming another space":         `UPDATE space_deletions SET space_id = space_id + 1 WHERE space_id = ?`,
		"deleting the row":             `DELETE FROM space_deletions WHERE space_id = ?`,
		"a second pending request":     `INSERT INTO space_deletions (workspace_id, space_id, space_generation, was_archived, requested_at, purge_after) SELECT workspace_id, space_id, space_generation, 0, requested_at, purge_after FROM space_deletions WHERE space_id = ?`,
		"replacing the row by its id":  `INSERT OR REPLACE INTO space_deletions (id, workspace_id, space_id, space_generation, was_archived, requested_at, purge_after) SELECT id, workspace_id, space_id, space_generation, 0, requested_at, purge_after FROM space_deletions WHERE space_id = ?`,
		"replacing the row with no id": `INSERT OR REPLACE INTO space_deletions (workspace_id, space_id, space_generation, was_archived, requested_at, purge_after) SELECT workspace_id, space_id, space_generation, 1, requested_at, '2999-01-01T00:00:00.000Z' FROM space_deletions WHERE space_id = ?`,
		"skipping to purged":           `UPDATE space_deletions SET state = 'purged', purge_started_at = '2999-01-01T00:00:00.000Z', purged_at = '2999-01-01T00:00:00.000Z' WHERE space_id = ?`,
		"purging before the date":      `UPDATE space_deletions SET state = 'purging', purge_started_at = '2026-01-01T00:00:00.000Z' WHERE space_id = ?`,
		"purging with no stamp":        `UPDATE space_deletions SET state = 'purging' WHERE space_id = ?`,
	} {
		if _, err := s.db.Exec(q, s.team); err == nil {
			t.Errorf("%s was allowed", name)
		}
	}
	if s.archivedAt(s.team) == "" || s.deletionRows() != 1 {
		t.Fatal("the schema let the request change")
	}
	var purgeAfter string
	var wasArchived int64
	if err := s.db.QueryRow(`SELECT purge_after, was_archived FROM space_deletions WHERE space_id = ?`, s.team).Scan(&purgeAfter, &wasArchived); err != nil {
		t.Fatal(err)
	}
	if purgeAfter == "2999-01-01T00:00:00.000Z" || wasArchived != 0 || s.scalar(`SELECT count(*) FROM space_deletions WHERE state = 'requested'`) != 1 {
		t.Fatalf("a refused write changed the row: %q, was_archived %d", purgeAfter, wasArchived)
	}
	if code, cancelled := s.browser(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword}); code != http.StatusOK {
		t.Fatalf("cancel = %d %v", code, cancelled)
	}
	if _, err := s.db.Exec(`UPDATE space_deletions SET state = 'requested', cancelled_at = NULL WHERE space_id = ?`, s.team); err == nil {
		t.Error("a cancelled request was reopened")
	}
}

func purgingStack(t *testing.T) *stack {
	t.Helper()
	return newStackWith(t, func(o *Options) {
		key, err := serverkey.Load(o.BackupDataDir)
		if err != nil {
			t.Fatal(err)
		}
		o.Auth.Key = key
		o.SpaceDeleteGrace = 5 * time.Millisecond
	})
}

const nowStamp = `strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`

func TestAPurgingRequestCannotBeCancelledOrUnarchivedAndOnlyGoesForward(t *testing.T) {
	s := purgingStack(t)
	path := s.deletionPath(s.one, s.team)
	if code, asked := s.browser(s.alice.cookie, http.MethodPost, path, s.deletionBody(nil)); code != http.StatusCreated {
		t.Fatalf("request = %d %v", code, asked)
	}
	for name, q := range map[string]string{
		"purging before the date": `UPDATE space_deletions SET state = 'purging', purge_started_at = '2020-01-01T00:00:00.000Z' WHERE space_id = ?`,
		"skipping to purged":      `UPDATE space_deletions SET state = 'purged', purge_started_at = ` + nowStamp + `, purged_at = ` + nowStamp + ` WHERE space_id = ?`,
		"purging with no stamp":   `UPDATE space_deletions SET state = 'purging' WHERE space_id = ?`,
		"a stamp with no purge":   `UPDATE space_deletions SET purge_started_at = ` + nowStamp + ` WHERE space_id = ?`,
		"purged with no purge":    `UPDATE space_deletions SET purged_at = ` + nowStamp + ` WHERE space_id = ?`,
		"purging and cancelled":   `UPDATE space_deletions SET state = 'purging', purge_started_at = ` + nowStamp + `, cancelled_at = ` + nowStamp + ` WHERE space_id = ?`,
		"an unknown state":        `UPDATE space_deletions SET state = 'removed' WHERE space_id = ?`,
	} {
		if _, err := s.db.Exec(q, s.team); err == nil {
			t.Errorf("%s was allowed", name)
		}
	}
	if s.scalar(`SELECT count(*) FROM space_deletions WHERE state = 'requested' AND purge_started_at IS NULL AND purged_at IS NULL`) != 1 {
		t.Fatal("a refused write changed the request")
	}
	time.Sleep(30 * time.Millisecond)
	s.exec(`UPDATE space_deletions SET state = 'purging', purge_started_at = `+nowStamp+` WHERE space_id = ?`, s.team)

	s.refused(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword}, http.StatusConflict, "space_deletion_purging")
	err := s.inTx(func(ctx context.Context, tx *sql.Tx) error {
		_, err := s.deletionService().CancelTx(ctx, tx, s.one, s.alice.id, s.team)
		return err
	})
	var api *apierr.Error
	if !errors.As(err, &api) || api.Code != apierr.CodeSpaceDeletionPurging {
		t.Fatalf("CancelTx of a purging request = %v", err)
	}
	s.refused(s.alice.cookie, http.MethodPost, path, s.deletionBody(nil), http.StatusConflict, "space_deletion_pending")
	patch := fmt.Sprintf("/api/workspaces/%d/spaces/%d", s.one, s.team)
	s.refused(s.alice.cookie, http.MethodPatch, patch, map[string]any{"archived": false}, http.StatusConflict, "space_deletion_locked")
	if s.archivedAt(s.team) == "" || s.deletionAudits() != 1 || s.scalar(`SELECT count(*) FROM space_deletions WHERE state = 'purging'`) != 1 {
		t.Fatalf("a refused cancel or unarchive changed the request: archived %q, %d audit rows", s.archivedAt(s.team), s.deletionAudits())
	}
	if code, got := s.browser(s.alice.cookie, http.MethodGet, path, nil); code != http.StatusOK || got["state"] != "purging" {
		t.Fatalf("get while purging = %d %v", code, got)
	}

	for name, q := range map[string]string{
		"unarchiving the space":    `UPDATE spaces SET archived_at = NULL WHERE id = ?`,
		"back to requested":        `UPDATE space_deletions SET state = 'requested', purge_started_at = NULL WHERE space_id = ?`,
		"to cancelled":             `UPDATE space_deletions SET state = 'cancelled', cancelled_at = ` + nowStamp + ` WHERE space_id = ?`,
		"moving the start":         `UPDATE space_deletions SET purge_started_at = '2999-01-01T00:00:00.000Z' WHERE space_id = ?`,
		"deleting the row":         `DELETE FROM space_deletions WHERE space_id = ?`,
		"a second pending request": `INSERT INTO space_deletions (workspace_id, space_id, space_generation, was_archived, requested_at, purge_after) SELECT workspace_id, space_id, space_generation, 0, requested_at, purge_after FROM space_deletions WHERE space_id = ?`,
		"replacing the row, no id": `INSERT OR REPLACE INTO space_deletions (workspace_id, space_id, space_generation, was_archived, requested_at, purge_after) SELECT workspace_id, space_id, space_generation, 0, requested_at, '2999-01-01T00:00:00.000Z' FROM space_deletions WHERE space_id = ?`,
	} {
		if _, err := s.db.Exec(q, s.team); err == nil {
			t.Errorf("%s was allowed while purging", name)
		}
	}
	if s.scalar(`SELECT count(*) FROM space_deletions WHERE state = 'purging' AND purge_started_at < '2999'`) != 1 || s.deletionRows() != 1 {
		t.Fatal("the schema let a purging request change")
	}
	s.exec(`UPDATE space_deletions SET state = 'purged', purged_at = `+nowStamp+` WHERE space_id = ?`, s.team)
	for name, q := range map[string]string{
		"purged back to purging": `UPDATE space_deletions SET state = 'purging', purged_at = NULL WHERE space_id = ?`,
		"purged to cancelled":    `UPDATE space_deletions SET state = 'cancelled', cancelled_at = ` + nowStamp + `, purged_at = NULL, purge_started_at = NULL WHERE space_id = ?`,
		"moving the purged time": `UPDATE space_deletions SET purged_at = '2999-01-01T00:00:00.000Z' WHERE space_id = ?`,
	} {
		if _, err := s.db.Exec(q, s.team); err == nil {
			t.Errorf("%s was allowed", name)
		}
	}
}

func (s *stack) deletionService() *spacedeletion.Service {
	return spacedeletion.New(s.db, access.New(s.db, nil), 0)
}

func (s *stack) inTx(fn func(ctx context.Context, tx *sql.Tx) error) error {
	s.t.Helper()
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := fn(ctx, tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		s.t.Fatal(err)
	}
	return nil
}

func requireAdminOnly(t *testing.T, who string, err error) {
	t.Helper()
	var api *apierr.Error
	if !errors.As(err, &api) || api.Code != apierr.CodeAdminOnly {
		t.Fatalf("%s: err = %v, want admin_only", who, err)
	}
}

func TestTheServiceChecksTheAdminRoleInItsOwnTransaction(t *testing.T) {
	s := holdsStack(t)
	svc := s.deletionService()
	generation := s.scalar(`SELECT generation FROM spaces WHERE id = ?`, s.team)
	in := spacedeletion.Request{Name: "Team", Generation: generation}
	request := func(user int64) error {
		return s.inTx(func(ctx context.Context, tx *sql.Tx) error {
			_, err := svc.RequestTx(ctx, tx, s.one, user, s.team, in)
			return err
		})
	}
	cancel := func(user int64) error {
		return s.inTx(func(ctx context.Context, tx *sql.Tx) error {
			_, err := svc.CancelTx(ctx, tx, s.one, user, s.team)
			return err
		})
	}

	requireAdminOnly(t, "a member asking", request(s.bob.id))
	requireAdminOnly(t, "a stranger asking", request(999999))
	s.exec(`UPDATE memberships SET role = 'member' WHERE user_id = ? AND workspace_id = ?`, s.alice.id, s.one)
	requireAdminOnly(t, "a demoted admin asking", request(s.alice.id))
	s.assertNothingDeleted("a refused service request")
	s.exec(`UPDATE memberships SET role = 'admin' WHERE user_id = ? AND workspace_id = ?`, s.alice.id, s.one)

	if err := request(s.alice.id); err != nil {
		t.Fatal(err)
	}
	requireAdminOnly(t, "a member cancelling", cancel(s.bob.id))
	requireAdminOnly(t, "a stranger cancelling", cancel(999999))
	s.exec(`UPDATE memberships SET role = 'member' WHERE user_id = ? AND workspace_id = ?`, s.alice.id, s.one)
	requireAdminOnly(t, "a demoted admin cancelling", cancel(s.alice.id))
	if s.scalar(`SELECT count(*) FROM space_deletions WHERE state = 'requested'`) != 1 || s.archivedAt(s.team) == "" || s.deletionAudits() != 1 {
		t.Fatalf("a refused cancel changed the request: archived %q, %d audit rows", s.archivedAt(s.team), s.deletionAudits())
	}
}

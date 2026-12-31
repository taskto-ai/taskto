package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
)

const foundPath = "/api/me/found-sign-ins"

func (e *env) found(c *client) []FoundSignIn {
	e.t.Helper()
	rec := c.do(http.MethodGet, foundPath, nil)
	expect(e.t, rec, http.StatusOK)
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		e.t.Errorf("Cache-Control = %q", got)
	}
	return decode[FoundSignInList](e.t, rec).SignIns
}

func actionsOf(f FoundSignIn) []string {
	names := make([]string, len(f.Actions))
	for i, a := range f.Actions {
		names[i] = a.Action
	}
	slices.Sort(names)
	return names
}

func TestTheReportOfAFoundSignInHoldsWhatItAndWhatItMadeDidAndNothingElse(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	ownerID := e.userID(owner)
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	window := e.desktopLoginBy(inBrowser)
	e.accessToken(inBrowser, ws)
	e.invite(window, ws, "guest@example.com", RoleMember)
	e.invite(owner, ws, "mine@example.com", RoleMember)
	kept := e.accessToken(owner, ws)

	e.endInBrowser(ownerID, inBrowser)
	e.wantToken("the owner's own token", kept, true)

	list := e.found(owner)
	if len(list) != 1 {
		t.Fatalf("%d reports, want 1", len(list))
	}
	got := list[0]
	if got.DesktopLoginsEnded != 1 || got.AccessEnded != 1 || got.Browser == "" || got.OS == "" || got.StartedAt == "" || got.EndedAt == "" || got.More {
		t.Errorf("report = %+v", got)
	}
	names := actionsOf(got)
	for _, want := range []string{audit.AccessTokenCreated, audit.InviteCreated} {
		if n := len(slices.DeleteFunc(slices.Clone(names), func(s string) bool { return s != want })); n != 1 {
			t.Errorf("%s is in the report %d times, want 1: %v", want, n, names)
		}
	}
	for _, a := range got.Actions {
		if a.Action == audit.AccessTokenCreated && a.Name != nil {
			t.Errorf("a revoked token still has a name: %q", *a.Name)
		}
		if a.Action == audit.InviteCreated && (a.WorkspaceID == nil || *a.WorkspaceID != ws) {
			t.Errorf("the invitation's workspace = %v", a.WorkspaceID)
		}
	}
	body := owner.do(http.MethodGet, foundPath, nil).Body.String()
	for what, secret := range map[string]string{"an invited address": "guest@example.com", "a client address": "192.0.2.1"} {
		if strings.Contains(body, secret) {
			t.Errorf("the report shows %s", what)
		}
	}
	ids := e.reportedSessions(got.ID)
	if len(ids) != 2 {
		t.Errorf("%d logins in the report, want 2", len(ids))
	}
	for _, id := range ids {
		if strings.Contains(body, id) {
			t.Error("the report shows a login's internal id")
		}
	}
}

func (e *env) reportedSessions(found int64) []string {
	e.t.Helper()
	rows, err := e.db.Query(`SELECT session FROM found_sign_in_sessions WHERE found_id = ?`, found)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			e.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return ids
}

func TestAReportIsReadByItsPersonInABrowserOnly(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	alice, _ := e.join(e.invite(owner, ws, "alice@example.com", RoleMember), "Alice")
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	token := e.accessToken(owner, ws)
	e.endInBrowser(e.userID(alice), inBrowser)

	if n := len(e.found(owner)); n != 1 {
		t.Errorf("the person has %d reports, want 1", n)
	}
	if n := len(e.found(alice)); n != 0 {
		t.Errorf("another person reads %d reports", n)
	}
	expect(t, e.client().do(http.MethodGet, foundPath, nil), http.StatusUnauthorized)
	if code := e.withToken(token, http.MethodGet, foundPath, nil); code != http.StatusForbidden && code != http.StatusUnauthorized {
		t.Errorf("an access token reads the reports: %d", code)
	}
}

func TestAReportKeepsAnotherPersonsEventsOut(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	alice, _ := e.join(e.invite(owner, ws, "alice@example.com", RoleMember), "Alice")
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	e.accessToken(inBrowser, ws)
	e.endInBrowser(e.userID(owner), inBrowser)
	before := len(e.found(owner)[0].Actions)
	e.run(`INSERT INTO audit_events (workspace_id, actor_id, actor_kind, action, target_type, details, session)
		SELECT ?, ?, 'user', 'invite_created', 'invite', '{}', session FROM found_sign_in_sessions`, ws, e.userID(alice))
	if n := len(e.found(owner)[0].Actions); n != before {
		t.Errorf("%d actions with another person's event, want %d", n, before)
	}
}

func TestAWorkspaceThePersonLeftIsNotNamed(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	ownerID := e.userID(owner)
	other := e.addWorkspace(ownerID, "Other")
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	e.accessToken(inBrowser, other)
	e.endInBrowser(ownerID, inBrowser)
	e.run(`DELETE FROM memberships WHERE user_id = ? AND workspace_id = ?`, ownerID, other)
	for _, a := range e.found(owner)[0].Actions {
		if a.Action == audit.AccessTokenCreated && (a.WorkspaceID != nil || !a.WorkspaceLeft || a.Name != nil) {
			t.Errorf("action = %+v", a)
		}
	}
}

func TestWhatADesktopLoginThatLeftFirstDidIsInTheReport(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	window := e.desktopLoginBy(inBrowser)
	second := e.desktopLoginBy(window)
	e.invite(second, ws, "guest@example.com", RoleMember)
	expect(t, second.do(http.MethodPost, "/api/logout", nil), http.StatusNoContent)
	expect(t, window.do(http.MethodPost, "/api/logout", nil), http.StatusNoContent)
	e.endInBrowser(e.userID(owner), inBrowser)
	if names := actionsOf(e.found(owner)[0]); !slices.Contains(names, audit.InviteCreated) {
		t.Errorf("the invitation isn't in the report: %v", names)
	}
}

func TestAnEventOfAnAccessTokenIsOfTheLoginThatMadeIt(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	token := e.accessToken(inBrowser, ws)
	u, tok, err := e.svc.LookupToken(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	record := func(ctx context.Context, actor int64, action string) {
		t.Helper()
		if err := e.svc.write(ctx, func(tx *sql.Tx) error {
			return audit.Record(ctx, tx, audit.Event{Workspace: ws, Actor: actor, Action: action, TargetType: audit.TargetAccessToken, Target: tok.ID,
				Details: map[bool]audit.Details{true: {}, false: nil}[action != audit.AccessTokenUsed]})
		}); err != nil {
			t.Fatal(err)
		}
	}
	ctx := tok.Attribute(t.Context(), u.ID)
	sessionOfLast := func() sql.NullString {
		var s sql.NullString
		if err := e.db.QueryRow(`SELECT session FROM audit_events ORDER BY id DESC LIMIT 1`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	record(ctx, u.ID, audit.RoutineRemoved)
	if !sessionOfLast().Valid {
		t.Error("an event made with the token has no login")
	}
	alice, _ := e.join(e.invite(owner, ws, "alice@example.com", RoleMember), "Alice")
	record(ctx, e.userID(alice), audit.RoutineRemoved)
	if sessionOfLast().Valid {
		t.Error("another actor's event is of this login")
	}
	record(t.Context(), u.ID, audit.RoutineRemoved)
	if sessionOfLast().Valid {
		t.Error("an event with no request is of a login")
	}
}

func TestEachFoundSignInIsToldOnceInTheTransactionThatEndsIt(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	ownerID := e.userID(owner)
	type told struct{ user, found int64 }
	var all []told
	var fail error
	e.svc.OnSignInFound(func(_ context.Context, _ *sql.Tx, user, found int64) error {
		all = append(all, told{user, found})
		return fail
	})
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	hash := browserHash(t, inBrowser)
	fail = errors.New("no notice")
	if _, err := e.svc.EndAgentBrowserLogins(t.Context(), ownerID, []string{hash}); err == nil {
		t.Fatal("a login ended with no notice")
	}
	e.wantLogin("the login after a failed notice", inBrowser, http.StatusOK)
	if n := e.count(`SELECT count(*) FROM found_sign_ins`); n != 0 {
		t.Fatalf("%d reports after a failed notice", n)
	}
	fail, all = nil, nil
	for range 3 {
		if _, err := e.svc.EndAgentBrowserLogins(t.Context(), ownerID, []string{hash}); err != nil {
			t.Fatal(err)
		}
	}
	if len(all) != 1 || all[0].user != ownerID || all[0].found != e.found(owner)[0].ID {
		t.Errorf("told %v", all)
	}
}

func TestALongReportSaysThereIsMore(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	ownerID := e.userID(owner)
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	e.endInBrowser(ownerID, inBrowser)
	for range maxFoundActions + 1 {
		e.run(`INSERT INTO audit_events (workspace_id, actor_id, actor_kind, action, target_type, details, session)
			SELECT ?, ?, 'user', 'invite_created', 'invite', '{}', session FROM found_sign_in_sessions`, ws, ownerID)
	}
	if got := e.found(owner)[0]; !got.More || len(got.Actions) != maxFoundActions {
		t.Errorf("%d actions, more = %v", len(got.Actions), got.More)
	}
}

func TestSweepEndedRemovesOldReports(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	ownerID := e.userID(owner)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i, ended := range []time.Time{now.Add(-FoundSignInRetention - time.Hour), now.Add(-FoundSignInRetention + time.Hour)} {
		e.run(`INSERT INTO found_sign_ins (id, user_id, browser, os, started_at, ended_at, desktop_logins_ended, access_ended) VALUES (?, ?, '', '', ?, ?, 0, 0)`,
			i+1, ownerID, stamp(ended), stamp(ended))
		e.run(`INSERT INTO found_sign_in_sessions (session, found_id) VALUES (?, ?)`, fmt.Sprint("s", i), i+1)
	}
	if _, err := SweepEnded(t.Context(), e.db, now); err != nil {
		t.Fatal(err)
	}
	if n, kept := e.count(`SELECT count(*) FROM found_sign_ins`), e.count(`SELECT count(*) FROM found_sign_in_sessions WHERE found_id = 2`); n != 1 || kept != 1 {
		t.Errorf("%d reports left, %d logins of the recent one", n, kept)
	}
	if n := e.count(`SELECT count(*) FROM found_sign_in_sessions`); n != 1 {
		t.Errorf("%d logins left", n)
	}
}

func TestARouteOutsideTheLoginChecksNamesTheCookiesLoginForItsOwnPersonOnly(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	alice, _ := e.join(e.invite(owner, ws, "alice@example.com", RoleMember), "Alice")
	ownerID, aliceID := e.userID(owner), e.userID(alice)
	record := func(c *client, bearer string, actor int64) bool {
		t.Helper()
		e.h = e.svc.ClientAddr(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			if err := e.svc.write(r.Context(), func(tx *sql.Tx) error {
				return audit.Record(r.Context(), tx, audit.Event{Actor: actor, Action: audit.Logout, TargetType: audit.TargetUser, Target: actor})
			}); err != nil {
				t.Error(err)
			}
		}))
		r := c.req(http.MethodPost, "/anywhere", nil)
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		c.send(r)
		var session sql.NullString
		if err := e.db.QueryRow(`SELECT session FROM audit_events ORDER BY id DESC LIMIT 1`).Scan(&session); err != nil {
			t.Fatal(err)
		}
		return session.Valid
	}
	if !record(owner, "", ownerID) {
		t.Error("an event of the cookie's person has no login")
	}
	if record(owner, "", aliceID) {
		t.Error("another person's event is of the cookie's login")
	}
	if record(owner, "ttp_x", ownerID) {
		t.Error("an event of a request with a token is of the cookie's login")
	}
}

func TestAnErasedAccountsEventsKeepNoLogin(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	ownerID := e.userID(owner)
	expect(t, owner.do(http.MethodPost, "/api/me/password", map[string]string{"current_password": ownerPassword, "new_password": "another-fake-password"}), http.StatusNoContent)
	if n := e.count(`SELECT count(*) FROM audit_events WHERE session IS NOT NULL AND actor_id = ?`, ownerID); n == 0 {
		t.Fatal("no event with a login")
	}
	e.run(`UPDATE audit_events SET client_addr = NULL`)
	if err := e.svc.write(t.Context(), func(tx *sql.Tx) error {
		_, err := audit.Erase(t.Context(), tx, ownerID, "", "owner@example.com")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE session IS NOT NULL`); n != 0 {
		t.Errorf("%d events keep the login of an erased account", n)
	}
}

func TestAFoundDesktopLoginKeepsWhatItDidThoughItsMakerStays(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	window := e.desktopLoginBy(owner)
	e.invite(window, ws, "guest@example.com", RoleMember)
	e.endInBrowser(e.userID(owner), window)
	if names := actionsOf(e.found(owner)[0]); !slices.Contains(names, audit.InviteCreated) {
		t.Errorf("the invitation isn't in the report: %v", names)
	}
}

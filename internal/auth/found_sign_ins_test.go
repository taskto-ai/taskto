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

func shownIn(f FoundSignIn) []FoundAction {
	var all []FoundAction
	for _, g := range f.Groups {
		all = append(all, g.Actions...)
	}
	return all
}

func actionsOf(f FoundSignIn) []string {
	names := []string{}
	for _, a := range shownIn(f) {
		names = append(names, a.Action)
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
	if got.DesktopLoginsEnded != 1 || got.AccessEnded != 1 || got.Browser == "" || got.OS == "" || got.StartedAt == "" || got.EndedAt == "" {
		t.Errorf("report = %+v", got)
	}
	names := actionsOf(got)
	for _, want := range []string{audit.AccessTokenCreated, audit.InviteCreated} {
		if n := len(slices.DeleteFunc(slices.Clone(names), func(s string) bool { return s != want })); n != 1 {
			t.Errorf("%s is in the report %d times, want 1: %v", want, n, names)
		}
	}
	for _, a := range shownIn(got) {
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
	if code := e.withToken(token, http.MethodGet, foundPath, nil); code != http.StatusForbidden {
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
	before := len(shownIn(e.found(owner)[0]))
	e.run(`INSERT INTO audit_events (workspace_id, actor_id, actor_kind, action, target_type, details, session)
		SELECT ?, ?, 'user', 'invite_created', 'invite', '{}', session FROM found_sign_in_sessions`, ws, e.userID(alice))
	if n := len(shownIn(e.found(owner)[0])); n != before {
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
	for _, a := range shownIn(e.found(owner)[0]) {
		if a.Action == audit.AccessTokenCreated && (a.WorkspaceID != nil || !a.WorkspaceLeft || a.Name != nil) {
			t.Errorf("action = %+v", a)
		}
	}
}

func TestTheReportOpensOnlyAChatThePersonCanStillOpen(t *testing.T) {
	e := newEnv(t, Options{})
	owner, other := e.setup()
	ownerID := e.userID(owner)
	ws := e.addWorkspace(ownerID, "Second")
	alice, _ := e.join(e.invite(owner, ws, "alice@example.com", RoleMember), "Alice")
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	e.endInBrowser(ownerID, inBrowser)
	const mine, trashed, elsewhere, hers, gone = 101, 102, 103, 104, 105
	for id, at := range map[int64][2]int64{mine: {ws, ownerID}, trashed: {ws, ownerID}, elsewhere: {other, ownerID}, hers: {ws, e.userID(alice)}} {
		e.run(`INSERT INTO conversations (id, workspace_id, owner_id, agent_id, title) VALUES (?, ?, ?, ?, ?)`, id, at[0], at[1], id, fmt.Sprint("Chat ", id))
	}
	e.run(`UPDATE conversations SET trashed_at = 1 WHERE id = ?`, trashed)
	shown := func(conversation any, permissions string) FoundAction {
		t.Helper()
		e.run(`INSERT INTO audit_events (workspace_id, actor_id, actor_kind, action, target_type, target_id, details, session, conversation_id)
			SELECT ?, ?, 'user', ?, 'user', ?, json_object('permissions', ?), session, ? FROM found_sign_in_sessions`,
			ws, ownerID, audit.ConversationPermissionsChanged, ownerID, permissions, conversation)
		for _, a := range shownIn(e.found(owner)[0]) {
			if a.Action == audit.ConversationPermissionsChanged {
				return a
			}
		}
		t.Fatal("the change isn't in the report")
		return FoundAction{}
	}
	for permissions, on := range map[string]bool{"allow_all": true, "ask": false} {
		a := shown(mine, permissions)
		if a.AllowAll == nil || *a.AllowAll != on || a.Conversation == nil || *a.Conversation != mine || a.Name == nil || *a.Name != "Chat 101" {
			t.Errorf("%s of the person's own chat = %+v", permissions, a)
		}
	}
	for what, conversation := range map[string]any{
		"a chat in Trash": trashed, "a chat of another workspace": elsewhere, "another person's chat": hers, "a deleted chat": gone, "an older event": nil,
	} {
		if a := shown(conversation, "allow_all"); a.Conversation != nil || a.Name != nil || a.AllowAll == nil || !*a.AllowAll {
			t.Errorf("%s = %+v", what, a)
		}
	}
	e.run(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
		SELECT id, created_at, '2026-12-30T10:00:00.000Z', '2027-01-30T10:00:00.000Z' FROM workspaces WHERE id = ?`, ws)
	if a := shown(mine, "allow_all"); a.Conversation != nil || a.Name != nil {
		t.Errorf("a chat of a suspended workspace = %+v", a)
	}
	e.run(`DELETE FROM memberships WHERE user_id = ? AND workspace_id = ?`, ownerID, ws)
	if a := shown(mine, "allow_all"); !a.WorkspaceLeft || a.Conversation != nil || a.Name != nil || a.AllowAll != nil {
		t.Errorf("a chat of a workspace the person left = %+v", a)
	}
}

func TestNoActionOfAChatOpensOneThePersonCannotOpen(t *testing.T) {
	e := newEnv(t, Options{})
	owner, other := e.setup()
	ownerID := e.userID(owner)
	ws := e.addWorkspace(ownerID, "Second")
	alice, _ := e.join(e.invite(owner, ws, "alice@example.com", RoleMember), "Alice")
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	e.endInBrowser(ownerID, inBrowser)
	const mine, elsewhere, hers, gone = 101, 102, 103, 104
	for id, at := range map[int64][2]int64{mine: {ws, ownerID}, elsewhere: {other, ownerID}, hers: {ws, e.userID(alice)}} {
		e.run(`INSERT INTO conversations (id, workspace_id, owner_id, agent_id, title) VALUES (?, ?, ?, ?, ?)`, id, at[0], at[1], id, fmt.Sprint("Chat ", id))
	}
	actions := []string{audit.ConversationShared, audit.ConversationTrashed, audit.ConversationRestored, audit.ConversationPublished, audit.ChildAccountChosen}
	did := func(chat int64) {
		t.Helper()
		e.run(`DELETE FROM audit_events WHERE target_type = 'conversation'`)
		for _, action := range actions {
			e.run(`INSERT INTO audit_events (workspace_id, actor_id, actor_kind, action, target_type, target_id, target_created_at, details, session)
				SELECT ?, ?, 'user', ?, 'conversation', ?, coalesce((SELECT created_at FROM conversations WHERE id = ?), 'x'), '{}', session
				FROM found_sign_in_sessions`, ws, ownerID, action, chat, chat)
		}
	}
	check := func(what string, opens bool) {
		t.Helper()
		seen := 0
		for _, a := range shownIn(e.found(owner)[0]) {
			if !slices.Contains(actions, a.Action) {
				continue
			}
			seen++
			if (a.Conversation != nil) != opens || (a.Name != nil) != opens {
				t.Errorf("%s of %s = %+v, want it to open: %v", a.Action, what, a, opens)
			}
		}
		if seen != len(actions) {
			t.Errorf("%d actions of %s, want %d", seen, what, len(actions))
		}
	}
	for what, chat := range map[string]int64{"a chat of another workspace": elsewhere, "another person's chat": hers, "a deleted chat": gone} {
		did(chat)
		check(what, false)
	}
	did(mine)
	check("the person's own chat", true)
	e.run(`UPDATE conversations SET trashed_at = 1 WHERE id = ?`, mine)
	check("a chat in Trash", false)
	e.run(`UPDATE conversations SET trashed_at = NULL WHERE id = ?`, mine)
	check("a restored chat", true)
	e.run(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
		SELECT id, created_at, '2026-12-30T10:00:00.000Z', '2027-01-30T10:00:00.000Z' FROM workspaces WHERE id = ?`, ws)
	check("a chat of a suspended workspace", false)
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

func (e *env) didAlso(ws, actor int64, action string, times int) {
	e.t.Helper()
	e.run(`WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO audit_events (workspace_id, actor_id, actor_kind, action, target_type, target_id, details, session)
		SELECT ?, ?, 'user', ?, 'access_token', n.i, '{}', s.session FROM n, (SELECT session FROM found_sign_in_sessions LIMIT 1) s`, times, ws, actor, action)
}

func (e *env) morePages(c *client, report int64, action string, before int64) []FoundAction {
	e.t.Helper()
	var all []FoundAction
	for {
		rec := c.do(http.MethodGet, fmt.Sprintf("%s/%d/actions?action=%s&before=%d", foundPath, report, action, before), nil)
		expect(e.t, rec, http.StatusOK)
		page := decode[FoundActionPage](e.t, rec)
		all = append(all, page.Actions...)
		if !page.More {
			return all
		}
		before = page.Actions[len(page.Actions)-1].ID
	}
}

func TestNoFloodOfOtherActionsHidesOneFromTheReport(t *testing.T) {
	const flood = 1200
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	ownerID := e.userID(owner)
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	e.invite(inBrowser, ws, "admin@example.com", RoleAdmin)
	e.endInBrowser(ownerID, inBrowser)
	e.didAlso(ws, ownerID, audit.AccessTokenScopeChanged, flood)
	e.didAlso(ws, ownerID, audit.SkillUpdated, flood)
	got := e.found(owner)[0]
	if names := actionsOf(got); !slices.Contains(names, audit.InviteCreated) {
		t.Fatalf("the invitation is hidden: %v", names)
	}
	for _, g := range got.Groups {
		if g.Action != audit.AccessTokenScopeChanged {
			continue
		}
		if g.Count != flood || len(g.Actions) != firstFoundPage {
			t.Fatalf("%d of %d shown first", len(g.Actions), g.Count)
		}
		ids := map[int64]bool{}
		for _, a := range append(g.Actions, e.morePages(owner, got.ID, g.Action, g.Actions[firstFoundPage-1].ID)...) {
			if a.Action != g.Action || ids[a.ID] {
				t.Fatalf("action %+v is of another kind or comes twice", a)
			}
			ids[a.ID] = true
		}
		if len(ids) != flood {
			t.Errorf("the pages hold %d actions, want %d", len(ids), flood)
		}
	}
}

func TestNoFloodOfReportsHidesAnOlderOne(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	ownerID := e.userID(owner)
	for i := range 2*foundSignInPage + 1 {
		e.run(`INSERT INTO found_sign_ins (id, user_id, browser, os, started_at, ended_at, desktop_logins_ended, access_ended) VALUES (?, ?, '', '', 'a', 'b', 0, 0)`, i+1, ownerID)
	}
	seen, path := []int64{}, foundPath
	for range 3 {
		rec := owner.do(http.MethodGet, path, nil)
		expect(t, rec, http.StatusOK)
		page := decode[FoundSignInList](t, rec)
		for _, f := range page.SignIns {
			seen = append(seen, f.ID)
		}
		if !page.More {
			break
		}
		path = fmt.Sprintf("%s?before=%d", foundPath, seen[len(seen)-1])
	}
	if len(seen) != 2*foundSignInPage+1 || seen[len(seen)-1] != 1 {
		t.Errorf("the pages hold %v", seen)
	}
	expect(t, owner.do(http.MethodGet, foundPath+"?before=x", nil), http.StatusBadRequest)
}

func TestThePagesOfAReportAreItsPersonsAlone(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	alice, _ := e.join(e.invite(owner, ws, "alice@example.com", RoleMember), "Alice")
	token := e.accessToken(owner, ws)
	inBrowser := e.loginAs("owner@example.com", ownerPassword, safariIOS)
	e.invite(inBrowser, ws, "guest@example.com", RoleMember)
	e.endInBrowser(e.userID(owner), inBrowser)
	path := fmt.Sprintf("%s/%d/actions?action=%s", foundPath, e.found(owner)[0].ID, audit.InviteCreated)
	rec := owner.do(http.MethodGet, path, nil)
	expect(t, rec, http.StatusOK)
	if n := len(decode[FoundActionPage](t, rec).Actions); n != 1 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("%d actions, Cache-Control %q", n, rec.Header().Get("Cache-Control"))
	}
	expect(t, alice.do(http.MethodGet, path, nil), http.StatusNotFound)
	expect(t, e.client().do(http.MethodGet, path, nil), http.StatusUnauthorized)
	if code := e.withToken(token, http.MethodGet, path, nil); code != http.StatusForbidden {
		t.Errorf("an access token reads a page: %d", code)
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
	e.run(`INSERT INTO audit_events (actor_id, actor_kind, action, target_type, details, conversation_id) VALUES (?, 'user', ?, 'user', '{}', 7)`,
		ownerID, audit.ConversationPermissionsChanged)
	if err := e.svc.write(t.Context(), func(tx *sql.Tx) error {
		_, err := audit.Erase(t.Context(), tx, ownerID, "", "owner@example.com")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE session IS NOT NULL`); n != 0 {
		t.Errorf("%d events keep the login of an erased account", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE conversation_id IS NOT NULL`); n != 0 {
		t.Errorf("%d events keep the chat of an erased account", n)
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

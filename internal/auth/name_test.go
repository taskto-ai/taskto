package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

func (e *env) nameOf(id int64) string {
	e.t.Helper()
	var name string
	if err := e.db.QueryRow(`SELECT name FROM users WHERE id = ?`, id).Scan(&name); err != nil {
		e.t.Fatal(err)
	}
	return name
}

func memberNames(t *testing.T, c *client, ws int64) map[int64]string {
	t.Helper()
	rec := c.do(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", ws), nil)
	expect(t, rec, http.StatusOK)
	out := map[int64]string{}
	for _, m := range decode[struct {
		Members []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"members"`
	}](t, rec).Members {
		out[m.ID] = m.Name
	}
	return out
}

func TestAPersonChangesTheirOwnNameAndEveryReadShowsIt(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, _ := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	ownerID, memberID := e.userID(owner), e.userID(member)
	ownerName := e.nameOf(ownerID)

	got := decode[me](t, member.do(http.MethodPatch, "/api/me", map[string]string{"name": "  Maria Silva  "}))
	if got.User.Name != "Maria Silva" || got.User.ID != memberID || got.User.Email != "member@example.com" {
		t.Fatalf("PATCH /api/me = %+v, want the trimmed name on the caller", got.User)
	}
	if got := decode[me](t, member.do(http.MethodGet, "/api/me", nil)); got.User.Name != "Maria Silva" {
		t.Fatalf("GET /api/me after the change = %q", got.User.Name)
	}
	names := memberNames(t, owner, ws)
	if names[memberID] != "Maria Silva" || names[ownerID] != ownerName {
		t.Fatalf("the members list = %v, want the member's new name and the owner's old one", names)
	}
	if got := e.nameOf(ownerID); got != ownerName {
		t.Fatalf("the owner's name became %q after a member's rename", got)
	}

	if got := decode[me](t, member.do(http.MethodPatch, "/api/me", map[string]string{"locale": "pt-BR"})); got.User.Name != "Maria Silva" {
		t.Fatalf("a request without a name changed it to %q", got.User.Name)
	}
	both := decode[me](t, member.do(http.MethodPatch, "/api/me", map[string]string{"name": "Maria", "locale": "pt-BR", "time_zone": "Europe/Lisbon"}))
	if both.User.Name != "Maria" || both.User.Locale != "pt-BR" || both.User.TimeZone != "Europe/Lisbon" {
		t.Fatalf("name, locale and time zone together = %+v", both.User)
	}
}

func TestANameChangeTakesTheSameLimitsAsSetupAndInvites(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	id := e.userID(owner)
	before := e.nameOf(id)
	long := strings.Repeat("x", maxNameLen+1)
	for _, bad := range []string{"", "   ", "\t\n", long, "Ana\nSilva", "Ana\x00", "Ana\u2028Silva", "Ana\u202eSilva", "Ana\u2066Silva"} {
		rec := owner.do(http.MethodPatch, "/api/me", map[string]string{"name": bad, "locale": "pt-BR"})
		expect(t, rec, http.StatusBadRequest)
		if got := decode[struct{ Code string }](t, rec).Code; got != string(apierr.CodeNameLength) {
			t.Errorf("%q: code %q, want %q", bad, got, apierr.CodeNameLength)
		}
	}
	expect(t, owner.do(http.MethodPatch, "/api/me", map[string]any{"name": 5, "locale": "pt-BR"}), http.StatusBadRequest)
	if got := e.nameOf(id); got != before {
		t.Fatalf("the name after refused changes = %q, want %q", got, before)
	}
	if n := e.count(`SELECT count(*) FROM users WHERE locale = 'pt-BR'`); n != 0 {
		t.Fatalf("%d users have pt-BR after refused names: a refused name must save no locale", n)
	}
	expect(t, owner.do(http.MethodPatch, "/api/me", map[string]any{"name": nil, "locale": "pt-BR"}), http.StatusOK)
	if n := e.count(`SELECT count(*) FROM users WHERE locale = 'pt-BR'`); n != 1 {
		t.Fatalf("%d users have pt-BR: a null name's request must save its locale", n)
	}

	exact := strings.Repeat("é", maxNameLen)
	if got := decode[me](t, owner.do(http.MethodPatch, "/api/me", map[string]string{"name": exact})); got.User.Name != exact {
		t.Fatalf("a name of %d characters = %q", maxNameLen, got.User.Name)
	}
}

func TestARefusedNameKeepsTheTimeZoneOfTheSameRequestUnset(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	id := e.userID(owner)
	expect(t, owner.do(http.MethodPatch, "/api/me", map[string]string{"name": "", "time_zone": "Asia/Tokyo"}), http.StatusBadRequest)
	if got := timeZoneOf(t, e, id); got != "" {
		t.Fatalf("a time zone was saved by a request whose name was refused: %q", got)
	}
}

func TestOnlyASessionOfThePersonChangesTheirName(t *testing.T) {
	tm := newTeam(t, Options{})
	e := tm.e
	before := e.nameOf(tm.memberID)

	if code := e.withToken(tm.token, http.MethodPatch, "/api/me", map[string]string{"name": "Token Name"}); code != http.StatusForbidden {
		t.Fatalf("PATCH /api/me with an access token = %d, want 403", code)
	}
	expect(t, e.client().do(http.MethodPatch, "/api/me", map[string]string{"name": "Nobody"}), http.StatusUnauthorized)
	if got := e.nameOf(tm.memberID); got != before {
		t.Fatalf("the name = %q after refused requests, want %q", got, before)
	}

	expect(t, tm.owner.do(http.MethodPatch, "/api/me", map[string]string{"name": "Owner Renamed"}), http.StatusOK)
	if got := e.nameOf(tm.memberID); got != before {
		t.Fatalf("the owner's rename changed the member's name to %q", got)
	}
	for _, path := range []string{
		fmt.Sprintf("/api/me/%d", tm.memberID),
		fmt.Sprintf("/api/workspaces/%d/members/%d", tm.ws, tm.memberID),
	} {
		rec := tm.owner.do(http.MethodPatch, path, map[string]string{"name": "Taken Over"})
		if rec.Code < 400 {
			t.Errorf("PATCH %s = %d, want a refusal", path, rec.Code)
		}
	}
	if got := e.nameOf(tm.memberID); got != before {
		t.Fatalf("an admin renamed the member: %q", got)
	}
}

func TestADisabledAccountCantChangeItsName(t *testing.T) {
	tm := newTeam(t, Options{})
	e := tm.e
	before := e.nameOf(tm.memberID)
	tm.disable()

	expect(t, tm.member.do(http.MethodPatch, "/api/me", map[string]string{"name": "After"}), http.StatusUnauthorized)

	req := httptest.NewRequest(http.MethodPatch, "/api/me", strings.NewReader(`{"name":"In Flight"}`))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(audit.WithActor(req.Context(), tm.memberID))
	req = req.WithContext(context.WithValue(req.Context(), userKey{}, User{ID: tm.memberID, Email: "member@example.com", Name: before}))
	rec := httptest.NewRecorder()
	e.svc.handleUpdateMe(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), string(apierr.CodeAccountDisabled)) {
		t.Fatalf("a request in flight when the account was disabled: %d %s", rec.Code, rec.Body.String())
	}
	if got := e.nameOf(tm.memberID); got != before {
		t.Fatalf("a disabled account's name became %q", got)
	}

	tm.enable()
	if code := tm.e.withToken(tm.token, http.MethodGet, "/api/me", nil); code == http.StatusInternalServerError {
		t.Fatalf("after enabling: %d", code)
	}
	member, code := e.login("member@example.com", otherPassword)
	if code != http.StatusOK {
		t.Fatalf("login after enabling: %d", code)
	}
	expect(t, member.do(http.MethodPatch, "/api/me", map[string]string{"name": "After Enable"}), http.StatusOK)
}

func TestANameChangeIsNotAudited(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	before := e.count(`SELECT count(*) FROM audit_events`)
	expect(t, owner.do(http.MethodPatch, "/api/me", map[string]string{"name": "Renamed Owner"}), http.StatusOK)
	if after := e.count(`SELECT count(*) FROM audit_events`); after != before {
		t.Fatalf("a name change recorded %d audit events", after-before)
	}
}

package auth

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/hostaddr"
)

const (
	ownURL     = "https://tasks.example.com"
	ownName    = "tasks.example.com"
	secondName = "machine.example.net"
)

type atHost struct {
	*client
	host string
}

func (c *client) at(host string) atHost { return atHost{c, host} }

func (a atHost) do(method, path string, body any) *httptest.ResponseRecorder {
	a.e.t.Helper()
	r := a.req(method, path, body)
	r.Host = a.host
	return a.send(r)
}

func wantOtherAddress(t *testing.T, rec *httptest.ResponseRecorder, status int, host string) {
	t.Helper()
	expect(t, rec, status)
	got := decode[struct {
		Code   apierr.Code
		Params map[string]string
	}](t, rec)
	if got.Code != apierr.CodeSignInAddress || got.Params["address"] != ownURL || got.Params["host"] != host {
		t.Fatalf("refused with %+v", got)
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatal("a refused sign-in set a cookie")
	}
}

func setupBody() map[string]string {
	return map[string]string{"email": "owner@example.com", "name": "Owner", "password": ownerPassword,
		"workspace_name": "Home", "setup_token": testSetupToken}
}

func ownHostEnv(t *testing.T, check string, others ...hostaddr.Address) (*env, atHost, int64) {
	t.Helper()
	e := newEnv(t, Options{PublicURL: ownURL, SignInHostCheck: check, SignInHosts: others})
	owner := e.client().at(ownName)
	rec := owner.do(http.MethodPost, "/api/setup", setupBody())
	expect(t, rec, http.StatusCreated)
	return e, owner, decode[me](t, rec).Workspaces[0].WorkspaceID
}

func TestSetupIsRefusedUnderASecondNameAndLeavesNothing(t *testing.T) {
	e := newEnv(t, Options{PublicURL: ownURL, SignInHostCheck: hostaddr.Refuse})
	wantOtherAddress(t, e.client().at(secondName).do(http.MethodPost, "/api/setup", setupBody()), http.StatusForbidden, secondName)
	if n := e.count(`SELECT (SELECT count(*) FROM users) + (SELECT count(*) FROM workspaces) + (SELECT count(*) FROM sessions)`); n != 0 {
		t.Fatalf("a refused setup left %d rows", n)
	}
	expect(t, e.client().at(ownName).do(http.MethodPost, "/api/setup", setupBody()), http.StatusCreated)
}

func TestEverySignInIsRefusedUnderASecondNameOfTheSameMachine(t *testing.T) {
	e, owner, ws := ownHostEnv(t, hostaddr.Refuse)
	post := func(path string, body any) func(atHost) *httptest.ResponseRecorder {
		return func(c atHost) *httptest.ResponseRecorder { return c.do(http.MethodPost, path, body) }
	}
	invite := func(email string) string {
		rec := owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/invites", ws), map[string]string{"email": email, "role": "member"})
		expect(t, rec, http.StatusCreated)
		return decode[struct{ Token string }](t, rec).Token
	}
	join := func(email string) int64 {
		c := e.client().at(ownName)
		rec := c.do(http.MethodPost, "/api/invites/accept", map[string]string{"token": invite(email), "name": "M", "password": otherPassword})
		expect(t, rec, http.StatusCreated)
		return decode[me](t, rec).User.ID
	}
	resetting := join("reset@example.com")
	rec := owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/members/%d/password-reset", ws, resetting), nil)
	expect(t, rec, http.StatusCreated)
	reset := decode[struct{ Token string }](t, rec).Token
	app := newDesktopApp()

	for _, way := range []struct {
		name string
		by   func(atHost) *httptest.ResponseRecorder
		ok   int
	}{
		{"a password", post("/api/login", map[string]string{"email": "owner@example.com", "password": ownerPassword}), http.StatusOK},
		{"an invitation", post("/api/invites/accept", map[string]string{"token": invite("new@example.com"), "name": "New", "password": otherPassword}), http.StatusCreated},
		{"a reset link", post("/api/password-reset", map[string]string{"token": reset, "password": "fake-changed-password"}), http.StatusOK},
		{"the desktop app", post(desktopPath+"exchange", app.proof(app.approvedBy(t, owner))), http.StatusOK},
	} {
		t.Run(way.name, func(t *testing.T) {
			before := e.count(`SELECT count(*) FROM sessions`)
			wantOtherAddress(t, way.by(e.client().at(secondName)), http.StatusForbidden, secondName)
			if after := e.count(`SELECT count(*) FROM sessions`); after != before {
				t.Fatalf("%d sessions, %d before", after, before)
			}
			own := e.client().at(ownName)
			expect(t, way.by(own), way.ok)
			expect(t, own.do(http.MethodGet, "/api/me", nil), http.StatusOK)
		})
	}
}

func TestATwoFactorCodeIsNotSpentUnderASecondName(t *testing.T) {
	e, owner, _ := ownHostEnv(t, hostaddr.Warn)
	secret := e.turnOn(owner.client, ownerPassword).secret
	e.nextStep()
	e.svc.SetSignInHostCheck(hostaddr.Refuse)
	rec := e.client().at(ownName).do(http.MethodPost, "/api/login", map[string]string{"email": "owner@example.com", "password": ownerPassword})
	expect(t, rec, http.StatusOK)
	body := map[string]string{"challenge": decode[struct{ Challenge string }](t, rec).Challenge, "code": e.codeNow(secret)}
	wantOtherAddress(t, e.client().at(secondName).do(http.MethodPost, "/api/login/two-factor", body), http.StatusForbidden, secondName)
	expect(t, e.client().at(ownName).do(http.MethodPost, "/api/login/two-factor", body), http.StatusOK)
}

func TestWithTwoFactorOnNothingBeginsUnderASecondName(t *testing.T) {
	e, owner, ws := ownHostEnv(t, hostaddr.Warn)
	invite := func(workspace int64) string {
		rec := owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/invites", workspace), map[string]string{"email": "member@example.com", "role": "member"})
		expect(t, rec, http.StatusCreated)
		return decode[struct{ Token string }](t, rec).Token
	}
	member := e.client().at(ownName)
	rec := member.do(http.MethodPost, "/api/invites/accept", map[string]string{"token": invite(ws), "name": "M", "password": otherPassword})
	expect(t, rec, http.StatusCreated)
	id := decode[me](t, rec).User.ID
	e.turnOn(member.client, otherPassword)
	rec = owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/members/%d/password-reset", ws, id), nil)
	expect(t, rec, http.StatusCreated)
	reset := map[string]string{"token": decode[struct{ Token string }](t, rec).Token, "password": "fake-changed-password"}
	rec = owner.do(http.MethodPost, "/api/workspaces", map[string]string{"name": "Second"})
	expect(t, rec, http.StatusCreated)
	second := map[string]string{"token": invite(decode[struct{ Workspace Membership }](t, rec).Workspace.WorkspaceID), "name": "M", "password": otherPassword}
	e.svc.SetSignInHostCheck(hostaddr.Refuse)

	password := func(value string) map[string]string {
		return map[string]string{"email": "member@example.com", "password": value}
	}
	begins := func(at atHost, path string, body any) {
		t.Helper()
		rec := at.do(http.MethodPost, path, body)
		expect(t, rec, http.StatusOK)
		if got := decode[map[string]any](t, rec); got["two_factor_required"] != true {
			t.Fatalf("%s: %v", path, got)
		}
	}
	state := func() string {
		return fmt.Sprint(e.count(`SELECT count(*) FROM sessions`), e.count(`SELECT count(*) FROM login_challenges`),
			e.count(`SELECT count(*) FROM memberships`), len(e.events(audit.PasswordResetUsed)))
	}

	before := state()
	elsewhere := e.client().at(secondName)
	wantOtherAddress(t, elsewhere.do(http.MethodPost, "/api/login", password(otherPassword)), http.StatusForbidden, secondName)
	wantOtherAddress(t, elsewhere.do(http.MethodPost, "/api/password-reset", reset), http.StatusForbidden, secondName)
	expect(t, atHost{member.client, secondName}.do(http.MethodPost, "/api/invites/accept", second), http.StatusConflict)
	if after := state(); after != before {
		t.Fatalf("a refused sign-in changed something: %s, %s before", after, before)
	}

	expect(t, member.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	expect(t, member.do(http.MethodPost, "/api/invites/accept", second), http.StatusOK)
	begins(e.client().at(ownName), "/api/login", password(otherPassword))
	begins(e.client().at(ownName), "/api/password-reset", reset)
	begins(e.client().at(ownName), "/api/login", password(reset["password"]))
	expect(t, member.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
}

func TestSingleSignOnMakesNoSessionUnderASecondName(t *testing.T) {
	refuse := func(_ *SSOProvider, o *Options) { o.SignInHostCheck = hostaddr.Refuse }
	s := newSSOEnv(t, refuse)
	s.svc.SetSignInHostCheck(hostaddr.Warn)
	s.setup()
	s.svc.SetSignInHostCheck(hostaddr.Refuse)
	before := s.count(`SELECT count(*) FROM sessions`)
	b := s.browser()
	s.wantFailure(s.signIn(b, "/", verified("owner@example.com")), apierr.CodeSignInAddress)
	if n := s.count(`SELECT count(*) FROM sessions`); n != before {
		t.Fatalf("%d sessions, %d before", n, before)
	}
	public, err := url.Parse(testPublicURL)
	if err != nil {
		t.Fatal(err)
	}
	inner := s.h
	s.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = public.Host
		inner.ServeHTTP(w, r)
	})
	s.wantLogin(b, s.signIn(b, "/", verified("owner@example.com")), "/", "owner@example.com")
}

func TestASessionCookieIsAcceptedOnlyUnderTheServersOwnNames(t *testing.T) {
	extra, ok := hostaddr.Parse("tasks.example.org:8443")
	if !ok {
		t.Fatal("the extra name doesn't parse")
	}
	_, owner, ws := ownHostEnv(t, hostaddr.Refuse, extra)
	for _, host := range []string{ownName, "TASKS.example.com.", ownName + ":443", "localhost:8080", "127.0.0.1:41234", "[::1]:8080", "tasks.example.org:8443"} {
		expect(t, owner.client.at(host).do(http.MethodGet, "/api/me", nil), http.StatusOK)
	}
	for host, seen := range map[string]string{secondName: secondName, "tasks.example.com:8080": "tasks.example.com:8080", "192.0.2.7:8080": "192.0.2.7:8080",
		"tasks.example.org": "tasks.example.org", "tasks.example.com.evil.example": "tasks.example.com.evil.example", "localhost.example.net": "localhost.example.net", "": "", "a b": ""} {
		at := owner.at(host)
		wantOtherAddress(t, at.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized, seen)
		wantOtherAddress(t, at.do(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", ws), nil), http.StatusUnauthorized, seen)
	}
}

func TestAForwardedHostChangesNothing(t *testing.T) {
	e, owner, _ := ownHostEnv(t, hostaddr.Refuse)
	for host, want := range map[string]int{secondName: http.StatusUnauthorized, ownName: http.StatusOK} {
		r := owner.req(http.MethodGet, "/api/me", nil)
		r.Host = host
		for _, name := range []string{"X-Forwarded-Host", "X-Original-Host"} {
			r.Header.Set(name, map[string]string{secondName: ownName, ownName: secondName}[host])
		}
		r.Header.Set("Forwarded", "host="+ownName)
		if rec := owner.send(r); rec.Code != want {
			t.Fatalf("%s: %d, want %d", host, rec.Code, want)
		}
	}
	if got := e.svc.OtherSignInHosts(); len(got) != 0 {
		t.Fatalf("listed %v", got)
	}
	r := e.client().req(http.MethodPost, "/api/login", map[string]string{"email": "owner@example.com", "password": ownerPassword})
	r.Host = secondName
	r.Header.Set("X-Forwarded-Host", ownName)
	wantOtherAddress(t, owner.send(r), http.StatusForbidden, secondName)
}

func TestAnUpgradedServerStillSignsPeopleInUnderASecondNameAndNamesIt(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	e, owner, _ := ownHostEnv(t, "")
	login := map[string]string{"email": "owner@example.com", "password": ownerPassword}
	other := e.client().at("Machine.Example.NET:443")
	expect(t, other.do(http.MethodPost, "/api/login", login), http.StatusOK)
	for range 3 {
		expect(t, other.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	}
	expect(t, owner.client.at("192.0.2.7:8080").do(http.MethodGet, "/api/me", nil), http.StatusOK)
	expect(t, owner.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	expect(t, e.client().at("stranger.example").do(http.MethodPost, "/api/login", map[string]string{"email": "owner@example.com", "password": otherPassword}), http.StatusUnauthorized)
	expect(t, e.client().at("stranger.example").do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
	if got := e.svc.OtherSignInHosts(); !slices.Equal(got, []string{secondName, "192.0.2.7:8080"}) {
		t.Fatalf("listed %q", got)
	}
	if n := strings.Count(logs.String(), "host="+secondName); n != 1 || strings.Contains(logs.String(), "stranger") || strings.Contains(logs.String(), "owner@") {
		t.Fatalf("%d lines name the host: %s", n, logs.String())
	}
	for i := range 3 * maxOtherHosts {
		expect(t, owner.client.at(fmt.Sprintf("h%d.example.net", i)).do(http.MethodGet, "/api/me", nil), http.StatusOK)
	}
	if got := e.svc.OtherSignInHosts(); len(got) != maxOtherHosts {
		t.Fatalf("%d names listed", len(got))
	}
}

func TestWithoutAPublicURLNothingIsRefusedOrListed(t *testing.T) {
	e := newEnv(t, Options{SignInHostCheck: hostaddr.Refuse})
	c := e.client().at(secondName)
	expect(t, c.do(http.MethodPost, "/api/setup", setupBody()), http.StatusCreated)
	expect(t, c.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	if got := e.svc.OtherSignInHosts(); len(got) != 0 {
		t.Fatalf("listed %v", got)
	}
}

func TestTheLoginPageIsToldTheRightAddressBeforeAPasswordIsTyped(t *testing.T) {
	e, _, _ := ownHostEnv(t, hostaddr.Refuse)
	at := func(host string) LoginMethods {
		return decode[LoginMethods](t, e.client().at(host).do(http.MethodGet, "/api/login/methods", nil))
	}
	if got := at(secondName); got.SignInAt == nil || *got.SignInAt != (SignInAddress{Address: ownURL, Host: secondName}) || got.DesktopSignIn {
		t.Fatalf("under the second name: %+v", got)
	}
	if own := at(ownName); own.SignInAt != nil || !own.DesktopSignIn {
		t.Fatalf("under its own name: %+v", own)
	}
	e.svc.SetSignInHostCheck(hostaddr.Warn)
	if warned := at(secondName); warned.SignInAt != nil || !warned.DesktopSignIn {
		t.Fatalf("while it only warns: %+v", warned)
	}
}

func TestAnAccessTokenWorksUnderAnyName(t *testing.T) {
	e, owner, ws := ownHostEnv(t, hostaddr.Refuse)
	rec := owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", ws), map[string]string{"name": "laptop"})
	expect(t, rec, http.StatusCreated)
	r := e.client().req(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", ws), nil)
	r.Host = secondName
	r.Header.Set("Authorization", "Bearer "+decode[struct{ Token string }](t, rec).Token)
	expect(t, e.client().send(r), http.StatusOK)
}

func TestTurningTheRefusalOnEndsAnOpenStreamUnderASecondName(t *testing.T) {
	e, owner, _ := ownHostEnv(t, hostaddr.Warn)
	watch := func(host string) (context.Context, context.CancelFunc) {
		r := owner.req(http.MethodGet, "/api/me", nil)
		r.Host = host
		return e.svc.WatchSession(r, 5*time.Millisecond)
	}
	own, stopOwn := watch(ownName)
	defer stopOwn()
	other, stopOther := watch(secondName)
	defer stopOther()
	if other.Err() != nil {
		t.Fatal("the stream ended while the check only warns")
	}
	e.svc.SetSignInHostCheck(hostaddr.Refuse)
	select {
	case <-other.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the stream under the second name stayed open")
	}
	if own.Err() != nil {
		t.Fatal("the stream under the server's own name ended")
	}
}

func TestSigningOutWorksUnderASecondName(t *testing.T) {
	e, owner, _ := ownHostEnv(t, hostaddr.Refuse)
	expect(t, owner.client.at(secondName).do(http.MethodPost, "/api/logout", nil), http.StatusNoContent)
	if n := e.count(`SELECT count(*) FROM sessions`); n != 0 {
		t.Fatalf("%d sessions left", n)
	}
}

func TestASessionWithNoKnownHostIsRefused(t *testing.T) {
	e, owner, _ := ownHostEnv(t, hostaddr.Refuse)
	id := e.count(`SELECT id FROM users`)
	err := e.svc.write(t.Context(), func(tx *sql.Tx) error {
		_, err := e.svc.insertSession(t.Context(), tx, int64(id))
		return err
	})
	if _, refused := refusedHost(err); !refused {
		t.Fatalf("err = %v", err)
	}
	expect(t, owner.do(http.MethodGet, "/api/me", nil), http.StatusOK)
}

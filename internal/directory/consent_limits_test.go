package directory_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/directory"
	"taskto.ai/taskto/internal/directory/testgoogle"
)

const (
	otherRefreshToken = "fake-refresh-token-0009"
	otherClientID     = "987654321098-otherclientotherclient.apps.googleusercontent.com"
)

func otherCredentials() directory.Credentials {
	c := credentials()
	c.RefreshToken = otherRefreshToken
	return c
}

func otherClientCredentials() directory.Credentials {
	c := credentials()
	c.RefreshToken = "fake-refresh-token-0010"
	c.ClientID = otherClientID
	return c
}

func (s *stack) adminOfAnotherWorkspace(name string) int64 {
	s.t.Helper()
	res, err := s.db.Exec(`INSERT INTO workspaces (name) VALUES (?)`, name)
	if err != nil {
		s.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, id, s.owner)
	return id
}

func (s *stack) anotherLogin() *http.Cookie {
	s.t.Helper()
	rec := s.do(nil, http.MethodPost, "/api/login", map[string]string{"email": "owner@example.test", "password": "fake-owner-password"})
	if rec.Code != http.StatusOK || len(rec.Result().Cookies()) == 0 {
		s.t.Fatalf("a login: %d %s", rec.Code, rec.Body)
	}
	return rec.Result().Cookies()[0]
}

func TestDisconnectingRevokesTheRefreshTokenAtGoogleButAFailedRevokeFailsNothing(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	id := s.connect()
	if err := s.dir.Disconnect(ctx, s.ws, s.owner, id); err != nil {
		t.Fatal(err)
	}
	if got := s.fake.RevokedTokens(); !slices.Equal(got, []string{testgoogle.RefreshToken}) {
		t.Fatalf("revoked: %v", got)
	}
	for _, r := range s.fake.Requests() {
		if r.Path == "/revoke" && len(r.Query) != 0 {
			t.Fatalf("the token went in the address: %v", r.Query)
		}
	}

	s.fake.FailRevoke(http.StatusServiceUnavailable)
	id = s.connect()
	if err := s.dir.Disconnect(ctx, s.ws, s.owner, id); err != nil {
		t.Fatalf("a failed revoke failed the disconnect: %v", err)
	}
	if s.status(s.ws).Connection != directory.StateNotSet || s.events("directory_disconnected", s.ws) != 2 {
		t.Fatal("the disconnect isn't done and audited")
	}
}

func TestReplacingAConnectionRevokesTheOldTokenOnlyWhenTheClientChanges(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	id := s.connect()
	if _, err := s.dir.Connect(ctx, s.ws, s.owner, credentials(), id); err != nil {
		t.Fatal(err)
	}
	if got := s.fake.RevokedTokens(); len(got) != 0 {
		t.Fatalf("a replacement with the same token revoked it: %v", got)
	}

	id = s.status(s.ws).ID
	if _, err := s.dir.Connect(ctx, s.ws, s.owner, otherCredentials(), id); err != nil {
		t.Fatal(err)
	}
	if got := s.fake.RevokedTokens(); len(got) != 0 {
		t.Fatalf("a new token of the same client ended the grant the new one lives on: %v", got)
	}

	id = s.status(s.ws).ID
	if _, err := s.dir.Connect(ctx, s.ws, s.owner, otherClientCredentials(), id); err != nil {
		t.Fatal(err)
	}
	if got := s.fake.RevokedTokens(); !slices.Equal(got, []string{otherRefreshToken}) {
		t.Fatalf("the token of the client that was replaced: %v", got)
	}
}

func TestAConnectThatFailsAfterGoogleGaveATokenRevokesItUnlessTheWorkspaceHoldsTheSameClient(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	c := s.begin(s.cookie, s.ws, "")
	if _, err := s.dir.Connect(ctx, s.ws, s.owner, otherClientCredentials(), ""); err != nil {
		t.Fatal(err)
	}
	rec := s.returnFromGoogle(http.MethodPost, s.cookie, c, testgoogle.AuthCode)
	if rec.Code != http.StatusConflict || code(t, rec) != string(apierr.CodeDirectoryChanged) {
		t.Fatalf("a stale connection: %d %s", rec.Code, rec.Body)
	}
	if got := s.fake.RevokedTokens(); !slices.Equal(got, []string{testgoogle.RefreshToken}) {
		t.Fatalf("the token of a failed connect: %v", got)
	}
	if s.status(s.ws).ID == "" || s.events("directory_connected", s.ws) != 1 {
		t.Fatal("the failed connect changed the connection")
	}

	for name, held := range map[string]directory.Credentials{"the same token": credentials(), "another token": otherCredentials()} {
		other := newStack(t)
		id := other.connectWith(held)
		c = other.begin(other.cookie, other.ws, id)
		if _, err := other.dir.Connect(ctx, other.ws, other.owner, held, id); err != nil {
			t.Fatal(err)
		}
		rec = other.returnFromGoogle(http.MethodPost, other.cookie, c, testgoogle.AuthCode)
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
		if got := other.fake.RevokedTokens(); len(got) != 0 {
			t.Fatalf("%s: a token on a grant the workspace still holds was revoked: %v", name, got)
		}
	}
}

func TestAPersonHasAtMostThreeAttemptsInProgress(t *testing.T) {
	s := newStack(t)
	workspaces := []int64{s.ws, s.adminOfAnotherWorkspace("Two"), s.adminOfAnotherWorkspace("Three"), s.adminOfAnotherWorkspace("Four")}
	sessions := []*http.Cookie{s.cookie, s.anotherLogin(), s.anotherLogin(), s.anotherLogin()}
	for i := range 3 {
		if rec := s.start(sessions[i], workspaces[i], ""); rec.Code != http.StatusOK {
			t.Fatalf("attempt %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	rec := s.start(sessions[3], workspaces[3], "")
	if rec.Code != http.StatusTooManyRequests || code(t, rec) != string(apierr.CodeDirectoryBusy) {
		t.Fatalf("a fourth attempt: %d %s", rec.Code, rec.Body)
	}
}

func TestStartingIsRateLimitedPerPerson(t *testing.T) {
	s := newStack(t)
	for i := range 10 {
		if rec := s.start(s.cookie, s.ws, ""); rec.Code != http.StatusOK {
			t.Fatalf("start %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	rec := s.start(s.cookie, s.ws, "")
	if rec.Code != http.StatusTooManyRequests || code(t, rec) != string(apierr.CodeDirectoryBusy) {
		t.Fatalf("an eleventh start: %d %s", rec.Code, rec.Body)
	}
	if stale := s.start(s.cookie, s.ws, "stale"); stale.Code != http.StatusConflict {
		t.Fatalf("a refused start spends nothing and is answered by its own reason first: %d", stale.Code)
	}
}

func TestACallbackFailureIsATranslatedPageThatClearsTheStateCookie(t *testing.T) {
	s := newStack(t)
	c := s.begin(s.cookie, s.ws, "")
	rec := s.returnFromGoogle(http.MethodPost, s.cookie, c, "a-code-google-refuses")
	body := rec.Body.String()
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") ||
		!strings.Contains(body, `data-code="directory_consent_refused"`) || !strings.Contains(body, "Google didn’t connect the workspace") ||
		strings.Contains(body, `{"error"`) || !strings.Contains(body, `<html lang="en">`) {
		t.Fatalf("an English failure: %d %s", rec.Code, body)
	}
	cleared := false
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == "taskto_directory" && ck.MaxAge < 0 && ck.Value == "" && ck.Path == callback && ck.HttpOnly && ck.Secure {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("the state cookie wasn't cleared: %v", rec.Result().Cookies())
	}

	c = s.begin(s.cookie, s.ws, "")
	pt := s.returnFromGoogle(http.MethodPost, s.cookie, c, "a-code-google-refuses", func(r *http.Request) {
		r.Header.Set("Accept-Language", "pt-BR,pt;q=0.9")
	})
	if !strings.Contains(pt.Body.String(), `<html lang="pt-BR">`) || !strings.Contains(pt.Body.String(), "O Google não conectou o espaço de trabalho") ||
		!strings.Contains(pt.Body.String(), "O diretório não foi conectado") {
		t.Fatalf("a Portuguese failure: %d %s", pt.Code, pt.Body)
	}

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"no login":  s.returnFromGoogle(http.MethodPost, nil, c, testgoogle.AuthCode),
		"wrong sts": s.returnFromGoogle(http.MethodGet, s.cookie, consent{state: "x"}, testgoogle.AuthCode),
	} {
		cleared := false
		for _, ck := range rec.Result().Cookies() {
			cleared = cleared || (ck.Name == "taskto_directory" && ck.MaxAge < 0)
		}
		if !cleared {
			t.Errorf("%s: the state cookie wasn't cleared", name)
		}
	}
}

func TestACompletedConsentClearsTheStateCookieAndAnExpiredOneIsAPage(t *testing.T) {
	s := newStack(t)
	c := s.begin(s.cookie, s.ws, "")
	done := s.returnFromGoogle(http.MethodPost, s.cookie, c, testgoogle.AuthCode)
	if done.Code != http.StatusOK || !strings.Contains(done.Body.String(), fmt.Sprintf("/w/%d/admin/members", s.ws)) {
		t.Fatalf("%d %s", done.Code, done.Body)
	}
	cleared := false
	for _, ck := range done.Result().Cookies() {
		cleared = cleared || (ck.Name == "taskto_directory" && ck.MaxAge < 0 && ck.Value == "")
	}
	if !cleared {
		t.Fatal("a finished attempt left its state cookie")
	}

	again := s.returnFromGoogle(http.MethodPost, s.cookie, c, testgoogle.AuthCode)
	if again.Code != http.StatusBadRequest || code(t, again) != string(apierr.CodeDirectoryConsentState) || !strings.Contains(again.Body.String(), "<html") {
		t.Fatalf("a replay: %d %s", again.Code, again.Body)
	}
}

func TestACrossSiteRefusalLeavesTheStateCookieAlone(t *testing.T) {
	s := newStack(t)
	c := s.begin(s.cookie, s.ws, "")
	rec := s.returnFromGoogle(http.MethodPost, s.cookie, c, testgoogle.AuthCode, func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Site", "cross-site")
	})
	if rec.Code != http.StatusForbidden || code(t, rec) != string(apierr.CodeCrossOrigin) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == "taskto_directory" {
			t.Fatalf("a cross-site request touched the state cookie: %+v", ck)
		}
	}
	if done := s.returnFromGoogle(http.MethodPost, s.cookie, c, testgoogle.AuthCode); done.Code != http.StatusOK {
		t.Fatalf("the admin's own attempt was lost: %d %s", done.Code, done.Body)
	}
}

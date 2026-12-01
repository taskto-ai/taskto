package integrations

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/egress"
)

const (
	googleTestClientID = "1234567890-abc123.apps.googleusercontent.com"
	fakeDriveAccess    = "fake-drive-access"
	fakeDriveRefresh   = "fake-drive-refresh"
)

func TestGoogleDriveOAuthRequiresHTTPS(t *testing.T) {
	e := newEnv(t, "http://localhost:8080")
	owner, workspace := e.setup()
	rec := owner.do(http.MethodPost, wsPath(workspace, "integrations/1/connect"), nil)
	expectCode(t, rec, http.StatusConflict, "integration_oauth_needs_public_url")
	if got := rec.Result().Cookies(); len(got) != 0 {
		t.Fatal("plain HTTP issued a callback cookie")
	}
}

func TestGoogleDriveOAuthBindsConsentAndKeepsTokensPrivate(t *testing.T) {
	var challenge string
	granted := driveScope + " openid https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/drive"
	policy := egress.MustParse("127.0.0.1")
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if got := base64.RawURLEncoding.EncodeToString(sum[:]); got != challenge ||
				r.Form.Get("code") != "one-time-code" || r.Form.Get("client_id") != googleTestClientID ||
				r.Form.Get("redirect_uri") != "https://work.example/oauth/callback" || r.Form.Get("client_secret") != oauthClientSecret {
				t.Error("unexpected token request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"access_token": fakeDriveAccess, "refresh_token": fakeDriveRefresh,
				"token_type": "Bearer", "expires_in": 3600, "scope": granted,
			})
		case "/oauth2/v3/userinfo":
			if r.Header.Get("Authorization") != "Bearer "+fakeDriveAccess {
				t.Error("missing provider access token")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"sub": "drive-subject", "email": "drive@example.com", "email_verified": true, "hd": "example.com",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer host.Close()
	e := newEnvWith(t, Options{
		PublicURL: "https://work.example", Egress: &policy,
		ClientOptions: []ClientOption{WithTestEndpoint(strings.TrimPrefix(host.URL, "http://"))},
	})
	owner, workspace := e.setup()
	stranger := e.invite(owner, workspace, "other@example.com", "member")
	integration, route := setupDriveOAuth(t, e, owner, workspace)
	start, stateCookie := beginDriveOAuth(t, owner, route)
	q := start.Query()
	if start.Host != "accounts.google.com" || start.Path != "/o/oauth2/v2/auth" ||
		q.Get("scope") != driveScope+" openid email" || q.Get("code_challenge_method") != "S256" ||
		q.Has("include_granted_scopes") || q.Get("hd") != "example.com" || q.Get("prompt") != "consent" || q.Get("access_type") != "offline" {
		t.Fatal("unexpected authorization options")
	}
	challenge = q.Get("code_challenge")
	otherLogin := &client{e: e}
	expect(t, otherLogin.do(http.MethodPost, "/api/login", map[string]string{"email": "owner@example.com", "password": password}), http.StatusOK)
	expectCode(t, stranger.do(http.MethodPost, route, nil), http.StatusNotFound, "integration_not_found")
	expectCode(t, finishDriveOAuth(e, otherLogin.cookie, stateCookie, q.Get("state")), http.StatusBadRequest, "integration_oauth_state")
	expectCode(t, finishDriveOAuth(e, stranger.cookie, stateCookie, q.Get("state")), http.StatusBadRequest, "integration_oauth_state")
	expectCode(t, finishDriveOAuth(e, owner.cookie, stateCookie, "incorrect"), http.StatusBadRequest, "integration_oauth_state")
	expect(t, driveCallback(e, http.MethodHead, "", owner.cookie, stateCookie, q.Get("state")), http.StatusMethodNotAllowed)
	consent := driveCallback(e, http.MethodGet, "cross-site", owner.cookie, stateCookie, q.Get("state"))
	expect(t, consent, http.StatusOK)
	if !strings.Contains(consent.Body.String(), "Finish connecting") || consent.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("expected a non-cacheable browser confirmation")
	}
	expectCode(t, driveCallback(e, http.MethodPost, "cross-site", owner.cookie, stateCookie, q.Get("state")), http.StatusForbidden, "cross_origin")
	if n := e.count("SELECT count(*) FROM integration_connections"); n != 0 {
		t.Fatal("a GET, HEAD or cross-origin POST saved a connection")
	}
	expectCode(t, finishDriveOAuth(e, owner.cookie, stateCookie, q.Get("state")), http.StatusBadGateway, "integration_oauth_refused")
	if n := e.count("SELECT count(*) FROM integration_connections"); n != 0 {
		t.Fatal("an over-scoped grant saved a connection")
	}
	if n := e.count("SELECT count(*) FROM audit_events WHERE action = ?", audit.IntegrationConnectionCreated); n != 0 {
		t.Fatal("a refused grant recorded a connection audit event")
	}

	start, stateCookie = beginDriveOAuth(t, owner, route)
	q = start.Query()
	challenge = q.Get("code_challenge")
	granted = driveScope + " openid https://www.googleapis.com/auth/userinfo.email"
	rec := finishDriveOAuth(e, owner.cookie, stateCookie, q.Get("state"))
	expect(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), "Google Drive connected") ||
		!strings.Contains(rec.Body.String(), fmt.Sprintf(`href="/w/%d/home"`, workspace)) ||
		strings.Contains(rec.Body.String(), "one-time-code") || len(rec.Result().Cookies()) != 0 {
		t.Fatal("confirmation must show success without returning the code or clearing a newer state cookie")
	}
	expectCode(t, finishDriveOAuth(e, owner.cookie, stateCookie, q.Get("state")), http.StatusBadRequest, "integration_oauth_state")
	statusRoute := wsPath(workspace, fmt.Sprintf("integrations/%d/connection", integration))
	status := owner.do(http.MethodGet, statusRoute, nil)
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"state":"connected"`) || strings.Contains(status.Body.String(), fakeDriveAccess) {
		t.Fatalf("owner status: %d %s", status.Code, status.Body.String())
	}
	otherStatus := stranger.do(http.MethodGet, statusRoute, nil)
	if otherStatus.Code == http.StatusOK && !strings.Contains(otherStatus.Body.String(), `"state":"disconnected"`) {
		t.Fatalf("other member status: %s", otherStatus.Body.String())
	}
	if _, err := e.db.Exec("UPDATE integration_connections SET state = 'refresh_failed' WHERE integration_id = ? AND user_id = ?", integration, owner.id); err != nil {
		t.Fatal(err)
	}
	status = owner.do(http.MethodGet, statusRoute, nil)
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"state":"reconnect"`) {
		t.Fatalf("expired status: %s", status.Body.String())
	}
	if _, err := e.db.Exec("UPDATE integration_connections SET state = 'active' WHERE integration_id = ? AND user_id = ?", integration, owner.id); err != nil {
		t.Fatal(err)
	}
	if n := e.count("SELECT count(*) FROM integration_connections WHERE integration_id = ? AND user_id = ?", integration, owner.id); n != 1 {
		t.Fatalf("saved connections = %d", n)
	}
	tokenSource, err := e.svc.TokenFor(context.Background(), workspace, integration, owner.id)
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokenSource.Token()
	if err != nil || token.AccessToken != fakeDriveAccess {
		t.Fatalf("owner token unavailable: %v", err)
	}
	if _, err := e.svc.TokenFor(context.Background(), workspace, integration, stranger.id); !errors.Is(err, errConnectionNotFound) {
		t.Fatalf("other user obtained a connection: %v", err)
	}
	var scopes string
	if err := e.db.QueryRow("SELECT scopes FROM integration_connections WHERE integration_id = ?", integration).Scan(&scopes); err != nil ||
		scopes != `["`+driveScope+`","openid","email"]` {
		t.Fatalf("saved scopes: %q, %v", scopes, err)
	}
	query := audit.Query{Action: audit.IntegrationConnectionCreated}
	audits, err := audit.ListWorkspace(context.Background(), e.db, workspace, query)
	if err != nil || len(audits.Events) != 1 {
		t.Fatalf("connection audit event missing: %v, %v", audits.Events, err)
	}
	event := audits.Events[0]
	if event.ActorID == nil || *event.ActorID != owner.id || event.WorkspaceID == nil || *event.WorkspaceID != workspace ||
		event.TargetType != audit.TargetIntegration || event.TargetID == nil || *event.TargetID != integration ||
		event.Details["provider"] != "google_drive" || event.Details["integration_id"] != float64(integration) {
		t.Fatalf("connection audit event = %+v", event)
	}
	_, otherWorkspace := e.otherWorkspace(owner)
	otherAudits, err := audit.ListWorkspace(context.Background(), e.db, otherWorkspace, query)
	if err != nil || len(otherAudits.Events) != 0 {
		t.Fatalf("connection visible in another workspace: %v, %v", otherAudits.Events, err)
	}
	audittest.NoSecrets(t, e.db, map[string]string{
		"connection state": q.Get("state"), "code": "one-time-code", "access token": fakeDriveAccess,
		"refresh token": fakeDriveRefresh, "client secret": oauthClientSecret, "account label": "drive@example.com",
	})
}

func TestGoogleDriveOAuthRefusesChangedClientDuringExchange(t *testing.T) {
	policy := egress.MustParse("127.0.0.1")
	var changeClient func()
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			writeJSON(w, http.StatusOK, map[string]string{"access_token": "fake-access-token", "refresh_token": "fake-refresh-token", "token_type": "Bearer"})
			return
		}
		if r.URL.Path == "/oauth2/v3/userinfo" {
			changeClient()
			writeJSON(w, http.StatusOK, map[string]any{"sub": "stable-id", "email": "test@example.com", "email_verified": true, "hd": "example.com"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer host.Close()
	e := newEnvWith(t, Options{
		PublicURL: "https://work.example", Egress: &policy,
		ClientOptions: []ClientOption{WithTestEndpoint(strings.TrimPrefix(host.URL, "http://"))},
	})
	owner, workspace := e.setup()
	id, route := setupDriveOAuth(t, e, owner, workspace)
	changeClient = func() {
		rec := owner.do(http.MethodPatch, strings.TrimSuffix(route, "/connect"), map[string]any{
			"secrets": map[string]string{SecretClientSecret: oauthOtherSecret},
		})
		if rec.Code != http.StatusOK {
			t.Errorf("change client = %d", rec.Code)
		}
	}
	start, stateCookie := beginDriveOAuth(t, owner, route)
	expectCode(t, finishDriveOAuth(e, owner.cookie, stateCookie, start.Query().Get("state")), http.StatusBadRequest, "integration_oauth_state")
	if n := e.count("SELECT count(*) FROM integration_connections WHERE integration_id = ?", id); n != 0 {
		t.Fatalf("connections after client changed = %d", n)
	}
}

func TestGoogleDriveOAuthSerializesExchangesAcrossSessions(t *testing.T) {
	var startAnother func() *httptest.ResponseRecorder
	policy := egress.MustParse("127.0.0.1")
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			rec := startAnother()
			if rec.Code != http.StatusTooManyRequests || len(rec.Result().Cookies()) != 0 {
				t.Errorf("overlapping start returned %d, want 429 with no callback cookie", rec.Code)
			}
			writeJSON(w, http.StatusOK, map[string]string{"access_token": fakeDriveAccess, "refresh_token": fakeDriveRefresh})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"sub": "stable-id", "email": "test@example.com", "email_verified": true, "hd": "example.com",
		})
	}))
	defer host.Close()
	e := newEnvWith(t, Options{
		PublicURL: "https://work.example", Egress: &policy,
		ClientOptions: []ClientOption{WithTestEndpoint(strings.TrimPrefix(host.URL, "http://"))},
	})
	owner, workspace := e.setup()
	_, route := setupDriveOAuth(t, e, owner, workspace)
	other := &client{e: e}
	expect(t, other.do(http.MethodPost, "/api/login", map[string]string{"email": "owner@example.com", "password": password}), http.StatusOK)
	oldStart, oldCookie := beginDriveOAuth(t, other, route)
	start, stateCookie := beginDriveOAuth(t, owner, route)
	expectCode(t, finishDriveOAuth(e, other.cookie, oldCookie, oldStart.Query().Get("state")), http.StatusBadRequest, "integration_oauth_state")
	startAnother = func() *httptest.ResponseRecorder { return other.do(http.MethodPost, route, nil) }
	expect(t, finishDriveOAuth(e, owner.cookie, stateCookie, start.Query().Get("state")), http.StatusOK)
	beginDriveOAuth(t, other, route)
}

func setupDriveOAuth(t *testing.T, e *env, owner *client, ws int64) (int64, string) {
	t.Helper()
	body := oauthBody("drive")
	body["provider"] = "google_drive"
	body["settings"] = map[string]string{SettingClientID: googleTestClientID, "hosted_domain": "example.com"}
	rec := owner.do(http.MethodPost, wsPath(ws, "integrations"), body)
	expect(t, rec, http.StatusCreated)
	in := decode[Integration](t, rec)
	base := wsPath(ws, "integrations/"+strconv.FormatInt(in.ID, 10))
	expectCode(t, owner.do(http.MethodPost, base+"/connect", nil), http.StatusNotFound, "integration_not_found")
	var private int64
	if err := e.db.QueryRow("SELECT id FROM spaces WHERE workspace_id = ? AND kind = 'private' AND owner_id = ?", ws, owner.id).Scan(&private); err != nil {
		t.Fatal(err)
	}
	expect(t, owner.do(http.MethodPut, base+"/spaces", map[string]any{"spaces": []int64{private}}), http.StatusOK)
	return in.ID, base + "/connect"
}

func beginDriveOAuth(t *testing.T, owner *client, route string) (*url.URL, *http.Cookie) {
	t.Helper()
	login := owner.cookie
	rec := owner.do(http.MethodPost, route, nil)
	owner.cookie = login
	expect(t, rec, http.StatusOK)
	start, err := url.Parse(decode[ConnectStart](t, rec).URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == oauthCookieName {
			if !cookie.HttpOnly || !cookie.Secure || cookie.Path != oauthCallbackPath || cookie.SameSite != http.SameSiteLaxMode ||
				cookie.Value != start.Query().Get("state") {
				t.Fatal("OAuth state cookie is not bound to the callback")
			}
			return start, cookie
		}
	}
	t.Fatal("no OAuth state cookie")
	return nil, nil
}

func finishDriveOAuth(e *env, login, stateCookie *http.Cookie, state string) *httptest.ResponseRecorder {
	return driveCallback(e, http.MethodPost, "same-origin", login, stateCookie, state)
}

func driveCallback(e *env, method, fetchSite string, login, stateCookie *http.Cookie, state string) *httptest.ResponseRecorder {
	q := url.Values{"state": {state}, "code": {"one-time-code"}}
	var r *http.Request
	if method == http.MethodPost {
		r = httptest.NewRequest(method, oauthCallbackPath, strings.NewReader(q.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, oauthCallbackPath+"?"+q.Encode(), nil)
	}
	r.Header.Set("Sec-Fetch-Site", fetchSite)
	r.AddCookie(login)
	r.AddCookie(stateCookie)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	return rec
}

func TestGoogleDriveOAuthAcceptsReadAccessInArchivedSpace(t *testing.T) {
	e := newEnv(t, "https://work.example")
	owner, workspace := e.setup()
	member := e.invite(owner, workspace, "viewer@example.com", "member")
	_, route := setupDriveOAuth(t, e, owner, workspace)
	space := e.sharedSpace(owner, workspace, "Shared")
	spaceRoute := wsPath(workspace, fmt.Sprintf("spaces/%d", space))
	expect(t, owner.do(http.MethodPost, spaceRoute+"/members", map[string]any{"user_id": member.id, "role": "viewer"}), http.StatusNoContent)
	expect(t, owner.do(http.MethodPut, strings.TrimSuffix(route, "/connect")+"/spaces", map[string]any{"spaces": []int64{space}}), http.StatusOK)
	expect(t, owner.do(http.MethodPatch, spaceRoute, map[string]bool{"archived": true}), http.StatusOK)
	beginDriveOAuth(t, member, route)
}

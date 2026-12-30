package integrations

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/egress"
)

func TestGoogleReadOnlyAccountsStaySeparate(t *testing.T) {
	var grant atomic.Value
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			reply := map[string]any{"access_token": fakeDriveAccess, "refresh_token": fakeDriveRefresh, "token_type": "Bearer", "expires_in": 1}
			if scope := grant.Load().(string); scope != "" {
				reply["scope"] = scope
			}
			writeJSON(w, 200, reply)
		case "/oauth2/v3/userinfo":
			writeJSON(w, 200, map[string]any{"sub": "subject", "email": "reader@example.com", "email_verified": true})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer host.Close()
	policy := egress.MustParse("127.0.0.1")
	e := newEnvWith(t, Options{PublicURL: "https://work.example", Egress: &policy, ClientOptions: []ClientOption{WithTestEndpoint(strings.TrimPrefix(host.URL, "http://"))}})
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com", "member")
	private := e.privateSpace(owner, ws)
	ids := map[googleConsent]int64{}
	base := func(p googleConsent) string { return wsPath(ws, fmt.Sprintf("integrations/%d", ids[p])) }
	for _, p := range []googleConsent{"", gmail, calendar} {
		body := oauthBody("service" + string(p))
		body["provider"] = p.ID()
		body["settings"] = map[string]string{SettingClientID: googleTestClientID}
		in := e.create(owner, ws, body)
		ids[p] = in.ID
		route := base(p)
		expect(t, owner.do("PUT", route+"/spaces", map[string]any{"spaces": []int64{private}}), 200)
		if p != "" {
			if !in.Disabled || filesProvider(p.ID()) != nil {
				t.Fatal("new account enabled or exposed as files")
			}
			expect(t, owner.do("POST", route+"/connect", nil), 404)
			expect(t, owner.do("PATCH", route, map[string]any{"disabled": false}), 200)
		}
		exact := p.readScope() + " openid email"
		for _, scope := range []string{p.readScope() + " openid", exact + " profile", exact} {
			grant.Store(scope)
			start, cookie := beginDriveOAuth(t, owner, route+"/connect")
			if start.Query().Get("scope") != exact || start.Query().Has("include_granted_scopes") {
				t.Fatal("unexpected consent request")
			}
			result := finishDriveOAuth(e, owner.cookie, cookie, start.Query().Get("state"))
			if scope != exact {
				expectCode(t, result, 502, "integration_oauth_refused")
			} else {
				expect(t, result, 200)
			}
		}
		status := owner.do("GET", route+"/connection", nil)
		expect(t, status, 200)
		if got := decode[ConnectionStatus](t, status); got.State != "connected" || got.ManagedAvailable {
			t.Fatal(got)
		}
		expect(t, other.do("GET", route+"/connection", nil), 404)
		expect(t, other.do("DELETE", route+"/connection", nil), 404)
		if _, err := e.svc.TokenFor(t.Context(), ws, in.ID, other.id); !errors.Is(err, errConnectionNotFound) {
			t.Fatal(err)
		}
	}
	if e.count("SELECT count(*) FROM integration_connections") != 3 || e.count("SELECT count(*) FROM audit_events WHERE action=?", audit.IntegrationConnectionCreated) != 3 || e.count("SELECT count(*) FROM audit_events WHERE action=?", audit.IntegrationConnectionRemoved) != 0 {
		t.Fatal("unexpected connections or audit")
	}
	grant.Store("")
	src, err := e.svc.TokenFor(t.Context(), ws, ids[gmail], owner.id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Token(); err != nil {
		t.Fatal(err)
	}
	grant.Store(driveScope + " openid email")
	if _, err := src.Token(); !errors.Is(err, errConnectionExpired) {
		t.Fatalf("different scope at refresh: %v", err)
	}
	expect(t, owner.do("DELETE", base(gmail)+"/connection", nil), 204)
	if e.count("SELECT count(*) FROM integration_connections") != 2 || e.count("SELECT count(*) FROM integration_connection_tokens") != 2 || e.count("SELECT count(*) FROM audit_events WHERE action=?", audit.IntegrationConnectionRemoved) != 1 {
		t.Fatal("disconnect affected another account or missing audit")
	}
	for _, p := range []googleConsent{"", calendar} {
		src, err := e.svc.TokenFor(t.Context(), ws, ids[p], owner.id)
		if err != nil {
			t.Fatal(err)
		}
		grant.Store(p.readScope() + " openid email")
		if _, err := src.Token(); err != nil {
			t.Fatal(err)
		}
		expect(t, owner.do("PATCH", base(p), map[string]any{"disabled": true}), 200)
		if _, err := src.Token(); !errors.Is(err, errConnectionNotFound) {
			t.Fatal("disabled account still live")
		}
	}
}

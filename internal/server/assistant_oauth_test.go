package server

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/serverkey"
)

func TestAssistantOAuthConsentAndExchange(t *testing.T) {
	const issuer = "https://workspace.example"
	const callback = "https://Assistant.Example:443/oauth/return"
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newStackWith(t, func(o *Options) { o.Auth.Key = key; o.Auth.PublicURL = issuer })
	if h := get(s.h, "/mcp").Header().Get("WWW-Authenticate"); !strings.Contains(h, issuer+"/.well-known/oauth-protected-resource/mcp") {
		t.Fatal(h)
	}
	if got := decode(get(s.h, "/.well-known/oauth-protected-resource/mcp")); got["resource"] != issuer+"/mcp" {
		t.Fatal(got)
	}
	if got := decode(get(s.h, "/.well-known/oauth-authorization-server")); got["issuer"] != issuer {
		t.Fatal(got)
	}
	if got := get(s.h, "/oauth/authorize"); got.Header().Get("Referrer-Policy") != "no-referrer" || got.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("missing consent page protection")
	}
	register := func(uri string) *httptest.ResponseRecorder {
		return s.request("POST", "/oauth/register", map[string]any{"client_name": "Studio", "redirect_uris": []string{uri}, "token_endpoint_auth_method": "none"})
	}
	for _, bad := range []string{"http://other.example/", "https://assistant.example:65536/cb", "https://host.example@evil.example/", "https://evil.example/#fragment", "javascript:alert(0)", "https://user.example\\@evil.example/"} {
		if got := register(bad); got.Code != 400 {
			t.Fatal("invalid redirect accepted")
		}
	}
	client := decode(register(callback))["client_id"].(string)
	verifier := strings.Repeat("a", 50)
	sum := sha256.Sum256([]byte(verifier))
	resource := issuer + "/mcp"
	query := url.Values{"client_id": {client}, "redirect_uri": {callback}, "resource": {resource}, "response_type": {"code"}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "state": {"round trip"}}
	base := fmt.Sprintf("/api/workspaces/%d", s.one)
	path := base + "/assistant-consent"
	body := map[string]any{"query": query.Encode(), "allow": true, "read_conversations": true, "assistant": map[string]any{"open": "ask", "host": "spoof.example", "skills": true}}
	if code, preview := s.browser(s.alice.cookie, "POST", "/api/me/assistant-consent", body); code != 200 || preview["host"] != "assistant.example" || preview["name"] != "Studio" || preview["redirect"] != nil {
		t.Fatal(code, preview)
	}
	for field, bad := range map[string]string{"redirect_uri": "https://other.example", "resource": issuer + "/other", "client_id": client + "x", "code_challenge_method": "plain", "code_challenge": "invalid"} {
		saved := query.Get(field)
		query.Set(field, bad)
		body["query"] = query.Encode()
		if code, _ := s.browser(s.alice.cookie, "POST", path, body); code != 400 {
			t.Fatalf("%s = %d", field, code)
		}
		query.Set(field, saved)
	}
	body["query"] = query.Encode()
	grant := body["assistant"].(map[string]any)
	body["assistant"] = map[string]any{"open": "ask", "turn_files": true}
	if code, _ := s.browser(s.alice.cookie, "POST", path, body); code != 400 {
		t.Fatalf("turn_files without files = %d", code)
	}
	body["assistant"] = grant
	for _, cli := range []string{"ask", "automatic"} {
		grant["cli"] = cli
		for _, at := range []string{path, "/api/me/assistant-consent"} {
			if code, out := s.browser(s.alice.cookie, "POST", at, body); at == path && code != 400 || out["redirect"] != nil {
				t.Fatalf("%s offered coding CLIs %s: %d %v", at, cli, code, out)
			}
		}
	}
	grant["cli"] = "off"
	grant["cli_accounts"] = true
	if code, _ := s.browser(s.alice.cookie, "POST", path, body); code != 400 {
		t.Fatalf("the consent took proposed accounts: %d", code)
	}
	delete(grant, "cli_accounts")
	decision := func(allow bool) url.Values {
		body["allow"] = allow
		code, out := s.browser(s.alice.cookie, "POST", path, body)
		if code != 200 {
			t.Fatalf("consent failed %d %v", code, out)
		}
		dest, err := url.Parse(out["redirect"].(string))
		if err != nil || dest.Host != "Assistant.Example:443" || out["host"] != "assistant.example" || dest.Query().Get("state") != "round trip" || dest.Query().Get("iss") != issuer {
			t.Fatal("bad callback")
		}
		return dest.Query()
	}
	offered := body["assistant"]
	body["assistant"] = map[string]any{"open": "ask", "load": true}
	if code, refusal := s.browser(s.alice.cookie, "POST", path, body); code != 400 || refusal["code"] != "bad_request" || s.scalar("SELECT count(*) FROM access_tokens") != 0 {
		t.Fatalf("an operator gave the load on the consent page: %d %v", code, refusal)
	}
	body["assistant"] = offered
	if got := decision(false); got.Get("error") != "access_denied" || got.Has("code") || s.scalar("SELECT count(*) FROM access_tokens") != 0 {
		t.Fatal("grant on decline")
	}
	approval := decision(true)
	form := url.Values{"client_id": {client}, "code": {approval.Get("code")}, "code_verifier": {verifier}, "redirect_uri": {callback}, "resource": {resource}, "grant_type": {"authorization_code"}}
	exchange := func(want int) map[string]any {
		r := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, r)
		if rec.Code != want || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("exchange status = %d", rec.Code)
		}
		return decode(rec)
	}
	for field, bad := range map[string]string{"redirect_uri": "https://other.example", "resource": issuer + "/other", "client_id": "x", "code_verifier": strings.Repeat("b", 50)} {
		saved := form.Get(field)
		form.Set(field, bad)
		exchange(400)
		form.Set(field, saved)
	}
	raw := exchange(200)["access_token"].(string)
	exchange(400)
	checkAssistantTools(t, s.assistantSession(raw), map[string]bool{"open_conversation": true, "read_conversation": true, "write_doc": false, "read_doc": false, "list_routines": false, "list_skills": true, "read_skill": true})
	if code, _ := s.api(raw, "POST", path, body); code != 403 {
		t.Fatal(code)
	}
	if s.scalar("SELECT count(*) FROM access_tokens WHERE json_type(assistant,'$.cli') IS NOT NULL") != 0 {
		t.Fatal("consent stored a coding CLI switch")
	}
	if s.scalar("SELECT count(*) FROM access_tokens WHERE json_extract(assistant,'$.host')='assistant.example'") != 1 {
		t.Fatal("destination not bound")
	}
	form.Set("code", decision(true).Get("code"))
	s.exec("DELETE FROM access_tokens")
	exchange(400)
}

func TestAssistantOAuthApprovalKeepsTheCallbackPort(t *testing.T) {
	const issuer = "https://workspace.example"
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newStackWith(t, func(o *Options) { o.Auth.Key = key; o.Auth.PublicURL = issuer })
	for _, tc := range []struct{ callback, want string }{
		{"http://127.0.0.1:49152/callback", "127.0.0.1:49152"},
		{"https://assistant.example:8443/return", "assistant.example:8443"},
		{"https://assistant.example/return", "assistant.example"},
	} {
		reg := s.request("POST", "/oauth/register", map[string]any{"client_name": "Studio", "redirect_uris": []string{tc.callback}, "token_endpoint_auth_method": "none"})
		client := decode(reg)["client_id"].(string)
		sum := sha256.Sum256([]byte(strings.Repeat("a", 50)))
		query := url.Values{"client_id": {client}, "redirect_uri": {tc.callback}, "resource": {issuer + "/mcp"}, "response_type": {"code"}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}}
		body := map[string]any{"query": query.Encode(), "allow": true, "assistant": map[string]any{"open": "ask"}}
		code, preview := s.browser(s.alice.cookie, "POST", "/api/me/assistant-consent", body)
		if code != 200 || preview["host"] != tc.want {
			t.Fatalf("%s previews %d %v, want %s", tc.callback, code, preview, tc.want)
		}
		before := s.scalar("SELECT count(*) FROM access_tokens")
		if code, out := s.browser(s.alice.cookie, "POST", fmt.Sprintf("/api/workspaces/%d/assistant-consent", s.one), body); code != 200 {
			t.Fatalf("%s approval %d %v", tc.callback, code, out)
		}
		if s.scalar("SELECT count(*) FROM access_tokens WHERE json_extract(assistant,'$.host')=?", tc.want) != 1 || s.scalar("SELECT count(*) FROM access_tokens") != before+1 {
			t.Fatalf("%s: the stored grant is not bound to %s", tc.callback, tc.want)
		}
		s.exec("DELETE FROM access_tokens")
	}
}

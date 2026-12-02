package integrations

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/oauth2"

	"taskto.ai/taskto/internal/egress"
)

func TestMicrosoftOAuthSettingsAndEndpoints(t *testing.T) {
	p := microsoftOAuth{}
	for _, tenant := range []string{"", "common", "organizations", "01234567-89ab-cdef-0123-456789abcdef"} {
		s := map[string]string{SettingClientID: "01234567-89ab-cdef-0123-456789abcdef", microsoftDownloadHostsSetting: "download.example.test"}
		if tenant != "" {
			s[microsoftTenant] = tenant
		}
		if err := checkSettings(p, s); err != nil || !oauthEndpointsOwned(p, s) {
			t.Fatalf("%q: %v", tenant, err)
		}
		expected := tenant
		if expected == "" {
			expected = "organizations"
		}
		if p.AuthURL(s) != "https://login.microsoftonline.com/"+expected+"/oauth2/v2.0/authorize" || p.TokenURL(s) != "https://login.microsoftonline.com/"+expected+"/oauth2/v2.0/token" {
			t.Fatal(s)
		}
	}
	for _, tenant := range []string{"consumers", "../common", "evil.example", "00000000-0000-0000-0000-00000000000z"} {
		s := map[string]string{SettingClientID: "01234567-89ab-cdef-0123-456789abcdef", microsoftTenant: tenant, microsoftDownloadHostsSetting: "download.example.test"}
		if checkSettings(p, s) == nil || oauthEndpointsOwned(p, s) {
			t.Fatalf("accepted %q", tenant)
		}
	}
	old := map[string]string{SettingClientID: "01234567-89ab-cdef-0123-456789abcdef"}
	changed := map[string]string{SettingClientID: old[SettingClientID], microsoftTenant: "common"}
	if !clientChanged(p, old, changed, nil) {
		t.Fatal("changing OAuth endpoints retained existing connections")
	}

	if checkSettings(p, map[string]string{SettingClientID: "bad", microsoftDownloadHostsSetting: "download.example.test"}) == nil {
		t.Fatal("accepted client ID")
	}
}
func TestMicrosoftOAuthScopes(t *testing.T) {
	p := microsoftOAuth{}
	for _, tc := range []struct {
		scope string
		valid bool
	}{
		{"openid email offline_access User.Read Files.Read.All Sites.Read.All", true},
		{"https://graph.microsoft.com/User.Read https://graph.microsoft.com/Files.Read.All https://graph.microsoft.com/Sites.Read.All", true},
		{"Files.Read.All Sites.Read.All", false}, {"User.Read Files.Read.All Sites.Read.All Mail.Read", false},
	} {
		_, err := p.grantedScopes((&oauth2.Token{}).WithExtra(map[string]any{"scope": tc.scope}))
		if (err == nil) != tc.valid {
			t.Fatalf("%q: %v", tc.scope, err)
		}
	}
}
func TestMicrosoftOAuthIdentity(t *testing.T) {
	body := `{"id":"person-one","mail":"one@example.com"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1.0/me" || r.URL.Query().Get("$select") != "id,mail,userPrincipalName" || r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("unexpected identity request")
		}
		fmt.Fprint(w, body)
	}))
	defer srv.Close()
	client := NewClient(microsoftOAuth{}, nil, egress.MustParse("127.0.0.1"), WithTestEndpoint(strings.TrimPrefix(srv.URL, "http://")))
	p := microsoftOAuth{}
	token := &oauth2.Token{AccessToken: "synthetic"}
	id, label, err := p.account(context.Background(), client, nil, token)
	if err != nil || id != "person-one" || label != "one@example.com" {
		t.Fatalf("%q %q %v", id, label, err)
	}
	body = `{"id":"person-two","userPrincipalName":"two@example.com"}`
	id, label, err = p.account(context.Background(), client, nil, token)
	if err != nil || id != "person-two" || label != "two@example.com" {
		t.Fatalf("%q %q %v", id, label, err)
	}
	body = `{"id":"","mail":"a@example.com"}`
	if _, _, err = p.account(context.Background(), client, nil, token); err == nil {
		t.Fatal("accepted missing identity")
	}
}

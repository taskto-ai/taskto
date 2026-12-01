package oauthbroker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/egress"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGoogleAuthorizationAndExchange(t *testing.T) {
	g, err := NewGoogle("https://broker.example", "client", "secret", egress.Any)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(g.AuthorizationURL("state", "challenge"))
	if err != nil || u.Scheme+"://"+u.Host+u.Path != googleAuthorization {
		t.Fatal(u, err)
	}
	q := u.Query()
	for k, v := range map[string]string{"scope": googleScopes, "redirect_uri": "https://broker.example/callback", "code_challenge": "challenge", "code_challenge_method": "S256", "state": "state", "access_type": "offline"} {
		if q.Get(k) != v {
			t.Errorf("%s = %q", k, q.Get(k))
		}
	}
	var requestAt time.Time
	g.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requestAt = time.Now()
		if r.URL.String() != "https://oauth2.googleapis.com/token" || r.Method != http.MethodPost {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		for k, v := range map[string]string{"code": "code", "code_verifier": "verifier", "client_secret": "secret", "redirect_uri": "https://broker.example/callback", "grant_type": "authorization_code"} {
			if r.Form.Get(k) != v {
				t.Errorf("%s = %q", k, r.Form.Get(k))
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"access","refresh_token":"refresh","token_type":"Bearer","expires_in":3600,"extra":"private"}`)), Header: make(http.Header)}, nil
	})
	before := time.Now()
	result, err := g.Exchange(context.Background(), "code", "verifier")
	if err != nil || strings.Contains(string(result), "private") || !strings.Contains(string(result), "refresh") {
		t.Fatalf("result %s, error %v", result, err)
	}
	var token struct {
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(result, &token); err != nil {
		t.Fatal(err)
	}
	if token.ExpiresAt.Before(before.Add(time.Hour)) || token.ExpiresAt.After(requestAt.Add(time.Hour)) {
		t.Fatalf("expiry %v was not based on the exchange start", token.ExpiresAt)
	}
	if strings.Contains(string(result), "expires_in") {
		t.Fatal("forwarded relative expiry")
	}
}

func TestGoogleRefusals(t *testing.T) {
	for _, origin := range []string{"http://broker.example", "https://user@broker.example", "https://broker.example/path", "https://broker.example?x=1", "https://broker.example/#x"} {
		if _, err := NewGoogle(origin, "id", "secret", egress.Any); err == nil {
			t.Errorf("accepted %q", origin)
		}
	}
	validToken := `{"access_token":"access","refresh_token":"refresh","token_type":"Bearer","expires_in":3600}`
	oversizedToken := validToken + strings.Repeat(" ", googleResponseLimit+1-len(validToken))
	for _, tc := range []struct {
		status int
		body   string
	}{{400, "sensitive provider error"}, {200, oversizedToken}, {200, `{"access_token":"sensitive"}`}} {
		g, _ := NewGoogle("https://broker.example", "id", "secret", egress.Any)
		g.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header)}, nil
		})
		result, err := g.Exchange(context.Background(), "code", "verifier")
		if err == nil || err.Error() != "google authorization failed" || result != nil {
			t.Fatalf("result %q, error %v", result, err)
		}
	}
}

func TestGoogleExchangeRejectsUnapprovedScopes(t *testing.T) {
	for _, tc := range []struct {
		scopes string
		valid  bool
	}{
		{googleDriveReadOnly + " openid https://www.googleapis.com/auth/userinfo.email", true},
		{googleDriveReadOnly + " https://www.googleapis.com/auth/drive", false},
		{"openid email", false},
		{"", false},
	} {
		g, err := NewGoogle("https://broker.example", "id", "secret", egress.Any)
		if err != nil {
			t.Fatal(err)
		}
		g.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
			body := `{"access_token":"access","refresh_token":"refresh","token_type":"Bearer","expires_in":3600,"scope":"` + tc.scopes + `"}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		result, err := g.Exchange(t.Context(), "code", "verifier")
		if tc.valid && (err != nil || result == nil) || !tc.valid && (!errors.Is(err, errGoogleExchange) || result != nil) {
			t.Fatalf("scope policy for %q: %v", tc.scopes, err)
		}
	}
}

func TestGoogleRefresh(t *testing.T) {
	for _, rotated := range []bool{false, true} {
		g, _ := NewGoogle("https://broker.example", "client", "secret", egress.Any)
		var requestAt time.Time
		g.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			requestAt = time.Now()
			if r.URL.String() != googleExchangeEndpoint || r.Method != http.MethodPost {
				t.Fatal("wrong token endpoint")
			}
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			for k, v := range map[string]string{"client_id": "client", "client_secret": "secret", "grant_type": "refresh_token", "refresh_token": "old"} {
				if r.Form.Get(k) != v {
					t.Errorf("%s = %q", k, r.Form.Get(k))
				}
			}
			body := `{"access_token":"access","token_type":"Bearer","expires_in":3600}`
			if rotated {
				body = `{"access_token":"access","refresh_token":"new","token_type":"Bearer","expires_in":3600}`
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		before := time.Now()
		data, err := g.Refresh(t.Context(), "old")
		if err != nil {
			t.Fatal(err)
		}
		var token struct {
			RefreshToken string    `json:"refresh_token"`
			ExpiresAt    time.Time `json:"expires_at"`
		}
		if err := json.Unmarshal(data, &token); err != nil {
			t.Fatal(err)
		}
		want := "old"
		if rotated {
			want = "new"
		}
		if token.RefreshToken != want || token.ExpiresAt.Before(before.Add(time.Hour)) || token.ExpiresAt.After(requestAt.Add(time.Hour)) {
			t.Fatalf("unexpected token: %+v", token)
		}
	}
}

func TestGoogleRefreshRefusals(t *testing.T) {
	for _, tc := range []struct {
		status  int
		body    string
		refused bool
	}{
		{400, `{"error":"invalid_grant","error_description":"private"}`, true},
		{500, `{"error":"invalid_grant"}`, false},
		{400, `{"error":"invalid_client"}`, false},
		{400, `{"error":"invalid_grant"}` + strings.Repeat(" ", googleResponseLimit), false},
		{200, `{"access_token":"access","token_type":"Bearer","expires_in":3600,"scope":"openid"}`, false},
		{200, `{"access_token":"access","refresh_token":"bad token","token_type":"Bearer","expires_in":3600}`, false},
		{200, `{"access_token":"` + strings.Repeat("a", (16<<10)+1) + `","token_type":"Bearer","expires_in":3600}`, false},
		{200, `{"access_token":"access","token_type":"Bearer","expires_in":0}`, false},
	} {
		g, _ := NewGoogle("https://broker.example", "id", "secret", egress.Any)
		g.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		data, err := g.Refresh(t.Context(), "old")
		if data != nil || err == nil || errors.Is(err, ErrGoogleGrantRefused) != tc.refused || strings.Contains(err.Error(), "private") {
			t.Fatalf("status %d: result %q, error %v", tc.status, data, err)
		}
	}
	g, _ := NewGoogle("https://broker.example", "id", "secret", egress.Any)
	g.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("invalid token sent"); return nil, nil })
	if _, err := g.Refresh(t.Context(), "bad token"); err == nil {
		t.Fatal("accepted invalid refresh token")
	}
}

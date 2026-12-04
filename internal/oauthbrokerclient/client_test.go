package oauthbrokerclient

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/egress"
)

var testSecret = strings.Repeat("s", 20) + strings.Repeat("4", 20)

func staticCredential(context.Context) (string, error) { return "client-one." + testSecret, nil }

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestHandoff(t *testing.T) {
	poll := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	c, err := New("https://broker.example", egress.Any, staticCredential)
	if err != nil {
		t.Fatal(err)
	}
	status, body := 200, `{"authorization_url":"https://accounts.google.com/o/oauth2/v2/auth?state=x","poll":"`+poll+`"}`
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "broker.example" || r.Method != "POST" || (r.URL.Path != "/start" && r.URL.Path != "/result") {
			t.Fatal("unexpected request")
		}
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/result" && string(b) != `{"poll":"`+poll+`"}` {
			t.Fatal("wrong poll request")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	start, err := c.Start(context.Background())
	if err != nil || start.Poll != poll {
		t.Fatalf("start: %v", err)
	}
	for _, tc := range []struct {
		status int
		body   string
		want   error
	}{{202, "", ErrPending}, {429, "too many requests", ErrPending}, {400, "secret", ErrExpired}, {200, `{"error":"authorization_failed"}`, ErrAuthorizationFailed}, {500, "secret", ErrUnavailable}, {200, strings.Repeat("x", responseLimit+1), ErrUnavailable}, {200, `{"access_token":"secret","refresh_token":"refresh","token_type":"Bearer","expires_at":"2027-01-01T00:00:00Z","scope":"https://www.googleapis.com/auth/drive"}`, ErrUnavailable}} {
		status, body = tc.status, tc.body
		_, err = c.Result(context.Background(), poll)
		if !errors.Is(err, tc.want) {
			t.Fatalf("status %d: %v", status, err)
		}
	}
	status, body = 200, `{"access_token":"access","refresh_token":"refresh","token_type":"Bearer","expires_at":"2027-01-01T00:00:00Z"}`
	tokens, err := c.Result(context.Background(), poll)
	if err != nil || tokens.AccessToken != "access" || !tokens.ExpiresAt.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("result: %v", err)
	}
	for _, bad := range []string{"https://evil.example/o/oauth2/v2/auth?x=1", "https://accounts.google.com.evil/o/oauth2/v2/auth?x=1", "https://accounts.google.com/o/oauth2/v2/auth?x=1#fragment"} {
		body = `{"authorization_url":"` + bad + `","poll":"` + poll + `"}`
		if _, err := c.Start(context.Background()); !errors.Is(err, ErrUnavailable) {
			t.Fatal("accepted consent URL")
		}
	}
}
func TestOriginAndRedirect(t *testing.T) {
	for _, origin := range []string{"http://broker.example", "https://user@broker.example", "https://broker.example/path", "https://broker.example?x=1", "https://broker.example#x", "https://broker.example#"} {
		if _, err := New(origin, egress.Any, staticCredential); err == nil {
			t.Fatal("accepted origin", origin)
		}
	}
	c, _ := New("https://broker.example", egress.Any, staticCredential)
	calls := 0
	c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 307, Header: http.Header{"Location": []string{"https://evil.example/"}}, Body: io.NopCloser(strings.NewReader("secret"))}, nil
	})
	if _, err := c.Start(context.Background()); !errors.Is(err, ErrUnavailable) || calls != 1 {
		t.Fatal("redirect followed")
	}
}

const refreshCredential = "refresh-" + "credential-value"

func refreshClient(t *testing.T, status *int, body *string, seen *[]byte) *Client {
	t.Helper()
	c, err := New("https://broker.example", egress.Any, staticCredential)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://broker.example/refresh" || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || r.URL.RawQuery != "" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		}
		if seen != nil {
			*seen, _ = io.ReadAll(r.Body)
		}
		return &http.Response{StatusCode: *status, Body: io.NopCloser(strings.NewReader(*body)), Header: make(http.Header)}, nil
	})
	return c
}

func TestRefresh(t *testing.T) {
	status, body := 200, `{"access_token":"access","refresh_token":"refresh","token_type":"Bearer","expires_at":"2027-01-01T00:00:00Z","scope":"openid email https://www.googleapis.com/auth/drive.readonly"}`
	var seen []byte
	c := refreshClient(t, &status, &body, &seen)
	tokens, err := c.Refresh(context.Background(), refreshCredential)
	if err != nil || tokens.AccessToken != "access" || tokens.RefreshToken != "refresh" || !tokens.ExpiresAt.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("refresh: %v", err)
	}
	if string(seen) != `{"refresh_token":"`+refreshCredential+`"}` {
		t.Fatal("the request body is not the token alone")
	}
}

func TestRefreshMapsEveryAnswerToAFixedError(t *testing.T) {
	status, body := 0, ""
	c := refreshClient(t, &status, &body, nil)
	good := `"access_token":"access","refresh_token":"refresh","token_type":"Bearer","expires_at":"2027-01-01T00:00:00Z"`
	for name, tc := range map[string]struct {
		status int
		body   string
		want   error
	}{
		"refused grant":       {400, `{"error":"invalid_grant"}`, ErrGrantRefused},
		"other bad request":   {400, "private " + refreshCredential, ErrUnavailable},
		"other 400 error":     {400, `{"error":"invalid_request"}`, ErrUnavailable},
		"rate limited":        {429, "private " + refreshCredential, ErrRateLimited},
		"server error":        {502, "private " + refreshCredential, ErrUnavailable},
		"not found":           {404, "", ErrUnavailable},
		"accepted":            {202, "", ErrUnavailable},
		"oversize":            {200, strings.Repeat("x", responseLimit+1), ErrUnavailable},
		"not json":            {200, "private " + refreshCredential, ErrUnavailable},
		"no access token":     {200, `{"refresh_token":"refresh","token_type":"Bearer","expires_at":"2027-01-01T00:00:00Z"}`, ErrUnavailable},
		"no refresh token":    {200, `{"access_token":"access","token_type":"Bearer","expires_at":"2027-01-01T00:00:00Z"}`, ErrUnavailable},
		"wrong token type":    {200, `{"access_token":"access","refresh_token":"refresh","token_type":"MAC","expires_at":"2027-01-01T00:00:00Z"}`, ErrUnavailable},
		"no expiry":           {200, `{"access_token":"access","refresh_token":"refresh","token_type":"Bearer"}`, ErrUnavailable},
		"broader scope":       {200, `{` + good + `,"scope":"https://www.googleapis.com/auth/drive"}`, ErrUnavailable},
		"scope without drive": {200, `{` + good + `,"scope":"openid email"}`, ErrUnavailable},
		"control characters":  {200, `{"access_token":"a\nb","refresh_token":"refresh","token_type":"Bearer","expires_at":"2027-01-01T00:00:00Z"}`, ErrUnavailable},
	} {
		status, body = tc.status, tc.body
		_, err := c.Refresh(context.Background(), refreshCredential)
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(err.Error(), refreshCredential) || strings.Contains(err.Error(), "private") {
			t.Fatalf("%s: error carries the reply", name)
		}
	}
}

func TestRefreshSendsNothingForAnInvalidToken(t *testing.T) {
	c, _ := New("https://broker.example", egress.Any, staticCredential)
	calls := 0
	c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("unexpected")
	})
	for _, token := range []string{"", "has space", "line\nbreak", strings.Repeat("a", 16<<10+1)} {
		if _, err := c.Refresh(context.Background(), token); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("invalid token of %d bytes: %v", len(token), err)
		}
	}
	if calls != 0 {
		t.Fatal("sent an invalid token")
	}
}

func TestRefreshFailsClosedOnTransportErrorAndRedirect(t *testing.T) {
	c, _ := New("https://broker.example", egress.Any, staticCredential)
	c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial " + refreshCredential)
	})
	if _, err := c.Refresh(context.Background(), refreshCredential); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), refreshCredential) {
		t.Fatalf("transport: %v", err)
	}
	calls := 0
	c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 307, Header: http.Header{"Location": []string{"https://evil.example/"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	if _, err := c.Refresh(context.Background(), refreshCredential); !errors.Is(err, ErrUnavailable) || calls != 1 {
		t.Fatal("redirect followed")
	}
}

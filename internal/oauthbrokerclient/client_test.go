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

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestHandoff(t *testing.T) {
	poll := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	c, err := New("https://broker.example", egress.Any)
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
	}{{202, "", ErrPending}, {400, "secret", ErrExpired}, {200, `{"error":"authorization_failed"}`, ErrAuthorizationFailed}, {500, "secret", ErrUnavailable}, {200, strings.Repeat("x", responseLimit+1), ErrUnavailable}, {200, `{"access_token":"secret","refresh_token":"refresh","token_type":"Bearer","expires_at":"2027-01-01T00:00:00Z","scope":"https://www.googleapis.com/auth/drive"}`, ErrUnavailable}} {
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
		if _, err := New(origin, egress.Any); err == nil {
			t.Fatal("accepted origin", origin)
		}
	}
	c, _ := New("https://broker.example", egress.Any)
	calls := 0
	c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 307, Header: http.Header{"Location": []string{"https://evil.example/"}}, Body: io.NopCloser(strings.NewReader("secret"))}, nil
	})
	if _, err := c.Start(context.Background()); !errors.Is(err, ErrUnavailable) || calls != 1 {
		t.Fatal("redirect followed")
	}
}

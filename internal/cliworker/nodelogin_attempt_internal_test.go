package cliworker

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

var loginStarted = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

type seenCall struct{ method, path, query, body string }

func recordingNode(t *testing.T, status int, body string) (*Remote, func() []seenCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []seenCall
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, seenCall{r.Method, r.URL.Path, r.URL.RawQuery, string(data)})
		mu.Unlock()
		if status == http.StatusNoContent {
			rw.WriteHeader(status)
			return
		}
		writeJSON(rw, status, body)
	}))
	return c, func() []seenCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]seenCall(nil), calls...)
	}
}

func TestAttemptOf(t *testing.T) {
	if AttemptOf(time.Time{}) != 0 {
		t.Error("a zero start time is an attempt")
	}
	if got := AttemptOf(loginStarted); got != loginStarted.UnixNano() || got <= 0 {
		t.Errorf("attempt = %d", got)
	}
}

func TestTheNodeLoginClientSendsTheAttemptOnPollCodeAndCancelOnly(t *testing.T) {
	ctx, a := context.Background(), nodeAccount()
	attempt := strconv.FormatInt(AttemptOf(loginStarted), 10)
	cases := []struct {
		name         string
		status       int
		body         string
		run          func(c *Remote) error
		method, path string
		query        string
		sent         string
	}{
		{"start", 200, validLogin, func(c *Remote) error { _, err := c.NodeStartLogin(ctx, a, Claude, "2"); return err }, "POST", "/logins", "", `{"user":7,"cli":"claude","slot":"2"}`},
		{"poll numbered", 200, validLogin, func(c *Remote) error { _, err := c.NodeLogin(ctx, a, Claude, "2", AttemptOf(loginStarted)); return err }, "GET", "/logins/7/claude", "slot=2&attempt=" + attempt, ""},
		{"poll default", 200, `{"cli":"claude","state":"waiting","url":"https://claude.ai/x","url_trusted":false,"needs_code":true,"started_at":"2026-12-01T10:00:00Z"}`, func(c *Remote) error { _, err := c.NodeLogin(ctx, a, Claude, "", AttemptOf(loginStarted)); return err }, "GET", "/logins/7/claude", "attempt=" + attempt, ""},
		{"poll without one", 200, validLogin, func(c *Remote) error { _, err := c.NodeLogin(ctx, a, Claude, "2", 0); return err }, "GET", "/logins/7/claude", "slot=2", ""},
		{"code", 204, "", func(c *Remote) error {
			return c.NodeSubmitLoginCode(ctx, a, Claude, "2", AttemptOf(loginStarted), "abc")
		}, "POST", "/logins/7/claude/code", "slot=2&attempt=" + attempt, `{"code":"abc"}`},
		{"cancel", 204, "", func(c *Remote) error { return c.NodeCancelLogin(ctx, a, Claude, "2", AttemptOf(loginStarted)) }, "DELETE", "/logins/7/claude", "slot=2&attempt=" + attempt, ""},
		{"status", 200, `{"logged_in":false}`, func(c *Remote) error { _, err := c.NodeStatus(ctx, a, Claude, "2"); return err }, "GET", "/status/7/claude", "slot=2", ""},
		{"logout", 204, "", func(c *Remote) error { return c.NodeLogout(ctx, a, Claude, "2") }, "POST", "/logout", "", `{"user":7,"cli":"claude","slot":"2"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := recordingNode(t, tc.status, tc.body)
			if err := tc.run(c); err != nil {
				t.Fatal(err)
			}
			got := calls()
			if len(got) != 1 || got[0] != (seenCall{tc.method, tc.path, tc.query, tc.sent}) {
				t.Fatalf("calls = %+v", got)
			}
		})
	}
}

func TestANodeLoginMutationWithoutAnAttemptNeverLeaves(t *testing.T) {
	ctx, a := context.Background(), nodeAccount()
	c, calls := recordingNode(t, http.StatusNoContent, "")
	if err := c.NodeSubmitLoginCode(ctx, a, Claude, "2", 0, "abc"); !errors.Is(err, ErrNoLogin) {
		t.Errorf("code without an attempt: %v", err)
	}
	if err := c.NodeCancelLogin(ctx, a, Claude, "2", 0); !errors.Is(err, ErrNoLogin) {
		t.Errorf("cancel without an attempt: %v", err)
	}
	if err := c.NodeSubmitLoginCode(ctx, a, Claude, "2", -5, "abc"); !errors.Is(err, ErrNoLogin) {
		t.Errorf("code with a negative attempt: %v", err)
	}
	if got := calls(); len(got) != 0 {
		t.Fatalf("requests left: %+v", got)
	}
}

func TestANodePollReplyForAnotherAttemptIsRefused(t *testing.T) {
	ctx, a := context.Background(), nodeAccount()
	c, _ := recordingNode(t, http.StatusOK, validLogin)
	for _, attempt := range []int64{AttemptOf(loginStarted) + 1, AttemptOf(loginStarted) - 1} {
		if _, err := c.NodeLogin(ctx, a, Claude, "2", attempt); !errors.Is(err, ErrBadReply) {
			t.Errorf("a reply for another attempt (%d) was accepted: %v", attempt, err)
		}
	}
	if _, err := c.NodeLogin(ctx, a, Claude, "2", AttemptOf(loginStarted)); err != nil {
		t.Errorf("the right attempt: %v", err)
	}
}

func TestAReasonThatIsNotOnTheListIsRefused(t *testing.T) {
	for body, want := range map[string]LoginReason{
		`{"reason":"cli_refused"}`:                 LoginCLIRefused,
		`{"reason":""}`:                            "",
		`{"reason":"the CLI said: secret"}`:        "refused",
		`{"reason":"cli_refused","message":"raw"}`: "refused",
	} {
		c, _ := recordingNode(t, http.StatusOK, body)
		got, err := c.NodeLoginReason(t.Context(), cliowner.Account{User: 1, Identity: IdentityForTest(1)}, Claude, "", 1)
		if want == "refused" {
			if err == nil || got != "" {
				t.Errorf("%s: %q, %v", body, got, err)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("%s: %q, %v", body, got, err)
		}
	}
}

func TestAReasonInTheSignInsOwnReplyIsRefused(t *testing.T) {
	c, _ := recordingNode(t, http.StatusOK, strings.Replace(validLogin, "{", `{"reason":"cli_refused",`, 1))
	if _, err := c.NodeLogin(t.Context(), nodeAccount(), Claude, "2", AttemptOf(loginStarted)); !errors.Is(err, ErrBadReply) {
		t.Fatalf("err = %v", err)
	}
}

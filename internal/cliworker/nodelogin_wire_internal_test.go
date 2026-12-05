package cliworker

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const validLogin = `{"cli":"claude","slot":"2","state":"waiting","url":"https://claude.ai/x","url_trusted":false,"needs_code":true,"started_at":"2026-12-01T10:00:00Z"}`

type loginCall struct {
	name   string
	status int
	run    func(c *Remote) error
}

func loginCalls() []loginCall {
	ctx := context.Background()
	a := nodeAccount()
	return []loginCall{
		{"start", http.StatusOK, func(c *Remote) error { _, err := c.NodeStartLogin(ctx, a, Claude, "2"); return err }},
		{"poll", http.StatusOK, func(c *Remote) error { _, err := c.NodeLogin(ctx, a, Claude, "2", 0); return err }},
		{"status", http.StatusOK, func(c *Remote) error { _, err := c.NodeStatus(ctx, a, Claude, "2"); return err }},
		{"code", http.StatusNoContent, func(c *Remote) error { return c.NodeSubmitLoginCode(ctx, a, Claude, "2", 1, "abc") }},
		{"cancel", http.StatusNoContent, func(c *Remote) error { return c.NodeCancelLogin(ctx, a, Claude, "2", 1) }},
	}
}

func loginBody(name string) string {
	switch name {
	case "status":
		return `{"logged_in":true}`
	case "code", "cancel":
		return ``
	}
	return validLogin
}

func TestANodeLoginMethodAcceptsOnlyItsOwnStatus(t *testing.T) {
	for _, call := range loginCalls() {
		for _, status := range []int{200, 201, 202, 204} {
			t.Run(call.name+"/"+http.StatusText(status), func(t *testing.T) {
				c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
					if status == 204 {
						rw.WriteHeader(204)
						return
					}
					body := loginBody(call.name)
					if call.status == 204 {
						body = ""
					}
					writeJSON(rw, status, body)
				}))
				err := call.run(c)
				if status == call.status {
					if err != nil {
						t.Fatalf("the expected status was refused: %v", err)
					}
					return
				}
				if !errors.Is(err, ErrBadReply) {
					t.Fatalf("status %d was accepted: %v", status, err)
				}
			})
		}
	}
}

func TestANodeLoginAcknowledgementHasNoBody(t *testing.T) {
	for _, call := range loginCalls()[3:] {
		c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(http.StatusNoContent)
		}))
		if err := call.run(c); err != nil {
			t.Fatalf("%s: %v", call.name, err)
		}
	}
}

func TestANodeLoginErrorCodeNeedsItsOwnStatus(t *testing.T) {
	for _, call := range loginCalls() {
		for status, want := range map[int]bool{404: true, 409: false, 500: false, 503: false} {
			c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				writeJSON(rw, status, `{"error":"x","code":"no_login"}`)
			}))
			err := call.run(c)
			if errors.Is(err, ErrNoLogin) != want || (!want && !errors.Is(err, ErrBadReply)) {
				t.Errorf("%s with status %d: %v", call.name, status, err)
			}
		}
	}
}

func TestANodeLoginKeepsAnUnknownErrorAndAMissingRouteApart(t *testing.T) {
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		writeJSON(rw, 404, `{"error":"x"}`)
	}))
	if _, err := c.NodeLogin(context.Background(), nodeAccount(), Claude, "2", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("%v", err)
	}
}

func TestANodeLoginCutOffInTheBodyIsUnreachable(t *testing.T) {
	cut := func(contentType, partial string, status int) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set("Content-Type", contentType)
			rw.Header().Set("Content-Length", "4096")
			rw.WriteHeader(status)
			_, _ = rw.Write([]byte(partial))
			rw.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		})
	}
	for _, call := range loginCalls()[:3] {
		c := nodeClient(t, cut("application/json", validLogin[:20], http.StatusOK))
		if err := call.run(c); !errors.Is(err, ErrUnreachable) {
			t.Errorf("%s: %v", call.name, err)
		}
	}
	c := nodeClient(t, cut("application/json", `{"error":"x","co`, http.StatusNotFound))
	if _, err := c.NodeLogin(context.Background(), nodeAccount(), Claude, "2", 0); !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrNoLogin) {
		t.Fatalf("an error reply cut off: %v", err)
	}
}

func TestAComputersMissingCLIIsNotTheServers(t *testing.T) {
	for _, call := range loginCalls() {
		c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			writeJSON(rw, 503, `{"error":"x","code":"unavailable"}`)
		}))
		err := call.run(c)
		if !errors.Is(err, ErrNotOnComputer) || errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: %v", call.name, err)
		}
	}
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		writeJSON(rw, 503, `{"error":"x","code":"full"}`)
	}))
	if _, err := c.NodeStartLogin(context.Background(), nodeAccount(), Claude, "2"); !errors.Is(err, ErrFull) || errors.Is(err, ErrNotOnComputer) {
		t.Fatalf("another refusal was read as a missing CLI: %v", err)
	}
}

func TestANodeLoginReplyIsStrictOnTheWire(t *testing.T) {
	bodies := map[string]string{
		"an unknown field":      strings.Replace(validLogin, `"slot":"2"`, `"slot":"2","extra":1`, 1),
		"a duplicate key":       strings.Replace(validLogin, `"slot":"2"`, `"slot":"2","slot":"2"`, 1),
		"a case variant dup":    strings.Replace(validLogin, `"slot":"2"`, `"slot":"2","Slot":"2"`, 1),
		"a key in another case": strings.Replace(validLogin, `"slot":"2"`, `"Slot":"2"`, 1),
		"data after it":         validLogin + ` {}`,
		"another CLI":           strings.Replace(validLogin, `"cli":"claude"`, `"cli":"codex"`, 1),
		"another slot":          strings.Replace(validLogin, `"slot":"2"`, `"slot":"3"`, 1),
		"no start time":         strings.Replace(validLogin, `,"started_at":"2026-12-01T10:00:00Z"`, ``, 1),
		"a zero start time":     strings.Replace(validLogin, `2026-12-01T10:00:00Z`, `0001-01-01T00:00:00Z`, 1),
		"no code form":          strings.Replace(validLogin, `"needs_code":true`, `"needs_code":false`, 1),
		"a long code":           strings.Replace(validLogin, `"needs_code":true`, `"needs_code":true,"code":"`+strings.Repeat("A", nodeMaxLoginCode+1)+`"`, 1),
	}
	for name, body := range bodies {
		c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { writeJSON(rw, 200, body) }))
		if _, err := c.NodeLogin(context.Background(), nodeAccount(), Claude, "2", 0); !errors.Is(err, ErrBadReply) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestANodeLoginReplyHasItsOwnSizeLimit(t *testing.T) {
	c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		writeJSON(rw, 200, strings.Replace(validLogin, `"url_trusted":false`, `"url_trusted":false,"message":"`+strings.Repeat("a", NodeMaxSmallReply)+`"`, 1))
	}))
	if _, err := c.NodeLogin(context.Background(), nodeAccount(), Claude, "2", 0); !errors.Is(err, ErrReplyTooLarge) {
		t.Fatalf("%v", err)
	}
}

func TestANodeLoginNeverFollowsARedirect(t *testing.T) {
	for _, call := range loginCalls() {
		for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
			var hits atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				writeJSON(rw, 200, loginBody(call.name))
			}))
			c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				http.Redirect(rw, r, target.URL+"/logins", status)
			}))
			err := call.run(c)
			target.Close()
			if !errors.Is(err, ErrRedirect) || hits.Load() != 0 {
				t.Errorf("%s %d: err %v, %d requests reached the target", call.name, status, err, hits.Load())
			}
		}
	}
}

func TestANodeLoginReplacesTheTrustTheComputerClaims(t *testing.T) {
	for url, trusted := range map[string]bool{"https://claude.ai/x": true, "https://claude.ai.evil.example/x": false} {
		for _, claimed := range []string{"true", "false"} {
			body := strings.Replace(strings.Replace(validLogin, `https://claude.ai/x`, url, 1), `"url_trusted":false`, `"url_trusted":`+claimed, 1)
			c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { writeJSON(rw, 200, body) }))
			for name, call := range map[string]func() (LoginInfo, error){
				"start": func() (LoginInfo, error) { return c.NodeStartLogin(context.Background(), nodeAccount(), Claude, "2") },
				"poll":  func() (LoginInfo, error) { return c.NodeLogin(context.Background(), nodeAccount(), Claude, "2", 0) },
			} {
				info, err := call()
				if err != nil || info.URLTrusted != trusted {
					t.Errorf("%s %s claimed %s: trusted = %v, %v", name, url, claimed, info.URLTrusted, err)
				}
			}
		}
	}
}

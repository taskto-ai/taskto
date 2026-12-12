//go:build unix

package cliaccounts

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
)

func TestJSONBodiesAreReadStrictly(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	const invalid = `{"error":"invalid JSON body","code":"invalid_json"}` + "\n"
	const oneObject = `{"error":"invalid JSON body: one object expected","code":"invalid_json"}` + "\n"
	limit := 4 << 10
	pad := func(n int) string { return strings.Repeat(" ", n) }
	cases := []struct {
		name string
		body string
		want string
	}{
		{"malformed", `{"enabled":`, invalid},
		{"empty", ``, invalid},
		{"an unknown field", `{"enabled":true,"nope":1}`, invalid},
		{"a wrong type", `{"enabled":1}`, invalid},
		{"a second object", `{"enabled":true} {}`, oneObject},
		{"trailing garbage", `{"enabled":true} x`, oneObject},
		{"exactly the limit", `{"enabled":true}` + pad(limit-len(`{"enabled":true}`)), ""},
		{"one byte over, in the value", pad(limit-len(`{"enabled":true}`)+1) + `{"enabled":true}`, invalid},
		{"one byte over, after the value", `{"enabled":true}` + pad(limit-len(`{"enabled":true}`)+1), oneObject},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := e.owner.putRaw(tc.body)
			if tc.want == "" {
				if strings.Contains(rec.Body.String(), "invalid JSON body") {
					t.Fatalf("a body of exactly the limit was refused as JSON: %d %s", rec.Code, rec.Body)
				}
				return
			}
			if rec.Code != http.StatusBadRequest || rec.Body.String() != tc.want {
				t.Fatalf("got %d %q, want 400 %q", rec.Code, rec.Body.String(), tc.want)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Fatalf("Content-Type = %q", got)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q", got)
			}
		})
	}
}

func (c *client) putRaw(body string) *httptest.ResponseRecorder {
	c.e.t.Helper()
	r := httptest.NewRequest(http.MethodPut, "/api/me/cli-switching", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(c.cookie)
	rec := httptest.NewRecorder()
	c.e.h.ServeHTTP(rec, r)
	return rec
}

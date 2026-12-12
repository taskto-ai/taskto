package providers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func (c *client) doRaw(method, path, body string) *httptest.ResponseRecorder {
	c.e.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(c.cookie)
	rec := httptest.NewRecorder()
	c.e.h.ServeHTTP(rec, r)
	return rec
}

func TestJSONBodiesAreReadStrictly(t *testing.T) {
	e := newEnv(t)
	owner, _ := e.setup()
	const url = "/api/me/providers"
	const invalid = `{"error":"invalid JSON body","code":"invalid_json"}` + "\n"
	const oneObject = `{"error":"invalid JSON body: one object expected","code":"invalid_json"}` + "\n"
	limit := 64 << 10
	pad := func(n int) string { return strings.Repeat(" ", n) }
	cases := []struct {
		name string
		body string
		want string
	}{
		{"malformed", `{"name":`, invalid},
		{"empty", ``, invalid},
		{"an unknown field", `{"name":"p","nope":1}`, invalid},
		{"a wrong type", `{"name":1}`, invalid},
		{"a second object", `{"name":"p"} {}`, oneObject},
		{"trailing garbage", `{"name":"p"} x`, oneObject},
		{"exactly the limit", `{"name":"Has Spaces"}` + pad(limit-len(`{"name":"Has Spaces"}`)), ""},
		{"one byte over, in the value", pad(limit-len(`{"name":"p"}`)+1) + `{"name":"p"}`, invalid},
		{"one byte over, after the value", `{"name":"p"}` + pad(limit-len(`{"name":"p"}`)+1), oneObject},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := owner.doRaw(http.MethodPost, url, tc.body)
			if tc.want == "" {
				if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), "invalid JSON body") {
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

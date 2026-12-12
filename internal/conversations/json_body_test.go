package conversations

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
	e := newEnv(t, false)
	owner, ws := e.setup()
	url := path(ws, "")
	const invalid = `{"error":"invalid JSON body","code":"invalid_json"}` + "\n"
	const oneObject = `{"error":"invalid JSON body: one object expected","code":"invalid_json"}` + "\n"
	limit := 64 << 10
	pad := func(n int) string { return strings.Repeat(" ", n) }
	cases := []struct {
		name string
		body string
		want string
	}{
		{"malformed", `{"title":`, invalid},
		{"empty", ``, invalid},
		{"an unknown field", `{"title":"x","nope":1}`, invalid},
		{"a wrong type", `{"title":1}`, invalid},
		{"a second object", `{"title":"x"} {}`, oneObject},
		{"trailing garbage", `{"title":"x"} x`, oneObject},
		{"exactly the limit", `{"title":"limit"}` + pad(limit-len(`{"title":"limit"}`)), ""},
		{"one byte over, in the value", pad(limit-len(`{"title":"over"}`)+1) + `{"title":"over"}`, invalid},
		{"one byte over, after the value", `{"title":"over"}` + pad(limit-len(`{"title":"over"}`)+1), oneObject},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := owner.doRaw(http.MethodPost, url, tc.body)
			if tc.want == "" {
				if rec.Code != http.StatusCreated {
					t.Fatalf("status = %d, want 201; body %s", rec.Code, rec.Body)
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

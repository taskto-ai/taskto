package boards

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func (u *user) doRaw(method, path, body string) *httptest.ResponseRecorder {
	u.e.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(u.cookie)
	rec := httptest.NewRecorder()
	u.e.h.ServeHTTP(rec, r)
	return rec
}

func TestJSONBodiesAreReadStrictly(t *testing.T) {
	w := newWorld(t)
	url := spacePath(w.shared, "/boards")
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
		{"an unknown field", `{"name":"x","nope":1}`, invalid},
		{"a wrong type", `{"name":1}`, invalid},
		{"a second object", `{"name":"x"} {}`, oneObject},
		{"trailing garbage", `{"name":"x"} x`, oneObject},
		{"exactly the limit", `{"name":"limit"}` + pad(limit-len(`{"name":"limit"}`)), ""},
		{"one byte over, in the value", pad(limit-len(`{"name":"over"}`)+1) + `{"name":"over"}`, invalid},
		{"one byte over, after the value", `{"name":"over"}` + pad(limit-len(`{"name":"over"}`)+1), oneObject},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := w.alice.doRaw(http.MethodPost, url, tc.body)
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

package apierr

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadJSON(t *testing.T) {
	const invalid = `{"error":"invalid JSON body","code":"invalid_json"}` + "\n"
	const oneObject = `{"error":"invalid JSON body: one object expected","code":"invalid_json"}` + "\n"
	const limit = 64
	object := `{"name":"x"}`
	pad := func(n int) string { return strings.Repeat(" ", n) }
	cases := []struct {
		name string
		body string
		want string
	}{
		{"one object", object, ""},
		{"exactly the limit", object + pad(limit-len(object)), ""},
		{"trailing white space", object + "\n", ""},
		{"empty", "", invalid},
		{"malformed", `{"name":`, invalid},
		{"an unknown field", `{"name":"x","nope":1}`, invalid},
		{"a wrong type", `{"name":1}`, invalid},
		{"not an object", `[1]`, invalid},
		{"a second object", object + object, oneObject},
		{"trailing garbage", object + " x", oneObject},
		{"one byte over, in the value", pad(limit-len(object)+1) + object, invalid},
		{"one byte over, after the value", object + pad(limit-len(object)+1), oneObject},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var v struct {
				Name string `json:"name"`
			}
			rec := httptest.NewRecorder()
			ok := ReadJSON(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body)), &v, limit)
			if tc.want == "" {
				if !ok || v.Name != "x" || rec.Body.Len() != 0 {
					t.Fatalf("ok = %v, name = %q, wrote %q", ok, v.Name, rec.Body)
				}
				return
			}
			if ok || rec.Code != http.StatusBadRequest || rec.Body.String() != tc.want {
				t.Fatalf("ok = %v, got %d %q, want 400 %q", ok, rec.Code, rec.Body, tc.want)
			}
			if rec.Header().Get("Content-Type") != "application/json" || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("headers = %v", rec.Header())
			}
		})
	}
}

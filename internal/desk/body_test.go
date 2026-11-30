package desk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestATrailingTokenIs400WhenTheDecoderReturnsItAnd413WhenTheLimitCutsItShort(t *testing.T) {
	const limit = 4096
	type order struct {
		IDs []int64 `json:"ids"`
	}
	value := `{"ids":[]}`
	cases := []struct {
		name   string
		body   string
		status int
		code   string
	}{
		{"a short quoted string after the value, then whitespace past the limit", value + ` "x"` + strings.Repeat(" ", limit), http.StatusBadRequest, "invalid_json"},
		{"a quoted string of 4096 characters after the value", value + ` "` + strings.Repeat("x", limit) + `"`, http.StatusRequestEntityTooLarge, "request_too_large"},
		{"a number of 4096 digits after the value", value + ` ` + strings.Repeat("1", limit), http.StatusRequestEntityTooLarge, "request_too_large"},
		{"a second object after the value", value + ` {}`, http.StatusBadRequest, "invalid_json"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(c.body))
			var into order
			if decodeBody(rec, req, &into, limit) {
				t.Fatalf("a body with trailing data was accepted")
			}
			var out struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if rec.Code != c.status || out.Code != c.code {
				t.Fatalf("status %d, code %q; want %d, %q", rec.Code, out.Code, c.status, c.code)
			}
		})
	}
}

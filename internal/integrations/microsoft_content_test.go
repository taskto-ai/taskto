package integrations

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/egress"
)

type graphContentTransport func(*http.Request) (*http.Response, error)

func (f graphContentTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGraphContentRedirect(t *testing.T) {
	for _, tc := range []struct {
		name, location string
		status         int
		body           string
		limit          int64
		want           error
		downloads      int
	}{
		{"allowed", "https://download.example.test/file?signature=secret", 200, "hello", 5, nil, 1},
		{"wrong host", "https://evil.example.test/file?signature=secret", 200, "", 5, errFileRefused, 0},
		{"suffix host", "https://download.example.test.evil.test/file", 200, "", 5, errFileRefused, 0},
		{"http", "http://download.example.test/file", 200, "", 5, errFileRefused, 0},
		{"userinfo", "https://user@download.example.test/file", 200, "", 5, errFileRefused, 0},
		{"second redirect", "https://download.example.test/file", 302, "", 5, errFileRefused, 1},
		{"large", "https://download.example.test/file", 200, "hello!", 5, errFileTooLarge, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient(stripe{}, nil, egress.MustParse("public"), WithTestEndpoint("graph.test"))
			calls := 0
			c.http.Transport = graphContentTransport(func(r *http.Request) (*http.Response, error) {
				status, body := 200, `{"id":"item","name":"file","file":{"mimeType":"text/plain"}}`
				h := make(http.Header)
				if r.URL.Host == "graph.test" {
					if r.Header.Get("Authorization") != "Bearer synthetic" {
						t.Error("missing Graph authorization")
					}
					if strings.HasSuffix(r.URL.Path, "/content") {
						status = 302
						body = ""
						h.Set("Location", tc.location)
					}
				} else {
					calls++
					if r.Header.Get("Authorization") != "" {
						t.Error("download received Graph authorization")
					}
					status, body = tc.status, tc.body
					if status == 302 {
						h.Set("Location", "https://evil.example.test/?signature=secret")
					}
				}
				return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1, Request: r}, nil
			})
			got, err := (graphReader{c, "synthetic"}).content(context.Background(), graphItemID("drive", "item"), tc.limit, []string{"download.example.test"})
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Fatal("signed URL leaked")
			}
			if calls != tc.downloads {
				t.Fatalf("downloads = %d, want %d", calls, tc.downloads)
			}
			if err == nil && string(got.Data) != tc.body {
				t.Fatalf("data = %q", got.Data)
			}
		})
	}
}

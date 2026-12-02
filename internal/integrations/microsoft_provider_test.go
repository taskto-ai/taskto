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

func TestMicrosoftProviderDownloadSettings(t *testing.T) {
	if checkSettings(microsoftOAuth{}, map[string]string{SettingClientID: "12345678-1234-1234-1234-123456789abc"}) == nil {
		t.Fatal("missing hosts accepted")
	}
	for _, tc := range []struct {
		setting string
		valid   bool
	}{
		{"download.example.test,other.example.test", true}, {"", false},
		{"download.example.test,", false}, {"https://download.example.test", false},
		{"127.0.0.1", false}, {strings.Repeat("a", 64) + ".test", false},
	} {
		settings := map[string]string{SettingClientID: "12345678-1234-1234-1234-123456789abc", microsoftDownloadHostsSetting: tc.setting}
		if got := checkSettings(microsoftOAuth{}, settings) == nil; got != tc.valid {
			t.Errorf("setting %q valid = %v", tc.setting, got)
		}
		c := NewClient(microsoftOAuth{}, settings, egress.MustParse("public"), WithTestEndpoint("graph.test"))
		calls := 0
		c.http.Transport = graphContentTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			body, status := `{"id":"item","name":"file","file":{"mimeType":"text/plain"}}`, http.StatusOK
			h := make(http.Header)
			if strings.HasSuffix(r.URL.Path, "/content") {
				status = http.StatusFound
				body = ""
				h.Set("Location", "https://download.example.test/file")
			}
			if r.URL.Host == "download.example.test" {
				body = "hello"
				if r.Header.Get("Authorization") != "" {
					t.Error("authorization sent to download host")
				}
			}
			return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1, Request: r}, nil
		})
		got, err := (microsoftOAuth{}).Content(context.Background(), c, "synthetic", graphItemID("drive", "item"), 10)
		if tc.valid {
			if err != nil || string(got.Data) != "hello" || calls != 3 {
				t.Errorf("content = %q, error %v, calls %d", got.Data, err, calls)
			}
		} else if !errors.Is(err, errFileRefused) || calls != 0 {
			t.Errorf("invalid settings: error %v, calls %d", err, calls)
		}
	}
}

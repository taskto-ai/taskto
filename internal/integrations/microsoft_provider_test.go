package integrations

import (
	"context"
	"errors"
	"fmt"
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

func TestMicrosoftLibrarySettingsAndBrowse(t *testing.T) {
	many := make([]string, 21)
	large := make([]string, 11)
	for i := range many {
		many[i] = fmt.Sprintf("drive-%d", i)
	}
	for i := range large {
		large[i] = fmt.Sprintf("%0199d", i)
	}
	for _, tc := range []struct {
		value string
		valid bool
	}{
		{"", true}, {"drive!1,drive-2", true}, {".", false}, {"..", false},
		{"drive/other", false}, {"drive,", false}, {"drive,drive", false},
		{strings.Repeat("a", 201), false}, {strings.Join(many, ","), false},
		{strings.Join(many[:20], ","), true}, {strings.Join(large, ","), false},
	} {
		settings := map[string]string{SettingClientID: "12345678-1234-1234-1234-123456789abc", microsoftDownloadHostsSetting: "download.example.test", microsoftLibrariesSetting: tc.value}
		if tc.value == "" {
			delete(settings, microsoftLibrariesSetting)
		}
		if got := checkSettings(microsoftOAuth{}, settings) == nil; got != tc.valid {
			t.Errorf("%q valid = %v", tc.value, got)
		}
		c := NewClient(microsoftOAuth{}, settings, egress.MustParse("public"))
		c.http.Transport = graphContentTransport(func(*http.Request) (*http.Response, error) {
			t.Error("unexpected Graph request")
			return nil, errors.New("unexpected request")
		})
		if _, err := (microsoftOAuth{}).List(context.Background(), c, "synthetic", graphContainerID("drive", "unconfigured"), ""); !errors.Is(err, errFileNotFound) {
			t.Errorf("unconfigured library root: %v", err)
		}
		list, err := (microsoftOAuth{}).List(context.Background(), c, "synthetic", "sites", "")
		if !tc.valid {
			if !errors.Is(err, errFileRefused) {
				t.Errorf("invalid list: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		want := 0
		if tc.value != "" {
			want = len(strings.Split(tc.value, ","))
		}
		if len(list.Items) != want {
			t.Fatalf("list: %+v", list)
		}
		for _, item := range list.Items {
			id, ok := graphContainerValue(item.ID, "drive")
			if !ok || id != item.Name || item.Kind != "folder" {
				t.Errorf("item: %+v", item)
			}
		}
		if _, err := (microsoftOAuth{}).List(context.Background(), c, "synthetic", "sites", "page"); !errors.Is(err, errFileRefused) {
			t.Errorf("page: %v", err)
		}
	}
}

package integrations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/egress"
)

func TestDriveReadOnlyRequests(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected request: %s", r.Method)
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/drive/v3/files":
			queries = append(queries, r.URL.Query().Get("q"))
			if r.URL.Query().Get("pageToken") == "next" {
				fmt.Fprint(w, `{"files":[],"nextPageToken":""}`)
			} else {
				fmt.Fprint(w, `{"files":[{"id":"abc","name":"Doc"}],"nextPageToken":"next"}`)
			}
		case "/drive/v3/files/root":
			fmt.Fprint(w, `{"id":"root-folder-id","name":"My Drive","mimeType":"application/vnd.google-apps.folder"}`)
		case "/drive/v3/files/wrong-id":
			fmt.Fprint(w, `{"id":"different-id","name":"Other file","mimeType":"text/plain"}`)
		case "/drive/v3/files/abc":
			fmt.Fprint(w, `{"id":"abc","name":"Doc","mimeType":"application/vnd.google-apps.document"}`)
		case "/drive/v3/files/abc/export":
			if r.URL.Query().Get("mimeType") != "text/plain" {
				t.Error("wrong export type")
			}
			fmt.Fprint(w, "document")
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	d := driveReader{client: NewClient(stripe{}, nil, egress.MustParse("127.0.0.1"), WithTestEndpoint(strings.TrimPrefix(srv.URL, "http://"))), token: "test-token"}
	ctx := context.Background()
	list, err := d.folder(ctx, "root", "")
	if err != nil || len(list.Files) != 1 || list.Next != "next" {
		t.Fatalf("list: %+v %v", list, err)
	}
	if _, err = d.folder(ctx, "root", list.Next); err != nil {
		t.Fatal(err)
	}
	if _, err = d.search(ctx, `O'Reilly\x`, ""); err != nil {
		t.Fatal(err)
	}
	if queries[2] != `fullText contains 'O\'Reilly\\x' and trashed=false` {
		t.Fatalf("query %q", queries[2])
	}
	root, err := d.metadata(ctx, "root")
	if err != nil || root.ID != "root-folder-id" {
		t.Fatalf("root metadata: %+v %v", root, err)
	}
	if _, err := d.metadata(ctx, "wrong-id"); !errors.Is(err, errDriveRefused) {
		t.Fatalf("mismatched metadata: %v", err)
	}
	_, body, mime, err := d.content(ctx, "abc", 100)
	if err != nil || string(body) != "document" || mime != "text/plain" {
		t.Fatalf("content %q %q %v", body, mime, err)
	}
	if _, _, _, err = d.content(ctx, "abc", 3); !errors.Is(err, errDriveTooLarge) {
		t.Fatalf("limit: %v", err)
	}
	if _, err = d.folder(ctx, "bad'id", ""); !errors.Is(err, errDriveNotFound) {
		t.Fatalf("id: %v", err)
	}
}

func TestDriveBoundsAndProviderErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/drive/v3/files/abc" && r.URL.Query().Get("alt") == "media" {
			w.Header().Set("Content-Length", "1000")
			fmt.Fprint(w, strings.Repeat("x", 1000))
			return
		}
		if r.URL.Path == "/drive/v3/files/abc" {
			fmt.Fprint(w, `{"id":"abc","mimeType":"text/plain"}`)
			return
		}
		http.Error(w, "provider private detail", http.StatusNotFound)
	}))
	defer srv.Close()
	d := driveReader{client: NewClient(stripe{}, nil, egress.MustParse("127.0.0.1"), WithTestEndpoint(strings.TrimPrefix(srv.URL, "http://"))), token: "test-token"}
	if _, _, _, err := d.content(context.Background(), "abc", 10); !errors.Is(err, errDriveTooLarge) {
		t.Fatalf("oversized: %v", err)
	}
	if _, err := d.metadata(context.Background(), "missing"); !errors.Is(err, errDriveNotFound) || strings.Contains(err.Error(), "private") {
		t.Fatalf("missing: %v", err)
	}
}

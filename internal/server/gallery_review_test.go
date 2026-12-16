package server

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestGalleryReviewRequiresOfflineSignatureAndInstallsAnEmptyIndependentDraft(t *testing.T) {
	feed := newGalleryFeed(t)
	s := galleryStack(t, feed)
	original := s.app(s.bob.cookie, s.bob.private, "private row")
	path := fmt.Sprintf("%s/%d", s.apps(s.one, s.bob.private), original)
	call := func(who, method, path string, body any, want int) map[string]any {
		t.Helper()
		status, data := s.browser(who, method, path, body)
		if status != want {
			t.Fatalf("%s %s: %d %v", method, path, status, data)
		}
		return data
	}
	preview := call(s.bob.cookie, http.MethodGet, path+"/gallery-submission-preview", nil, http.StatusOK)
	call(s.bob.cookie, http.MethodPost, path+"/gallery-submissions", map[string]any{"revision": preview["revision"], "confirm": true}, http.StatusNoContent)
	reviews := fmt.Sprintf("/api/workspaces/%d/gallery-reviews", s.one)
	queue := call(s.alice.cookie, http.MethodGet, reviews, nil, http.StatusOK)
	first := queue["reviews"].([]any)[0].(map[string]any)
	review := fmt.Sprintf("%s/%d", reviews, id(first["id"]))
	call(s.alice.cookie, http.MethodPost, review, map[string]any{"state": "approved", "message": "Checked", "checked": true}, http.StatusNoContent)
	rec := s.request(http.MethodGet, review+"/package", nil, sameOrigin(s.alice.cookie))
	z, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, e := range z.File {
		f, err := e.Open()
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name], err = io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var entry map[string]any
	if err := json.Unmarshal(files["entry.json"], &entry); err != nil {
		t.Fatal(err)
	}
	if feed.catalogFetches() != 0 {
		t.Fatal("submission contacted the gallery")
	}
	install := fmt.Sprintf("/api/workspaces/%d/spaces/%d/app-gallery/%s/install", s.one, s.carol.private, entry["id"])
	call(s.carol.cookie, http.MethodPost, install, map[string]any{}, http.StatusNotFound)
	now := time.Now().UTC()
	raw, err := json.Marshal(map[string]any{"format": 1, "sequence": 1, "published_at": now.Add(-time.Hour).Format(time.RFC3339), "expires_at": now.Add(24 * time.Hour).Format(time.RFC3339), "apps": []any{entry}})
	if err != nil {
		t.Fatal(err)
	}
	feed.mu.Lock()
	feed.files["catalog.json"] = raw
	feed.files["catalog.json.sig"] = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(feed.priv, raw)))
	feed.files[entry["path"].(string)] = files[entry["path"].(string)]
	feed.mu.Unlock()
	call(s.alice.cookie, http.MethodPost, galleryPath(s.one)+"/refresh", map[string]any{}, http.StatusOK)
	installed := call(s.carol.cookie, http.MethodPost, install, map[string]any{}, http.StatusCreated)
	if id(installed["id"]) == original || installed["live"] != nil || installed["rows"] != float64(0) || installed["origin"] != fmt.Sprintf("gallery:%s@1", entry["id"]) {
		t.Fatalf("bad install: %v", installed)
	}
	if call(s.bob.cookie, http.MethodGet, path, nil, http.StatusOK)["rows"] != float64(1) {
		t.Fatal("source changed")
	}
}

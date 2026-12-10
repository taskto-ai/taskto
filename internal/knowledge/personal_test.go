package knowledge

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestPersonalFileBrowseKeepsLegacyURLsAndWikiAssets(t *testing.T) {
	w := newWorld(t, Options{})
	const legacy = "attachments/2026-12-06/file.md"
	const upload = "attachments/.personal/upload.md"
	const asset = "attachments/assets/logo.md"
	for _, name := range []string{legacy, upload, asset, "wiki.md"} {
		expect(t, w.owner.do(http.MethodPut, spacePath(w.ownerPrivate, "/docs/"+name), map[string]string{"content": name}), http.StatusCreated)
	}
	list := func(suffix string) []string {
		rec := w.owner.do(http.MethodGet, spacePath(w.ownerPrivate, "/docs"+suffix), nil)
		expect(t, rec, http.StatusOK)
		var paths []string
		for _, d := range decode[Page](t, rec).Docs {
			paths = append(paths, d.Path)
		}
		return paths
	}
	if got := list(""); !slices.Equal(got, []string{asset, "wiki.md"}) {
		t.Fatalf("wiki lists %v", got)
	}
	if got := list("?collection=personal"); !slices.Equal(got, []string{upload, legacy}) {
		t.Fatalf("My Files lists %v", got)
	}
	rec := w.owner.do(http.MethodGet, spacePath(w.ownerPrivate, "/recent-documents"), nil)
	expect(t, rec, http.StatusOK)
	for _, d := range decode[RecentDocumentList](t, rec).Docs {
		if d.Path != asset && d.Path != "wiki.md" {
			t.Fatalf("recent documents included %q", d.Path)
		}
	}

	url := spacePath(w.ownerPrivate, "/docs/"+legacy+"?raw=true")
	rec = w.owner.do(http.MethodGet, url, nil)
	expect(t, rec, http.StatusOK)
	if got := rec.Body.String(); got != legacy {
		t.Fatalf("the existing raw URL serves %q", got)
	}
	expect(t, w.alice.do(http.MethodGet, url, nil), http.StatusNotFound)
	expect(t, w.alice.do(http.MethodGet, spacePath(w.ownerPrivate, "/docs?collection=personal"), nil), http.StatusNotFound)
	expect(t, w.owner.do(http.MethodGet, spacePath(w.team, "/docs?collection=personal"), nil), http.StatusNotFound)

	token := w.token()
	for _, denied := range []string{url, spacePath(w.ownerPrivate, "/docs?collection=personal")} {
		req := httptest.NewRequest(http.MethodGet, denied, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		w.e.h.ServeHTTP(rec, req)
		expect(t, rec, http.StatusNotFound)
	}

	expect(t, w.owner.do(http.MethodPut, spacePath(w.team, "/docs/"+legacy), map[string]string{"content": "wiki asset"}), http.StatusCreated)
	rec = w.owner.do(http.MethodGet, spacePath(w.team, "/docs"), nil)
	expect(t, rec, http.StatusOK)
	if docs := decode[Page](t, rec).Docs; len(docs) != 1 || docs[0].Path != legacy {
		t.Fatalf("shared wiki lost an asset: %+v", docs)
	}
}

package webui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

const builtPage = `<!doctype html><link rel="icon" href="/icons/icon.svg" type="image/svg+xml" />` +
	`<link rel="apple-touch-icon" href="/icons/apple-touch-icon.png" /><meta name="application-name" content="taskto.ai" />` +
	`<meta name="apple-mobile-web-app-title" content="taskto" /><title>taskto.ai</title><script src="/assets/a.js"></script>`

const builtManifest = `{"id":"/","name":"taskto.ai","short_name":"taskto","start_url":"/","scope":"/","display":"standalone","icons":[{"src":"/icons/icon-192.png"}]}`

func TestTheInstalledAppFollowsTheNameAndIconAndKeepsItsIdentity(t *testing.T) {
	brand := Brand{Name: "taskto.ai"}
	var failure error
	h, err := Branded(fstest.MapFS{"index.html": {Data: []byte(builtPage)}, "manifest.webmanifest": {Data: []byte(builtManifest)}},
		func(context.Context) (Brand, error) { return brand, failure })
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) (string, string) {
		t.Helper()
		rec := serve(t, h, http.MethodGet, path)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("GET %s: %d %v", path, rec.Code, rec.Header())
		}
		return rec.Body.String(), rec.Header().Get("ETag")
	}
	plain, plainTag := get("/w/1/home")
	if plain != builtPage {
		t.Fatalf("the built-in name changed the page: %s", plain)
	}
	for _, name := range []string{"Oak & Pine", `"><script>alert(1)</script>`, "A", "</title>$1${2}\\", "\u200fשלום\u200f", "Oak\r\nPine"} {
		brand = Brand{Name: name, IconURL: "/api/branding/icon/ONE"}
		page, tag := get("/w/1/home")
		if tag == plainTag || strings.Count(page, "<script") != 1 || strings.Count(page, "</title>") != 1 {
			t.Errorf("%q broke the page: %s", name, page)
		}
		for _, want := range []string{`href="/api/branding/icon/ONE?size=32" type="image/png"`, `<link rel="apple-touch-icon" href="/api/branding/icon/ONE?size=180"`} {
			if !strings.Contains(page, want) {
				t.Errorf("%q: no %s in %s", name, want, page)
			}
		}
		body, _ := get("/manifest.webmanifest")
		var m map[string]any
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if m["name"] != name || m["short_name"] != name || m["id"] != "/" || m["start_url"] != "/" || m["scope"] != "/" || len(m) != 7 {
			t.Errorf("%q: manifest %s", name, body)
		}
		if strings.Contains(body, "<") || !strings.Contains(body, "/api/branding/icon/ONE?size=512") || strings.Contains(body, "/icons/") {
			t.Errorf("%q: manifest %s", name, body)
		}
		if rec := serve(t, h, http.MethodGet, "/", "If-None-Match", plainTag); rec.Code != http.StatusOK {
			t.Errorf("%q: the page before the change is still current: %d", name, rec.Code)
		}
	}
	for path, want := range map[string]string{"/index.html?built": builtPage, "/manifest.webmanifest?built": builtManifest} {
		if body, _ := get(path); body != want {
			t.Errorf("%s isn't the build's own: %s", path, body)
		}
	}
	failure = errors.New("busy")
	if rec := serve(t, h, http.MethodGet, "/manifest.webmanifest"); rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "busy") {
		t.Errorf("an unread name answered with a manifest that renames the app: %d %s", rec.Code, rec.Body)
	}
	if page, _ := get("/"); page != builtPage {
		t.Errorf("the page needs the name to open: %s", page)
	}
	brand, failure = Brand{Name: "taskto.ai"}, nil
	if page, tag := get("/"); page != builtPage || tag != plainTag {
		t.Error("a reset didn't restore the page")
	}
	if body, _ := get("/manifest.webmanifest"); body != builtManifest {
		t.Error("a reset didn't restore the manifest")
	}
}

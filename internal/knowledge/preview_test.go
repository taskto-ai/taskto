package knowledge

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPreviewReadsPrivateVersionedAndUnversionedFiles(t *testing.T) {
	w := newWorld(t, Options{})
	for _, tt := range []struct {
		name, mediaType string
		versioned       bool
	}{
		{"attachments/2026-12-07/screenshot.png", "image/png", true},
		{"attachments/2026-12-07/clip.webm", "video/webm", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := spacePath(w.ownerPrivate, "/docs/"+tt.name)
			created := w.owner.do(http.MethodPut, path, rawBody("first content"))
			expect(t, created, http.StatusCreated)
			version := decode[Result](t, created).Doc.Version

			meta := w.owner.do(http.MethodGet, path+"?metadata=true", nil)
			expect(t, meta, http.StatusOK)
			reply := decode[DocReply](t, meta)
			if reply.Version != version || reply.Size != 13 || reply.Versioned != tt.versioned ||
				reply.Content != nil || reply.ContentBase64 != nil {
				t.Fatalf("metadata = %s", meta.Body)
			}
			expect(t, w.alice.do(http.MethodGet, path+"?metadata=true", nil), http.StatusNotFound)

			preview := path + "?raw=true&version=" + version
			rangeRead := func(cookie *http.Cookie) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, preview, nil)
				req.Header.Set("Range", "bytes=1-4")
				if cookie != nil {
					req.AddCookie(cookie)
				}
				rec := httptest.NewRecorder()
				w.e.h.ServeHTTP(rec, req)
				return rec
			}
			rec := rangeRead(w.owner.cookie)
			expect(t, rec, http.StatusPartialContent)
			if rec.Body.String() != "irst" || rec.Header().Get("Content-Range") != "bytes 1-4/13" ||
				rec.Header().Get("Content-Type") != tt.mediaType || rec.Header().Get("Cache-Control") != "no-store" ||
				rec.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" {
				t.Fatalf("range response = %s, headers %v", rec.Body, rec.Header())
			}
			expect(t, rangeRead(w.alice.cookie), http.StatusNotFound)
			expect(t, rangeRead(nil), http.StatusUnauthorized)

			expect(t, w.owner.do(http.MethodPut, path+"?base_version="+version, rawBody("replacement")), http.StatusOK)
			expectCode(t, rangeRead(w.owner.cookie), http.StatusConflict, "doc_changed", map[string]any{"path": tt.name})
		})
	}
}

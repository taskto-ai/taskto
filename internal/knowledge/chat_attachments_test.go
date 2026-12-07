package knowledge

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/quota"
)

const chatFile = "/docs/attachments/2026-12-06/report.pdf"

func TestAChatAttachmentIsACreateThatNeverReplaces(t *testing.T) {
	w := newWorld(t, Options{})
	url := spacePath(w.ownerPrivate, chatFile)

	expect(t, w.owner.do(http.MethodPut, url, rawBody("first bytes")), http.StatusCreated)
	expectCode(t, w.owner.do(http.MethodPut, url, rawBody("second bytes")), http.StatusConflict, "doc_exists",
		map[string]any{"path": "attachments/2026-12-06/report.pdf"})

	got := w.owner.do(http.MethodGet, url+"?raw=true", nil)
	expect(t, got, http.StatusOK)
	if got.Body.String() != "first bytes" {
		t.Fatalf("the file holds %q after a second create, want the first bytes", got.Body.String())
	}
}

func TestAChatAttachmentOverTheSizeLimitIsRefusedAndNothingIsStored(t *testing.T) {
	w := newWorld(t, Options{MaxFileSize: 100})
	url := spacePath(w.ownerPrivate, chatFile)

	expectCode(t, w.owner.do(http.MethodPut, url, rawBody(strings.Repeat("x", 200))), http.StatusRequestEntityTooLarge,
		"file_too_large", map[string]any{"path": "attachments/2026-12-06/report.pdf", "max": float64(100)})
	expect(t, w.owner.do(http.MethodGet, url, nil), http.StatusNotFound)
	expect(t, w.owner.do(http.MethodPut, url, rawBody(strings.Repeat("x", 100))), http.StatusCreated)
}

func TestAChatAttachmentOverThePrivateSpacesQuotaIsA507AndNothingIsStored(t *testing.T) {
	w := newWorld(t, Options{})
	w.e.store.SetQuota(func(sp access.Space, _ int64) (func(), error) {
		if sp.ID == w.ownerPrivate.ID {
			return nil, &quota.Error{Scope: quota.ScopeUser, Limit: 1 << 20, Used: 1 << 20}
		}
		return func() {}, nil
	})
	url := spacePath(w.ownerPrivate, chatFile)

	rec := w.owner.do(http.MethodPut, url, rawBody("bytes"))
	expect(t, rec, http.StatusInsufficientStorage)
	if !strings.Contains(rec.Body.String(), `"code":"quota_user"`) {
		t.Fatalf("body %s, want code quota_user", rec.Body.String())
	}
	expect(t, w.owner.do(http.MethodGet, url, nil), http.StatusNotFound)
	expect(t, w.alice.do(http.MethodPut, spacePath(w.alicePrivate, chatFile), rawBody("bytes")), http.StatusCreated)
}

func TestAChatAttachmentGoesOnlyWhereThePersonMayWrite(t *testing.T) {
	w := newWorld(t, Options{})
	tests := []struct {
		name   string
		u      *user
		sp     access.Space
		status int
	}{
		{"another person's private space", w.alice, w.ownerPrivate, http.StatusNotFound},
		{"an admin in someone's private space", w.owner, w.alicePrivate, http.StatusNotFound},
		{"a former member's private space", w.stranger, w.strangerPrivate, http.StatusNotFound},
		{"a shared space they only read", w.bob, w.team, http.StatusForbidden},
		{"a shared space they are not in", w.mallory, w.team, http.StatusNotFound},
		{"an archived shared space", w.owner, w.old, http.StatusForbidden},
		{"a shared space they edit", w.alice, w.team, http.StatusCreated},
		{"their own private space", w.alice, w.alicePrivate, http.StatusCreated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := tt.u.do(http.MethodPut, spacePath(tt.sp, chatFile), rawBody("bytes"))
			expect(t, rec, tt.status)
			if tt.status == http.StatusForbidden && !strings.Contains(rec.Body.String(), `"code":"space_read_only"`) &&
				!strings.Contains(rec.Body.String(), `"code":"space_archived"`) {
				t.Fatalf("body %s, want space_read_only or space_archived", rec.Body.String())
			}
		})
	}
	expect(t, w.owner.do(http.MethodGet, spacePath(w.ownerPrivate, chatFile), nil), http.StatusNotFound)
}

func TestARawPutNeedsItsMediaTypeAndTheSessionsOrigin(t *testing.T) {
	w := newWorld(t, Options{})
	url := spacePath(w.ownerPrivate, chatFile)

	notRaw := httptest.NewRequest(http.MethodPut, url, strings.NewReader("bytes"))
	notRaw.Header.Set("Content-Type", "text/plain")
	notRaw.Header.Set("Sec-Fetch-Site", "same-origin")
	notRaw.AddCookie(w.owner.cookie)
	rec := httptest.NewRecorder()
	w.e.h.ServeHTTP(rec, notRaw)
	if rec.Code < 400 || rec.Code >= 500 {
		t.Fatalf("a PUT as text/plain = %d %s, want a refusal", rec.Code, rec.Body.String())
	}

	crossSite := httptest.NewRequest(http.MethodPut, url, strings.NewReader("bytes"))
	crossSite.Header.Set("Content-Type", "application/octet-stream")
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	crossSite.AddCookie(w.owner.cookie)
	rec = httptest.NewRecorder()
	w.e.h.ServeHTTP(rec, crossSite)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a cross-site PUT = %d %s, want 403", rec.Code, rec.Body.String())
	}
	expect(t, w.owner.do(http.MethodGet, url, nil), http.StatusNotFound)
}

func TestOnlyTheOwnersExistingFileInTheirPrivateSpaceCountsAsTheirs(t *testing.T) {
	w := newWorld(t, Options{})
	expect(t, w.owner.do(http.MethodPut, spacePath(w.ownerPrivate, chatFile), rawBody("bytes")), http.StatusCreated)
	expect(t, w.owner.do(http.MethodPut, spacePath(w.team, chatFile), rawBody("bytes")), http.StatusCreated)
	name := "attachments/2026-12-06/report.pdf"
	own := func(u *user, ws int64, space access.Space, name string) bool {
		return w.e.store.IsOwnPrivateFile(ctx, w.e.spaces, ws, u.id, space.ID, name)
	}

	if !own(w.owner, w.ws, w.ownerPrivate, name) {
		t.Fatal("the owner's own file in their private space is refused")
	}
	for label, got := range map[string]bool{
		"a missing file":                 own(w.owner, w.ws, w.ownerPrivate, "attachments/2026-12-06/none.pdf"),
		"a folder":                       own(w.owner, w.ws, w.ownerPrivate, "attachments/2026-12-06"),
		"another person's private space": own(w.alice, w.ws, w.ownerPrivate, name),
		"a shared space":                 own(w.owner, w.ws, w.team, name),
		"another workspace":              own(w.owner, w.ws+1, w.ownerPrivate, name),
		"a path outside the root":        own(w.owner, w.ws, w.ownerPrivate, "../"+name),
		"a space of someone who left":    own(w.stranger, w.ws, w.strangerPrivate, name),
	} {
		if got {
			t.Errorf("%s is accepted as the person's own file", label)
		}
	}
}

func TestARawReadNamesAnImagesTypeSoABrowserShowsItAndAnythingElseStaysOctetStream(t *testing.T) {
	cases := map[string]string{
		"a.png": "image/png", "a.JPG": "image/jpeg", "a.jpeg": "image/jpeg", "a.gif": "image/gif",
		"a.webp": "image/webp", "a.avif": "image/avif", "a.mp4": "video/mp4",
		"a.svg": "application/octet-stream", "a.html": "application/octet-stream", "a.pdf": "application/octet-stream",
		"png": "application/octet-stream",
	}
	for name, want := range cases {
		if got := RawType(name); got != want {
			t.Errorf("RawType(%q) = %q, want %q", name, got, want)
		}
	}
}
||||||| parent of e99cf2dab (test: an owner's own image is read as an image, nobody else's)


func TestOnlyTheOwnersOwnImageInTheirPrivateSpaceIsReadAsAnImage(t *testing.T) {
	w := newWorld(t, Options{})
	png := "\x89PNG\r\n\x1a\n\x00\x00"
	name := "attachments/2026-12-06/shot.png"
	for _, sp := range []access.Space{w.ownerPrivate, w.team} {
		expect(t, w.owner.do(http.MethodPut, spacePath(sp, "/docs/"+name), rawBody(png)), http.StatusCreated)
	}
	expect(t, w.owner.do(http.MethodPut, spacePath(w.ownerPrivate, "/docs/attachments/2026-12-06/fake.png"), rawBody("not an image")), http.StatusCreated)
	read := func(u *user, ws int64, space access.Space, name string) (Image, bool) {
		return w.e.store.OwnPrivateImage(ctx, w.e.spaces, ws, u.id, space.ID, name)
	}

	img, ok := read(w.owner, w.ws, w.ownerPrivate, name)
	if !ok || img.MIME != "image/png" || string(img.Data) != png {
		t.Fatalf("the owner's own image = %q %q %v", img.MIME, img.Data, ok)
	}
	for label, got := range map[string]bool{
		"another person's private space": func() bool { _, ok := read(w.alice, w.ws, w.ownerPrivate, name); return ok }(),
		"a shared space":                 func() bool { _, ok := read(w.owner, w.ws, w.team, name); return ok }(),
		"another workspace":              func() bool { _, ok := read(w.owner, w.ws+1, w.ownerPrivate, name); return ok }(),
		"a file that is not an image": func() bool {
			_, ok := read(w.owner, w.ws, w.ownerPrivate, "attachments/2026-12-06/fake.png")
			return ok
		}(),
		"a missing file": func() bool { _, ok := read(w.owner, w.ws, w.ownerPrivate, "attachments/none.png"); return ok }(),
	} {
		if got {
			t.Errorf("%s is read as the person's own image", label)
		}
	}
}

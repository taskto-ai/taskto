package apps

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/galleryreview"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/serverkey"
)

func TestGalleryReviewIsConfirmedPrivateAndSeparateFromSigning(t *testing.T) {
	w := newWorld(t)
	a := w.aliceApp
	path := appPath(w.alicePrivate, a.ID, "")
	reviews := fmt.Sprintf("/api/workspaces/%d/gallery-reviews", w.ws)
	list := func(u *user) []GalleryReview {
		t.Helper()
		rec := u.do(http.MethodGet, reviews, nil)
		expect(t, rec, http.StatusOK)
		result := decode[GalleryReviews](t, rec)
		nonnull.Require(t, result)
		return result.Reviews
	}
	preview := func() GallerySubmission {
		rec := w.alice.do(http.MethodGet, path+"/gallery-submission-preview", nil)
		expect(t, rec, http.StatusOK)
		return decode[GallerySubmission](t, rec)
	}
	before := w.view(w.alice, w.alicePrivate, a)
	p := preview()
	if p.Revision == "" || p.Package == nil || p.Package.Version != 1 || len(p.Package.Images) == 0 {
		t.Fatal("incomplete preview")
	}
	body := map[string]any{"revision": p.Revision, "confirm": true}
	send := func(u *user, status int) {
		t.Helper()
		expect(t, u.do(http.MethodPost, path+"/gallery-submissions", body), status)
	}
	send(w.bob, http.StatusNotFound)
	send(w.owner, http.StatusNotFound)
	body["template"] = "secret"
	send(w.alice, http.StatusBadRequest)
	delete(body, "template")
	body["confirm"] = false
	send(w.alice, http.StatusConflict)
	body["confirm"] = true
	if len(list(w.owner)) != 0 {
		t.Fatal("sent before confirmation")
	}
	send(w.alice, http.StatusNoContent)
	send(w.alice, http.StatusConflict)
	if !preview().Pending || len(list(w.bob)) != 0 || !list(w.alice)[0].Mine {
		t.Fatal("wrong visibility")
	}
	expect(t, w.stranger.do(http.MethodGet, reviews, nil), http.StatusNotFound)
	queue := list(w.owner)
	item := queue[0]
	if item.Mine || item.State != "pending" || item.Submission.Template != p.Template || !reflect.DeepEqual(item.Submission.Package, p.Package) {
		t.Fatalf("unexpected review: %+v", item)
	}
	review := fmt.Sprintf("%s/%d", reviews, item.ID)
	decision := map[string]any{"state": "approved", "message": "Ready"}
	expect(t, w.bob.do(http.MethodPost, review, decision), http.StatusForbidden)
	expect(t, w.owner.do(http.MethodPost, review, decision), http.StatusBadRequest)
	expect(t, w.owner.do(http.MethodGet, review+"/package", nil), http.StatusNotFound)
	decision["checked"] = true
	count := func(table string) int {
		var n int
		if err := w.e.db.QueryRow(table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const events = "SELECT count(*) FROM audit_events WHERE action='gallery_reviewed'"
	const notices = "SELECT count(*) FROM notifications WHERE kind='gallery_reviewed'"
	if count(events) != 0 || count(notices) != 0 {
		t.Fatal("refusal had side effects")
	}
	expect(t, w.owner.do(http.MethodPost, review, decision), http.StatusNoContent)
	expect(t, w.owner.do(http.MethodPost, review, decision), http.StatusNotFound)
	if count(events) != 1 || count(notices) != 1 || count("SELECT count(*) FROM gallery_apps") != 0 {
		t.Fatal("expected audit and inbox only")
	}
	if got := list(w.alice)[0]; got.Message != "Ready" || got.State != "approved" {
		t.Fatal("feedback missing")
	}
	expect(t, w.alice.do(http.MethodGet, review+"/package", nil), http.StatusForbidden)
	download := w.owner.do(http.MethodGet, review+"/package", nil)
	expect(t, download, http.StatusOK)
	checkArchive(t, download.Body.Bytes(), p)
	if !reflect.DeepEqual(before, w.view(w.alice, w.alicePrivate, a)) {
		t.Fatal("changed the original")
	}
	next := preview()
	if next.Package.ID != p.Package.ID || next.Package.Version != 2 {
		t.Fatal("bad version")
	}
	send(w.alice, http.StatusConflict)
	body["revision"] = next.Revision
	send(w.alice, http.StatusNoContent)
	second := fmt.Sprintf("%s/%d", reviews, list(w.owner)[0].ID)
	decision["state"] = "refused"
	decision["message"] = "Please simplify"
	expect(t, w.owner.do(http.MethodPost, second, decision), http.StatusNoContent)
	expect(t, w.owner.do(http.MethodGet, second+"/package", nil), http.StatusNotFound)
	if got := list(w.alice)[0]; got.Message != "Please simplify" || got.State != "refused" || count(notices) != 2 {
		t.Fatal("missing refusal")
	}
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := notifications.New(t.Context(), w.e.db, access.New(w.e.db, w.e.accounts), notifications.Options{Key: key})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	svc.Routes(mux, w.e.accounts)
	w.e.h = auth.CSRF(mux)
	id := count("SELECT max(id) FROM notifications WHERE kind='gallery_reviewed'")
	inbox := fmt.Sprintf("/api/me/notifications/%d", id)
	notice := decode[notifications.Item](t, w.alice.do(http.MethodGet, inbox, nil))
	if notice.Kind != "gallery_reviewed" || notice.Target.Section != "apps" || notice.Target.Item != "templates" || len(notice.Params) > 0 {
		t.Fatalf("notice %+v", notice)
	}
	if _, err := w.e.db.Exec("DELETE FROM gallery_reviews"); err != nil {
		t.Fatal(err)
	}
	if got := decode[notifications.Item](t, w.alice.do(http.MethodGet, inbox, nil)); got.Kind != notifications.KindChanged {
		t.Fatal("stale notice")
	}
}

func checkArchive(t *testing.T, data []byte, p GallerySubmission) {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, entry := range z.File {
		f, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		files[entry.Name] = string(raw)
		for _, v := range []string{"alice-secret", "Alice", "amount", "Expense tracker", "add_expense", "node_modules", ".env", "@", "private_code", "BEGIN CERTIFICATE", "<script"} {
			if strings.Contains(string(raw), v) {
				t.Fatalf("leaked %s", v)
			}
		}
	}
	var manifest struct {
		Path   string
		SHA256 string
		Size   int
	}
	if err := json.Unmarshal([]byte(files["entry.json"]), &manifest); err != nil {
		t.Fatal(err)
	}
	if len(files) != 4 || files["entry.json"] != p.Package.Entry || files[manifest.Path] != p.Template || manifest.Size != len(p.Template) || manifest.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(p.Template))) || files["INSTALL.txt"] != p.Package.Guide || base64.StdEncoding.EncodeToString([]byte(files["preview-1.svg"])) != p.Package.Images[0] {
		t.Fatal("archive differed from reviewed materials")
	}
	if _, err := ParseTemplate([]byte(p.Template)); err != nil {
		t.Fatal(err)
	}
}

func TestGalleryReviewStaleDraftSelfApprovalAndNotificationFailure(t *testing.T) {
	w := newWorld(t)
	a := w.sharedApp
	path := appPath(w.shared, a.ID, "")
	preview := func() string {
		return decode[GallerySubmission](t, w.alice.do(http.MethodGet, path+"/gallery-submission-preview", nil)).Revision
	}
	body := map[string]any{"confirm": true, "revision": preview()}
	name := "Different"
	expect(t, w.alice.do(http.MethodPatch, path, Changes{Version: a.Version, Name: &name}), http.StatusOK)
	expect(t, w.alice.do(http.MethodPost, path+"/gallery-submissions", body), http.StatusConflict)
	body["revision"] = preview()
	expect(t, w.alice.do(http.MethodPost, path+"/gallery-submissions", body), http.StatusNoContent)
	if _, err := w.e.db.Exec(`UPDATE memberships SET role='admin' WHERE user_id=?`, w.alice.id); err != nil {
		t.Fatal(err)
	}
	review := fmt.Sprintf("/api/workspaces/%d/gallery-reviews/1", w.ws)
	decision := map[string]any{"state": "approved", "message": "OK", "checked": true}
	expect(t, w.alice.do(http.MethodPost, review, decision), http.StatusNotFound)
	if _, err := w.e.db.Exec(`CREATE TRIGGER refuse_notice BEFORE INSERT ON notifications BEGIN SELECT RAISE(ABORT,'no'); END`); err != nil {
		t.Fatal(err)
	}
	expect(t, w.owner.do(http.MethodPost, review, decision), http.StatusInternalServerError)
	var state string
	if err := w.e.db.QueryRow("SELECT state FROM gallery_reviews").Scan(&state); err != nil || state != "pending" {
		t.Fatal("partial review")
	}
}

func TestGalleryReviewPendingLimitCoversEveryAppOfTheAuthor(t *testing.T) {
	w := newWorld(t)
	reviews := fmt.Sprintf("/api/workspaces/%d/gallery-reviews", w.ws)
	submit := func(a App, status int) {
		t.Helper()
		path := appPath(w.alicePrivate, a.ID, "")
		p := decode[GallerySubmission](t, w.alice.do(http.MethodGet, path+"/gallery-submission-preview", nil))
		rec := w.alice.do(http.MethodPost, path+"/gallery-submissions", map[string]any{"revision": p.Revision, "confirm": true})
		expect(t, rec, status)
		if status == http.StatusConflict {
			if got := decode[struct {
				Code   string
				Params map[string]any
			}](t, rec); got.Code != "gallery_reviews_full" || got.Params["max"] != float64(galleryreview.MaxPending) {
				t.Fatalf("wrong refusal %+v", got)
			}
		}
	}
	submit(w.aliceApp, http.StatusNoContent)
	for i := 1; i < galleryreview.MaxPending; i++ {
		submit(w.create(w.alice, w.alicePrivate, fmt.Sprintf("Expenses %d", i)), http.StatusNoContent)
	}
	extra := w.create(w.alice, w.alicePrivate, "One too many")
	submit(extra, http.StatusConflict)
	var pending int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM gallery_reviews WHERE author=?`, w.alice.id).Scan(&pending); err != nil || pending != galleryreview.MaxPending {
		t.Fatalf("pending %d %v", pending, err)
	}
	queue := decode[GalleryReviews](t, w.owner.do(http.MethodGet, reviews, nil)).Reviews
	decision := map[string]any{"state": "refused", "message": "No"}
	expect(t, w.owner.do(http.MethodPost, fmt.Sprintf("%s/%d", reviews, queue[0].ID), decision), http.StatusNoContent)
	submit(extra, http.StatusNoContent)
}

func TestGalleryReviewPendingLimitCountsSkillSubmissionsToo(t *testing.T) {
	w := newWorld(t)
	for i := range 2 {
		if _, err := w.e.db.Exec(`INSERT INTO gallery_reviews(workspace_id,author,kind,source_id,version,package) VALUES(?,?,'skill',?,1,'{}')`, w.ws, w.alice.id, 700+i); err != nil {
			t.Fatal(err)
		}
	}
	submit := func(a App, status int) {
		t.Helper()
		path := appPath(w.alicePrivate, a.ID, "")
		p := decode[GallerySubmission](t, w.alice.do(http.MethodGet, path+"/gallery-submission-preview", nil))
		rec := w.alice.do(http.MethodPost, path+"/gallery-submissions", map[string]any{"revision": p.Revision, "confirm": true})
		expect(t, rec, status)
		if status == http.StatusConflict {
			if got := decode[struct{ Code string }](t, rec); got.Code != "gallery_reviews_full" {
				t.Fatalf("wrong refusal %+v", got)
			}
		}
	}
	submit(w.aliceApp, http.StatusNoContent)
	for i := 1; i < galleryreview.MaxPending-2; i++ {
		submit(w.create(w.alice, w.alicePrivate, fmt.Sprintf("Expenses %d", i)), http.StatusNoContent)
	}
	submit(w.create(w.alice, w.alicePrivate, "One too many"), http.StatusConflict)
	var apps, skills int
	if err := w.e.db.QueryRow(`SELECT count(*) FILTER (WHERE kind='app'),count(*) FILTER (WHERE kind='skill') FROM gallery_reviews WHERE author=?`, w.alice.id).Scan(&apps, &skills); err != nil || apps != 3 || skills != 2 {
		t.Fatalf("apps %d skills %d %v", apps, skills, err)
	}
}

func TestGalleryFormPreviewHasNoWords(t *testing.T) {
	for _, src := range formImages([]Field{{Type: TypeString, Required: true}, {Type: TypeChoice}}) {
		raw, err := base64.StdEncoding.DecodeString(src)
		if err != nil {
			t.Fatal(err)
		}
		for _, word := range []string{"Entry form", "Field", "Save", "Text", "Number"} {
			if strings.Contains(string(raw), word) {
				t.Fatalf("English text %q in the picture", word)
			}
		}
	}
}

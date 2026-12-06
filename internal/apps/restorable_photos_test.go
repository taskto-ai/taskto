package apps

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

type deletedPhotos struct {
	w          *world
	s          access.Space
	a          App
	alices     string
	owners     string
	alicesRow  int64
	ownersRow  int64
	picture    []byte
	carol      *user
	spaceOwner *user
}

func newDeletedPhotos(t *testing.T) *deletedPhotos {
	t.Helper()
	w := newWorld(t)
	s := w.shared
	a := w.createPhotos(w.alice, s, "Photos")
	carol := w.mallory
	w.e.addMember(w.owner, s, carol, access.RoleEditor)
	w.mustSetRoles(w.alice, s, a,
		grant(w.owner.id, access.AppUser),
		grant(w.alice.id, access.AppRoles...),
		grant(w.bob.id, access.AppDataManager),
		fallback(access.AppReader))
	d := &deletedPhotos{w: w, s: s, a: a, picture: testPNG(t, 40, 30), carol: carol, spaceOwner: w.owner}
	d.alices = w.upload(w.alice, s, a, "photos", d.picture, 4096)
	d.alicesRow = w.recordWith(w.alice, s, a, d.alices)
	d.owners = w.upload(w.owner, s, a, "photos", d.picture, 4096)
	d.ownersRow = w.recordWith(w.owner, s, a, d.owners)
	d.remove(d.alicesRow)
	d.remove(d.ownersRow)
	return d
}

func (d *deletedPhotos) remove(row int64) {
	d.w.e.t.Helper()
	expect(d.w.e.t, d.w.alice.do(http.MethodPost, appPath(d.s, d.a.ID, "/actions"), ClientAction{
		Name: "remove_note", SurfaceID: SurfaceID(d.a.ID), Context: map[string]any{"id": row}}), http.StatusOK)
}

func (d *deletedPhotos) redelete(row int64) {
	d.w.e.t.Helper()
	if _, err := d.w.e.db.Exec(`UPDATE app_rows SET deleted_at = '2026-01-01T00:00:00.000Z' WHERE id = ? AND app_id = ?`, row, d.a.ID); err != nil {
		d.w.e.t.Fatal(err)
	}
}

func TestADeletedRecordsFilesAreServedExactlyToThoseWhoMayRestoreIt(t *testing.T) {
	d := newDeletedPhotos(t)
	w := d.w
	missing := strings.Repeat("ef", 16)
	type who struct {
		name string
		u    *user
		sp   access.Space
	}
	people := []who{
		{"data manager", w.alice, d.s},
		{"user", w.owner, d.s},
		{"data manager in a read-only space role", w.bob, d.s},
		{"reader", d.carol, d.s},
		{"another workspace's member", w.stranger, d.s},
	}
	rows := []struct {
		name string
		row  int64
		id   string
		want map[string]bool
	}{
		{"the data manager's own record", d.alicesRow, d.alices, map[string]bool{"data manager": true}},
		{"the user's own record", d.ownersRow, d.owners, map[string]bool{"data manager": true, "user": true}},
	}
	for _, r := range rows {
		for _, p := range people {
			for _, thumb := range []bool{false, true} {
				name := fmt.Sprintf("%s / %s / thumb=%v", r.name, p.name, thumb)
				got := w.fetch(p.u, p.sp, d.a, r.id, thumb)
				if r.want[p.name] {
					if got.Code != http.StatusOK || got.Body.Len() == 0 {
						t.Fatalf("%s: %d", name, got.Code)
					}
					continue
				}
				expect(t, got, http.StatusNotFound)
				none := w.fetch(p.u, p.sp, d.a, missing, thumb)
				if got.Body.String() != none.Body.String() {
					t.Fatalf("%s: refusal %q, missing %q", name, got.Body, none.Body)
				}
			}
			served := w.fetch(p.u, p.sp, d.a, r.id, false).Code == http.StatusOK
			restored := w.restore(p.u, d.s, d.a, r.row, nil).Code == http.StatusOK
			if served != restored {
				t.Fatalf("%s / %s: file served %v, restore allowed %v", r.name, p.name, served, restored)
			}
			d.redelete(r.row)
			h := w.history(p.u, d.s, d.a, r.row)
			if p.u == w.stranger {
				expect(t, h, http.StatusNotFound)
				continue
			}
			if p.name == "reader" || p.name == "data manager in a read-only space role" || r.want[p.name] {
				expect(t, h, http.StatusOK)
				if got := decode[History](t, h).Restorable; got != served {
					t.Fatalf("%s / %s: restorable %v, file served %v", r.name, p.name, got, served)
				}
			}
		}
	}
	for _, id := range []string{d.alices, d.owners} {
		expect(t, w.fetch(d.carol, d.s, d.a, id, false), http.StatusNotFound)
	}
	expect(t, w.restore(w.alice, d.s, d.a, d.alicesRow, nil), http.StatusOK)
	expect(t, w.fetch(d.carol, d.s, d.a, d.alices, false), http.StatusOK)
	expect(t, w.fetch(w.owner, d.s, d.a, d.alices, false), http.StatusNotFound)
	h := decode[History](t, w.history(w.alice, d.s, d.a, d.alicesRow))
	if h.Restorable {
		t.Fatal("a live record is reported restorable")
	}
}

func TestAReadersLiveRecordsPhotosStayReadableAndOnlyDeletionHidesThem(t *testing.T) {
	d := newDeletedPhotos(t)
	w := d.w
	expect(t, w.restore(w.alice, d.s, d.a, d.alicesRow, nil), http.StatusOK)
	for _, u := range []*user{w.alice, w.bob, d.carol} {
		expect(t, w.fetch(u, d.s, d.a, d.alices, false), http.StatusOK)
	}
	expect(t, w.fetch(w.owner, d.s, d.a, d.alices, false), http.StatusNotFound)
	expect(t, w.fetch(w.stranger, d.s, d.a, d.alices, false), http.StatusNotFound)
}

func TestAPurgedRecordsFilesAreReadByNobody(t *testing.T) {
	d := newDeletedPhotos(t)
	w := d.w
	w.at(day(91))
	if n := w.purge(); n != 2 {
		t.Fatalf("purged %d", n)
	}
	for _, u := range []*user{w.alice, w.owner, w.bob, d.carol, w.stranger} {
		for _, id := range []string{d.alices, d.owners} {
			for _, thumb := range []bool{false, true} {
				expect(t, w.fetch(u, d.s, d.a, id, thumb), http.StatusNotFound)
			}
		}
	}
	if len(w.files(d.s, d.a)) == 0 {
		t.Fatal("the bytes were removed with the row: this test needs them still on disk")
	}
}

func TestAMemberWithNoRoleAndAnArchivedSpaceReadNoFileOfADeletedRecord(t *testing.T) {
	d := newDeletedPhotos(t)
	w := d.w
	expect(t, w.fetch(w.alice, d.s, d.a, d.alices, false), http.StatusOK)
	w.mustSetRoles(w.alice, d.s, d.a, grant(w.alice.id, access.AppRoles...))
	expect(t, w.fetch(d.carol, d.s, d.a, d.alices, false), http.StatusNotFound)
	expect(t, w.fetch(w.owner, d.s, d.a, d.owners, false), http.StatusNotFound)
	expect(t, w.fetch(w.alice, d.s, d.a, d.alices, false), http.StatusOK)

	expect(t, w.owner.do(http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/spaces/%d", w.ws, d.s.ID), map[string]bool{"archived": true}), http.StatusOK)
	expect(t, w.restore(w.alice, d.s, d.a, d.alicesRow, nil), http.StatusForbidden)
	expect(t, w.fetch(w.alice, d.s, d.a, d.alices, false), http.StatusNotFound)
	expect(t, w.fetch(w.alice, d.s, d.a, d.alices, true), http.StatusNotFound)
}

func TestAnAttachmentOfAnotherAppIsRefusedToARestorerOfThisOne(t *testing.T) {
	d := newDeletedPhotos(t)
	w := d.w
	other := w.createPhotos(w.alice, d.s, "Other")
	expect(t, w.fetch(w.alice, d.s, other, d.alices, false), http.StatusNotFound)
	expect(t, w.fetch(w.alice, w.alicePrivate, d.a, d.alices, false), http.StatusNotFound)
}

func TestARestorersFilesStayReadableWhenRestoringWouldBeRefusedForTheData(t *testing.T) {
	d := newDeletedPhotos(t)
	w := d.w
	tx, err := w.e.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxRows; i++ {
		if _, err := tx.Exec(`INSERT INTO app_rows (app_id, data, created_by) VALUES (?, '{"title":"x"}', ?)`, d.a.ID, w.alice.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	rec := w.restore(w.alice, d.s, d.a, d.alicesRow, nil)
	expect(t, rec, http.StatusConflict)
	if decode[conflictReply](t, rec).Code != "app_full" {
		t.Fatalf("restore: %s", rec.Body)
	}
	expect(t, w.fetch(w.alice, d.s, d.a, d.alices, false), http.StatusOK)
	if !decode[History](t, w.history(w.alice, d.s, d.a, d.alicesRow)).Restorable {
		t.Fatal("who may restore is not what makes room")
	}
}

func TestARefusedReadOfADeletedFileNeverReachesTheStoredDefinition(t *testing.T) {
	d := newDeletedPhotos(t)
	w := d.w
	if _, err := w.e.db.Exec(`UPDATE apps SET definition = '[]' WHERE id = ?`, d.a.ID); err != nil {
		t.Fatal(err)
	}
	missing := strings.Repeat("ef", 16)
	for _, thumb := range []bool{false, true} {
		gone := w.fetch(w.alice, d.s, d.a, missing, thumb)
		expect(t, gone, http.StatusNotFound)
		expect(t, w.fetch(w.stranger, d.s, d.a, d.alices, thumb), http.StatusNotFound)
		for _, u := range []*user{w.owner, d.carol, w.bob} {
			got := w.fetch(u, d.s, d.a, d.alices, thumb)
			expect(t, got, http.StatusNotFound)
			if got.Body.String() != gone.Body.String() {
				t.Fatalf("refusal %q, missing %q", got.Body, gone.Body)
			}
		}
		if got := w.fetch(w.alice, d.s, d.a, d.alices, thumb); got.Code == http.StatusOK {
			t.Fatal("a broken definition still served the file to the restorer")
		}
	}
}

func TestAPreviouslyIssuedValidatorOrRangeOpensNothingAfterTheRightIsGone(t *testing.T) {
	d := newDeletedPhotos(t)
	w := d.w
	first := w.fetch(w.alice, d.s, d.a, d.alices, false)
	expect(t, first, http.StatusOK)
	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("no ETag")
	}
	w.mustSetRoles(w.alice, d.s, d.a, grant(w.owner.id, access.AppUser), grant(w.alice.id, access.AppBuilder, access.AppReader), fallback(access.AppReader))
	for _, header := range []map[string]string{{"If-None-Match": etag}, {"Range": "bytes=0-9"}} {
		for _, thumb := range []bool{false, true} {
			suffix := ""
			if thumb {
				suffix = "/thumbnail"
			}
			r := httptest.NewRequest(http.MethodGet, appPath(d.s, d.a.ID, "/attachments/"+d.alices+suffix), nil)
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			r.AddCookie(w.alice.cookie)
			for k, v := range header {
				r.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			w.e.h.ServeHTTP(rec, r)
			expect(t, rec, http.StatusNotFound)
			if rec.Header().Get("ETag") != "" || rec.Header().Get("Content-Range") != "" || strings.Contains(rec.Header().Get("Content-Type"), "image/") {
				t.Fatalf("a refusal carried file headers: %v", rec.Header())
			}
		}
	}
}

func TestAFileIsDecidedAgainAfterItIsOpenedAndReleasesNothingIfTheRightWentMeanwhile(t *testing.T) {
	cases := []struct {
		name  string
		setup func(d *deletedPhotos)
		who   func(d *deletedPhotos) *user
		do    func(d *deletedPhotos)
		want  int
	}{
		{"the record was purged with its bytes still on disk",
			func(d *deletedPhotos) {},
			func(d *deletedPhotos) *user { return d.w.alice },
			func(d *deletedPhotos) {
				d.w.at(day(91))
				d.w.purge()
			}, http.StatusNotFound},
		{"the person's right to restore was withdrawn",
			func(d *deletedPhotos) {},
			func(d *deletedPhotos) *user { return d.w.alice },
			func(d *deletedPhotos) {
				d.w.mustSetRoles(d.w.alice, d.s, d.a, grant(d.w.owner.id, access.AppUser), grant(d.w.alice.id, access.AppBuilder, access.AppReader), fallback(access.AppReader))
			}, http.StatusNotFound},
		{"the record was restored, so the live rule applies",
			func(d *deletedPhotos) {},
			func(d *deletedPhotos) *user { return d.w.alice },
			func(d *deletedPhotos) {
				expect(d.w.e.t, d.w.restore(d.w.alice, d.s, d.a, d.alicesRow, nil), http.StatusOK)
			}, http.StatusOK},
		{"a reader passed the live check and the record was deleted meanwhile",
			func(d *deletedPhotos) {
				expect(d.w.e.t, d.w.restore(d.w.alice, d.s, d.a, d.alicesRow, nil), http.StatusOK)
			},
			func(d *deletedPhotos) *user { return d.carol },
			func(d *deletedPhotos) { d.remove(d.alicesRow) }, http.StatusNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := newDeletedPhotos(t)
			c.setup(d)
			opened := 0
			d.w.e.s.afterFileOpened = func() {
				opened++
				d.w.e.s.afterFileOpened = nil
				c.do(d)
			}
			got := d.w.fetch(c.who(d), d.s, d.a, d.alices, false)
			if opened != 1 {
				t.Fatalf("the hook ran %d times", opened)
			}
			expect(t, got, c.want)
			if c.want == http.StatusNotFound && strings.Contains(got.Header().Get("Content-Type"), "image/") {
				t.Fatalf("a refusal carried the file: %v", got.Header())
			}
		})
	}
}

func TestAPurgeLandingWhileTheSecondDecisionRunsReleasesNothing(t *testing.T) {
	d := newDeletedPhotos(t)
	decided := 0
	d.w.e.s.afterRowDecided = func() {
		decided++
		if decided != 2 {
			return
		}
		d.w.at(day(91))
		d.w.purge()
	}
	got := d.w.fetch(d.w.alice, d.s, d.a, d.alices, false)
	if decided != 2 {
		t.Fatalf("the decision was made %d times", decided)
	}
	expect(t, got, http.StatusNotFound)
	if strings.Contains(got.Header().Get("Content-Type"), "image/") {
		t.Fatalf("a refusal carried the file: %v", got.Header())
	}
	if len(d.w.files(d.s, d.a)) == 0 {
		t.Fatal("the bytes were removed with the row: this test needs them still on disk")
	}
}

func TestAnAppThatIsUnpublishedOrArchivedServesNoFileOfADeletedRecord(t *testing.T) {
	cases := map[string]string{
		"never published": `UPDATE apps SET live_release = NULL WHERE id = ?`,
		"archived":        `UPDATE apps SET archived_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`,
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			d := newDeletedPhotos(t)
			w := d.w
			expect(t, w.fetch(w.alice, d.s, d.a, d.alices, false), http.StatusOK)
			if _, err := w.e.db.Exec(change, d.a.ID); err != nil {
				t.Fatal(err)
			}
			for _, thumb := range []bool{false, true} {
				expect(t, w.fetch(w.alice, d.s, d.a, d.alices, thumb), http.StatusNotFound)
			}
			if rec := w.restore(w.alice, d.s, d.a, d.alicesRow, nil); rec.Code == http.StatusOK {
				t.Fatal("the restore was allowed")
			}
			if h := w.history(w.alice, d.s, d.a, d.alicesRow); h.Code == http.StatusOK && decode[History](t, h).Restorable {
				t.Fatal("history says restorable")
			}
		})
	}
}

func TestARecordRestoredDuringTheSecondDecisionIsReadByTheLiveRule(t *testing.T) {
	d := newDeletedPhotos(t)
	decided := 0
	d.w.e.s.afterRowDecided = func() {
		decided++
		if decided == 2 {
			expect(d.w.e.t, d.w.restore(d.w.alice, d.s, d.a, d.alicesRow, nil), http.StatusOK)
		}
	}
	got := d.w.fetch(d.w.alice, d.s, d.a, d.alices, false)
	if decided != 2 {
		t.Fatalf("the decision was made %d times", decided)
	}
	expect(t, got, http.StatusOK)
	if got.Body.Len() == 0 {
		t.Fatal("no bytes")
	}
}

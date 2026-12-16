package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func galleryExample(t *testing.T, version int) []byte {
	t.Helper()
	return galleryDefinition(t, version, example(t))
}

func installExample(t *testing.T, w *world, g fakeGallery) App {
	t.Helper()
	w.e.s.WithGallery(g)
	rec := w.alice.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/spaces/%d/app-gallery/expenses/install", w.ws, w.shared.ID), map[string]string{"name": "Our private name"})
	expect(t, rec, http.StatusCreated)
	return decode[App](t, rec)
}

func TestGalleryUpdateComparesWithInstalledCopyAndLeavesDraftAndLiveAlone(t *testing.T) {
	w := newWorld(t)
	g := fakeGallery{"expenses": galleryExample(t, 1)}
	a := installExample(t, w, g)
	path := appPath(w.shared, a.ID, "/gallery-update")
	preview := func() GalleryUpdate {
		t.Helper()
		rec := w.alice.do(http.MethodGet, path, nil)
		expect(t, rec, http.StatusOK)
		for _, private := range []string{"Our private name", "Our private title", "Our private label", "private row"} {
			if strings.Contains(rec.Body.String(), private) {
				t.Fatalf("leaked %q in %s", private, rec.Body)
			}
		}
		return decode[GalleryUpdate](t, rec)
	}
	if got := preview(); got.Status != "current" || got.Installed != 1 || len(got.Changes) != 0 {
		t.Fatalf("current: %+v", got)
	}
	a = w.publish(w.alice, w.shared, a)
	w.add(w.alice, w.shared, a, "private row", "10")
	local := strings.NewReplacer("Expense tracker", "Our private title", "Total spent", "Our private label", "\"Add\"", "\"Save\"").Replace(string(g["expenses"]))
	edited, err := ParseTemplate([]byte(local))
	if err != nil {
		t.Fatal(err)
	}
	rec := w.alice.do(http.MethodPatch, appPath(w.shared, a.ID, ""), Changes{Version: a.Version, Definition: &edited.Definition})
	expect(t, rec, http.StatusOK)
	before := w.view(w.alice, w.shared, a)
	g["expenses"] = []byte(strings.NewReplacer("Expense tracker", "Upstream title", "\"Description\"", "\"Purpose\"", "\"Add\"", "\"Save\"").Replace(string(galleryExample(t, 2))))
	got := preview()
	want := []GalleryChange{
		{Path: "/components/description/label", Operation: "change", Proposed: `"Purpose"`},
		{Path: "/components/title/text", Operation: "change", Proposed: `"Upstream title"`, Conflict: true},
	}
	if got.Status != "available" || got.Installed != 1 || got.Available != 2 || got.DraftVersion != before.Version || !reflect.DeepEqual(got.Changes, want) {
		t.Fatalf("preview = %+v, want %+v", got, want)
	}
	if after := w.view(w.alice, w.shared, a); !reflect.DeepEqual(before, after) || after.Rows != 1 || after.Live.Number != 1 {
		t.Fatalf("preview changed the app: %+v", after)
	}
	confirm := galleryConfirmation{Revision: got.Revision, Confirm: true, Choices: []string{"gallery", "local"}}
	rec = w.alice.do(http.MethodPost, path, confirm)
	expect(t, rec, http.StatusOK)
	updated := decode[App](t, rec)
	raw, _ := json.Marshal(updated.Draft)
	for _, v := range []string{"Our private title", "Our private label", "Purpose"} {
		if !strings.Contains(string(raw), v) {
			t.Fatalf("lost %q: %s", v, raw)
		}
	}
	if updated.Name != before.Name || updated.Origin != "gallery:expenses@2" || updated.Version != before.Version+1 || !reflect.DeepEqual(before.Live, updated.Live) || updated.Rows != 1 || !updated.UnpublishedChanges {
		t.Fatalf("wrong update %+v", updated)
	}
	expect(t, w.alice.do(http.MethodPost, path, confirm), http.StatusConflict)
	if preview().Status != "current" {
		t.Fatal("base did not advance")
	}
	g["expenses"] = []byte(strings.NewReplacer("Expense tracker", "Third", "\"Description\"", "\"Purpose\"", "\"Add\"", "\"Save\"").Replace(string(galleryExample(t, 3))))
	third := preview()
	if len(third.Changes) != 1 || !third.Changes[0].Conflict {
		t.Fatalf("forgot local decision: %+v", third)
	}
	rec = w.alice.do(http.MethodPost, path, galleryConfirmation{Revision: third.Revision, Confirm: true, Choices: []string{"gallery"}})
	expect(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), "Third") {
		t.Fatal("did not take upstream")
	}
}

type fixedGallery struct{ file GalleryFile }

func (g fixedGallery) GalleryTemplate(context.Context, string, *sql.Tx) (GalleryFile, error) {
	return g.file, nil
}

func TestGalleryUpdateRefusesUnknownOrUnverifiedVersions(t *testing.T) {
	w := newWorld(t)
	g := fakeGallery{"expenses": galleryExample(t, 2)}
	a := installExample(t, w, g)
	path := appPath(w.shared, a.ID, "/gallery-update")
	check := func(status string) {
		t.Helper()
		rec := w.alice.do(http.MethodGet, path, nil)
		expect(t, rec, http.StatusOK)
		if got := decode[GalleryUpdate](t, rec); got.Status != status || got.Available != 0 || len(got.Changes) != 0 {
			t.Fatalf("got %+v want %s", got, status)
		}
	}
	for _, version := range []int{1, 2} {
		g["expenses"] = []byte(strings.Replace(string(galleryExample(t, version)), "Expense tracker", "Different", 1))
		file, _ := g.GalleryTemplate(t.Context(), "expenses", nil)
		file.Sequence = 3
		w.e.s.WithGallery(fixedGallery{file})
		check("unavailable")
	}
	g["expenses"] = galleryExample(t, 3)
	for _, breakTrust := range []func(*GalleryFile){
		func(f *GalleryFile) { f.Raw = append(slices.Clone(f.Raw), ' ') },
		func(f *GalleryFile) { f.Version++ },
		func(f *GalleryFile) { f.Sequence = 2 },
		func(f *GalleryFile) { f.Sequence = 1 },
		func(f *GalleryFile) { f.Source = strings.Repeat("b", 64) },
		func(f *GalleryFile) { f.Source = "" },
	} {
		file, _ := g.GalleryTemplate(t.Context(), "expenses", nil)
		breakTrust(&file)
		w.e.s.WithGallery(fixedGallery{file})
		check("unavailable")
	}
	w.e.s.WithGallery(fakeGallery{})
	check("unavailable")
	w.e.s.WithGallery(g)
	for _, query := range []string{`UPDATE app_gallery_bases SET template=template || ' ' WHERE app_id=?`, `DELETE FROM app_gallery_bases WHERE app_id=?`} {
		if _, err := w.e.db.Exec(query, a.ID); err != nil {
			t.Fatal(err)
		}
		check("unknown_base")
	}
}

func TestGalleryUpdateRequiresDesignAndGalleryOrigin(t *testing.T) {
	w := newWorld(t)
	a := installExample(t, w, fakeGallery{"expenses": galleryExample(t, 1)})
	path := appPath(w.shared, a.ID, "/gallery-update")
	expect(t, w.bob.do(http.MethodGet, path, nil), http.StatusForbidden)
	expect(t, w.mallory.do(http.MethodGet, path, nil), http.StatusNotFound)
	expect(t, w.alice.do(http.MethodGet, appPath(w.shared, w.sharedApp.ID, "/gallery-update"), nil), http.StatusNotFound)
	w.e.addMember(w.owner, w.shared, w.mallory, access.RoleEditor)
	w.mustSetRoles(w.alice, w.shared, a, grant(w.mallory.id, access.AppUser), grant(w.alice.id, access.AppRoles...))
	expectForbidden(t, w.mallory.do(http.MethodGet, path, nil), "design")
}

func TestGalleryBaseIsAtomicWithInstallation(t *testing.T) {
	w := newWorld(t)
	w.e.s.WithGallery(fakeGallery{"expenses": galleryExample(t, 1)})
	if _, err := w.e.db.Exec(`CREATE TRIGGER reject_base BEFORE INSERT ON app_gallery_bases BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	rec := w.alice.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/spaces/%d/app-gallery/expenses/install", w.ws, w.shared.ID), map[string]string{})
	expect(t, rec, http.StatusInternalServerError)
	var n int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM apps WHERE origin LIKE 'gallery:%'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("partial install: %d %v", n, err)
	}
}

func TestGalleryChangesTreatRemovalsAndPrivateSectionsConservatively(t *testing.T) {
	base := Definition{Collection: Collection{Fields: []Field{{Name: "title", Type: TypeString}}}}
	local := Definition{Collection: Collection{Fields: []Field{{Name: "title", Type: TypeString, Required: true}}}, Integrations: map[string]IntegrationSlot{"private": {}}}
	next := Definition{Collection: Collection{Fields: []Field{}}, Integrations: map[string]IntegrationSlot{"upstream": {}}, Actions: map[string]Action{"new": {}}}
	trees, err := galleryTrees(base, local, next)
	var got []GalleryChange
	compareGallery(&got, "", trees[0], trees[1], trees[2], false, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []GalleryChange{
		{Path: "/actions", Operation: "add", Review: true},
		{Path: "/collection/fields/title", Operation: "remove", Conflict: true},
		{Path: "/collection/order", Operation: "change", Proposed: "[]"},
		{Path: "/integrations", Operation: "add", Review: true, Conflict: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func galleryDefinition(t *testing.T, version int, def Definition) []byte {
	t.Helper()
	raw, err := json.Marshal(Template{TemplateVersion: TemplateVersion, ID: "expenses", Version: version, Name: "Community form", Description: "Example", RecommendedSpace: "private", Definition: def})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestGalleryPreviewFollowsMovedAppWithRecordsAndPhotos(t *testing.T) {
	w := newWorld(t)
	var def Definition
	if err := json.Unmarshal([]byte(photoDefinition), &def); err != nil {
		t.Fatal(err)
	}
	g := fakeGallery{"expenses": galleryDefinition(t, 1, def)}
	a := installExample(t, w, g)
	from, to := w.shared, w.alicePrivate
	a = w.publish(w.alice, from, a)
	id := w.upload(w.alice, from, a, "photos", testPNG(t, 80, 60), 4096)
	w.recordWith(w.alice, from, a, id)
	before := w.fetch(w.alice, from, a, id, false)
	expect(t, before, http.StatusOK)
	cur := w.view(w.alice, from, a)
	expect(t, w.alice.do(http.MethodPost, appPath(from, a.ID, "/move"), map[string]any{"version": cur.Version, "space_id": to.ID}), http.StatusOK)
	g["expenses"] = []byte(strings.Replace(string(galleryDefinition(t, 2, def)), "\"Title\"", "\"Subject\"", 1))
	expect(t, w.alice.do(http.MethodGet, appPath(from, a.ID, "/gallery-update"), nil), http.StatusNotFound)
	for _, suffix := range []string{"/gallery-update", "/gallery-submission-preview"} {
		path := appPath(to, a.ID, suffix)
		expect(t, w.bob.do(http.MethodGet, path, nil), http.StatusNotFound)
		rec := w.alice.do(http.MethodGet, path, nil)
		expect(t, rec, http.StatusOK)
		if strings.Contains(rec.Body.String(), id) {
			t.Fatal("leaked photo id")
		}
		if suffix == "/gallery-update" {
			got := decode[GalleryUpdate](t, rec)
			if got.Status != "available" || len(got.Changes) != 1 || got.Changes[0].Path != "/components/title/label" {
				t.Fatalf("moved: %+v", got)
			}
			expect(t, w.alice.do(http.MethodPost, path, galleryConfirmation{Revision: got.Revision, Confirm: true, Choices: []string{"gallery"}}), http.StatusOK)
		}
	}
	after := w.fetch(w.alice, to, a, id, false)
	expect(t, after, http.StatusOK)
	if before.Body.String() != after.Body.String() || w.view(w.alice, to, a).Rows != 1 || w.attachedTo(id) == nil {
		t.Fatal("lost row or photo after the move")
	}
}

func TestGalleryContractChangeRequiresNewApproval(t *testing.T) {
	i := newInv(t)
	g := fakeGallery{"expenses": galleryDefinition(t, 1, invoices(t))}
	a := installExample(t, i.world, g)
	i.allow(i.stripe, i.shared)
	expect(t, i.approve(i.owner, i.mustRequest(i.alice, i.shared, a).ID, i.stripe), http.StatusOK)
	expect(t, i.tryPublish(i.alice, i.shared, a), http.StatusOK)
	a = i.fresh(i.alice, i.shared, a)
	d, err := changed(t, `"payment.expired": {"set": {"status": {"value": "sent"}}}`, `"payment.expired": {"set": {"status": {"value": "paid"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	g["expenses"] = galleryDefinition(t, 2, d)
	path := appPath(i.shared, a.ID, "")
	for _, suffix := range []string{"/gallery-update", "/gallery-submission-preview"} {
		rec := i.alice.do(http.MethodGet, path+suffix, nil)
		expect(t, rec, http.StatusOK)
		for _, private := range []string{"stripe", "payments", "payment.expired", "contract_hash", "integration_id", "customer", "Invoice"} {
			if strings.Contains(rec.Body.String(), private) {
				t.Fatalf("leaked %s in %s", private, rec.Body)
			}
		}
		if suffix == "/gallery-update" {
			got := decode[GalleryUpdate](t, rec)
			if !reflect.DeepEqual(got.Changes, []GalleryChange{{Path: "/integrations", Operation: "change", Review: true}}) {
				t.Fatalf("unreviewed contract: %+v", got)
			}
		}
	}
	preview := decode[GalleryUpdate](t, i.alice.do(http.MethodGet, path+"/gallery-update", nil))
	expect(t, i.alice.do(http.MethodPost, path+"/gallery-update", galleryConfirmation{Revision: preview.Revision, Confirm: true, Choices: []string{"gallery"}}), http.StatusOK)
	updated := i.fresh(i.alice, i.shared, a)
	st := i.status(i.alice, i.shared, updated)
	if st.Slots[0].Status != ApprovalNone || st.Slots[0].Live == nil || !st.Slots[0].Live.Usable || updated.Live.Number != a.Live.Number {
		t.Fatalf("approval reused or live changed: %+v", st)
	}
	expect(t, i.tryPublish(i.alice, i.shared, updated), http.StatusConflict)
}

func TestGalleryUnchangedContractRemainsApproved(t *testing.T) {
	i := newInv(t)
	g := fakeGallery{"expenses": galleryDefinition(t, 1, invoices(t))}
	a := installExample(t, i.world, g)
	i.allow(i.stripe, i.shared)
	expect(t, i.approve(i.owner, i.mustRequest(i.alice, i.shared, a).ID, i.stripe), http.StatusOK)
	g["expenses"] = galleryDefinition(t, 2, invoices(t))
	path := appPath(i.shared, a.ID, "/gallery-update")
	preview := decode[GalleryUpdate](t, i.alice.do(http.MethodGet, path, nil))
	expect(t, i.alice.do(http.MethodPost, path, galleryConfirmation{Revision: preview.Revision, Confirm: true}), http.StatusOK)
	updated := i.fresh(i.alice, i.shared, a)
	if updated.Live != nil || i.status(i.alice, i.shared, updated).Slots[0].Status != ApprovalApproved {
		t.Fatal("lost approval or published")
	}
	expect(t, i.tryPublish(i.alice, i.shared, updated), http.StatusOK)
}

type switchedGallery struct{ fakeGallery }

func (g switchedGallery) GalleryTemplate(ctx context.Context, id string, tx *sql.Tx) (GalleryFile, error) {
	file, err := g.fakeGallery.GalleryTemplate(ctx, id, tx)
	if tx != nil {
		file.Source = strings.Repeat("c", 64)
	}
	return file, err
}

func TestGalleryConfirmationIsBoundToDraftFileAndTransaction(t *testing.T) {
	w := newWorld(t)
	g := fakeGallery{"expenses": galleryExample(t, 1)}
	a := installExample(t, w, g)
	path := appPath(w.shared, a.ID, "/gallery-update")
	g["expenses"] = []byte(strings.Replace(string(galleryExample(t, 2)), "Expense tracker", "Different", 1))
	preview := decode[GalleryUpdate](t, w.alice.do(http.MethodGet, path, nil))
	in := galleryConfirmation{Revision: preview.Revision, Confirm: true, Choices: []string{"gallery"}}
	post := func(expected int) { t.Helper(); expect(t, w.alice.do(http.MethodPost, path, in), expected) }
	expect(t, w.bob.do(http.MethodPost, path, in), http.StatusForbidden)
	expect(t, w.mallory.do(http.MethodPost, path, in), http.StatusNotFound)
	in.Confirm = false
	post(http.StatusConflict)
	in.Confirm = true
	in.Choices = nil
	post(http.StatusConflict)
	in.Choices = []string{"unknown"}
	post(http.StatusBadRequest)
	in.Choices = []string{"gallery"}
	w.e.s.WithGallery(switchedGallery{g})
	post(http.StatusConflict)
	w.e.s.WithGallery(g)
	orig := g["expenses"]
	g["expenses"] = galleryExample(t, 2)
	post(http.StatusConflict)
	g["expenses"] = orig
	if _, err := w.e.db.Exec(`CREATE TRIGGER reject_update BEFORE UPDATE OF definition ON apps BEGIN SELECT RAISE(ABORT,'no'); END`); err != nil {
		t.Fatal(err)
	}
	post(http.StatusInternalServerError)
	if _, err := w.e.db.Exec("DROP TRIGGER reject_update"); err != nil {
		t.Fatal(err)
	}
	if got := decode[GalleryUpdate](t, w.alice.do(http.MethodGet, path, nil)); got.Revision != in.Revision {
		t.Fatal("partial update")
	}
	name := "newer local edit"
	expect(t, w.alice.do(http.MethodPatch, appPath(w.shared, a.ID, ""), Changes{Version: a.Version, Name: &name}), http.StatusOK)
	post(http.StatusConflict)
	if got := w.view(w.alice, w.shared, a); got.Name != name || got.Origin != a.Origin || got.Version != a.Version+1 {
		t.Fatal("lost newer edit")
	}
	if _, err := w.e.db.Exec("DELETE FROM app_gallery_bases"); err != nil {
		t.Fatal(err)
	}
	in.Revision = ""
	in.Choices = nil
	post(http.StatusConflict)
}

func TestGalleryRefusesInstallationWithoutKnownSource(t *testing.T) {
	w := newWorld(t)
	g := fakeGallery{"expenses": galleryExample(t, 1)}
	f, _ := g.GalleryTemplate(t.Context(), "expenses", nil)
	f.Source = ""
	w.e.s.WithGallery(fixedGallery{f})
	expect(t, w.alice.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/spaces/%d/app-gallery/expenses/install", w.ws, w.shared.ID), map[string]string{}), http.StatusNotFound)
}

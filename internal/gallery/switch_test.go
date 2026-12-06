package gallery

import (
	"context"
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/egress"
)

func (f *fixture) probe(url string) (Verified, error) {
	f.t.Helper()
	return Probe(context.Background(), Options{URL: url, Keys: []ed25519.PublicKey{f.pub}, Client: f.client(egress.Any), Now: func() time.Time { return f.now }})
}

func (f *fixture) count(table string) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestAProbeFetchesEveryAppAndStoresNothing(t *testing.T) {
	f := newFixture(t)
	f.publish(4, "crm", "stock")
	v, err := f.probe(f.srv.URL + "/gallery")
	if err != nil {
		t.Fatal(err)
	}
	if v.Sequence != 4 || len(v.SHA256) != 64 || !v.ExpiresAt.After(f.now) {
		t.Fatalf("%+v", v)
	}
	if f.requests("apps/crm-1.json") != 1 || f.requests("apps/stock-1.json") != 1 {
		t.Fatal("the probe left an app unread")
	}
	for _, table := range []string{"gallery_state", "gallery_apps", "gallery_skills", "gallery_refresh", "gallery_pending"} {
		if f.count(table) != 0 {
			t.Errorf("the probe wrote to %s", table)
		}
	}
	f.publish(5, "crm")
	f.set("apps/crm-1.json", []byte(`{}`))
	if _, err := f.probe(f.srv.URL + "/gallery"); CodeOf(err) != CodeAppInvalid {
		t.Fatalf("an app that is not the pinned one: %v", err)
	}
}

func TestOnlyASwitchToAnotherGalleryMayStartBelowTheStoredFloor(t *testing.T) {
	f := newFixture(t)
	f.publish(10, "crm")
	f.mustRefresh()
	f.publish(4, "crm")
	v := Verified{Sequence: 4, SHA256: strings.Repeat("c", 64)}
	if err := CheckSwitchFloor(context.Background(), f.db, f.srv.URL+"/gallery/", v); CodeOf(err) != CodeRollback {
		t.Fatalf("the commit's check of the same gallery: %v", err)
	}
	if err := CheckSwitchFloor(context.Background(), f.db, f.srv.URL+"/other", v); err != nil {
		t.Fatalf("the commit's check of another gallery: %v", err)
	}
}

func TestAStoredCatalogOfNoKnownGalleryIsHeldToItsFloorAndClaimedByTheNextRefresh(t *testing.T) {
	f := newFixture(t)
	f.publish(10, "crm")
	f.mustRefresh()
	if _, err := f.db.Exec(`UPDATE gallery_state SET gallery_url = ''`); err != nil {
		t.Fatal(err)
	}
	f.publish(4, "crm")
	if err := CheckSwitchFloor(context.Background(), f.db, f.srv.URL+"/anything", Verified{Sequence: 4, SHA256: strings.Repeat("c", 64)}); CodeOf(err) != CodeRollback {
		t.Fatalf("an unknown origin must keep the floor at the commit too: %v", err)
	}
	f.publish(10, "crm")
	f.mustRefresh()
	var url string
	if err := f.db.QueryRow(`SELECT gallery_url FROM gallery_state`).Scan(&url); err != nil || url != f.svc.base {
		t.Fatalf("the refresh left the catalog without a gallery: %q %v", url, err)
	}
}

func TestAKeyRotationUpdatesTheStoredKeyWithoutDownloadingAgain(t *testing.T) {
	f := newFixture(t)
	f.publish(10, "crm")
	f.mustRefresh()
	before := f.requests("apps/crm-1.json")
	next, nextPriv := newKey(t)
	f.svc = f.service(next)
	f.signRaw(f.files[catalogFile], nextPriv)
	st := f.mustRefresh()
	if f.requests("apps/crm-1.json") != before {
		t.Fatal("the same catalog was downloaded again")
	}
	stored, _, err := f.svc.State(context.Background())
	if err != nil || stored.KeyID == "" || stored.KeyID != st.KeyID {
		t.Fatalf("%+v %v", stored, err)
	}
}

func TestAnActivationWithNothingStagedChangesNothing(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.Activate(context.Background(), Triple{URL: f.svc.base}); err != nil || f.svc.floor != nil {
		t.Fatalf("%v %+v", err, f.svc.floor)
	}
}

func (f *fixture) stage(t Triple, v Verified) {
	f.t.Helper()
	if err := StagePending(context.Background(), f.db, t, v, f.now); err != nil {
		f.t.Fatal(err)
	}
}

func TestARefreshOfTheStoredCatalogConsumesItsStagedSwitch(t *testing.T) {
	f := newFixture(t)
	f.publish(10, "crm")
	st := f.mustRefresh()
	triple := Triple{URL: f.svc.base, Keys: "rotated", Egress: "any"}
	f.stage(triple, Verified{Sequence: st.Sequence, SHA256: st.CatalogSHA256, ExpiresAt: st.ExpiresAt})
	if err := f.svc.Activate(context.Background(), triple); err != nil {
		t.Fatal(err)
	}
	f.mustRefresh()
	if n := f.count("gallery_pending"); n != 0 {
		t.Fatalf("%d staged rows after the refresh that activated it", n)
	}
	if f.svc.floor != nil {
		t.Fatalf("the floor of an activated switch outlived its refresh: %+v", f.svc.floor)
	}
}

func TestARefreshThatActivatedASwitchLeavesAnotherSwitchSavedWhileItRan(t *testing.T) {
	f := newFixture(t)
	f.publish(10, "crm")
	running := Triple{URL: f.svc.base, Keys: "old", Egress: "any"}
	v, err := f.probe(running.URL)
	if err != nil {
		t.Fatal(err)
	}
	f.stage(running, v)
	if err := f.svc.Activate(context.Background(), running); err != nil {
		t.Fatal(err)
	}
	next := Triple{URL: f.svc.base + "-next", Keys: "next", Egress: "any"}
	f.svc.beforeStore = func() {
		f.stage(next, Verified{Sequence: 3, SHA256: strings.Repeat("d", 64), ExpiresAt: f.now.Add(time.Hour)})
	}
	f.mustRefresh()
	var url string
	if err := f.db.QueryRow(`SELECT url FROM gallery_pending`).Scan(&url); err != nil || url != next.URL {
		t.Fatalf("the refresh removed the switch saved while it ran: %q %v", url, err)
	}
}

func TestAnActivatedCatalogRefusesAnotherCatalogAtItsSequence(t *testing.T) {
	f := newFixture(t)
	f.publish(10, "crm")
	triple := Triple{URL: f.svc.base, Keys: "rotated", Egress: "any"}
	v, err := f.probe(triple.URL)
	if err != nil {
		t.Fatal(err)
	}
	f.stage(triple, v)
	if err := f.svc.Activate(context.Background(), triple); err != nil {
		t.Fatal(err)
	}
	f.publish(10, "stock")
	if _, err := f.svc.Refresh(context.Background()); CodeOf(err) != CodeRollback {
		t.Fatalf("another catalog at the checked sequence: %v", err)
	}
}

func TestAnAddressKeepsItsFloorWhateverItsSpelling(t *testing.T) {
	f := newFixture(t)
	f.publish(10, "crm")
	f.mustRefresh()
	f.publish(4, "crm")
	lower := Verified{Sequence: 4, SHA256: strings.Repeat("c", 64)}
	base := f.srv.URL + "/gallery"
	for _, spelling := range []string{base + "/", base + "/.", base + "/./", strings.Replace(base, "/gallery", "/x/../gallery", 1), base + "//"} {
		if err := CheckSwitchFloor(context.Background(), f.db, spelling, lower); CodeOf(err) != CodeRollback {
			t.Errorf("%s: %v", spelling, err)
		}
	}
	if err := CheckSwitchFloor(context.Background(), f.db, base+"/other", lower); err != nil {
		t.Fatalf("another address: %v", err)
	}
	spelled, err := New(f.db, Options{URL: base + "/.", Keys: []ed25519.PublicKey{f.pub}, Client: f.client(egress.Any), Now: func() time.Time { return f.now }})
	if err != nil {
		t.Fatal(err)
	}
	spelled.floor = &Floor{Sequence: 1}
	if _, err := spelled.compare(context.Background(), f.db, 4, lower.SHA256); CodeOf(err) != CodeRollback {
		t.Fatalf("a service for the same address spelled another way: %v", err)
	}
}

func TestACanonicalAddressKeepsWhatIsCaseSensitive(t *testing.T) {
	for address, want := range map[string]string{
		"https://Gallery.Example.org/Apps/./Core/":     "https://gallery.example.org/Apps/Core",
		"HTTPS://gallery.example.org:8443/a/../b":      "https://gallery.example.org:8443/b",
		"https://[fe80::1%25GalleryLan]:8443/Gallery/": "https://[fe80::1%25GalleryLan]:8443/Gallery",
		"https://[FE80::1%25GalleryLan]/g":             "https://[fe80::1%25GalleryLan]/g",
	} {
		if got := canonicalAddress(address); got != want {
			t.Errorf("%s: %s, want %s", address, got, want)
		}
	}
}

func TestACatalogStoredUnderAnotherSpellingOfTheAddressKeepsItsFloor(t *testing.T) {
	f := newFixture(t)
	f.publish(10, "crm")
	f.mustRefresh()
	lower := Verified{Sequence: 4, SHA256: strings.Repeat("c", 64)}
	for name, tt := range map[string]struct{ stored, candidate string }{
		"a dot segment kept in the stored address": {f.srv.URL + "/gallery/.", f.srv.URL + "/gallery"},
		"capitals in the stored host":              {"https://Gallery.Example.org/g/", "https://gallery.example.org/g"},
		"capitals in the candidate host":           {"https://gallery.example.org/g", "https://GALLERY.example.org/g/."},
	} {
		if _, err := f.db.Exec(`UPDATE gallery_state SET gallery_url = ?`, tt.stored); err != nil {
			t.Fatal(err)
		}
		if err := CheckSwitchFloor(context.Background(), f.db, tt.candidate, lower); CodeOf(err) != CodeRollback {
			t.Errorf("%s: %v", name, err)
		}
	}
}

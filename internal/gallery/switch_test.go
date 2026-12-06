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

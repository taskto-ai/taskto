package gallery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"
)

func (f *fixture) listing(operator bool) Listing {
	f.t.Helper()
	out, err := f.svc.Listing(context.Background(), operator)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) wantListing(status string, sequence int64, lastError string, ids ...string) {
	f.t.Helper()
	got, member := f.listing(true), f.listing(false)
	var gotIDs []string
	for _, a := range got.Apps {
		gotIDs = append(gotIDs, a.ID)
	}
	if got.Status != status || got.Sequence != sequence || got.LastError != lastError || !reflect.DeepEqual(gotIDs, ids) || got.Apps == nil {
		f.t.Fatalf("operator listing = %+v, want status %s sequence %d error %q apps %v", got, status, sequence, lastError, ids)
	}
	if member.Status != status || len(member.Apps) != len(ids) || member.LastError != "" {
		f.t.Fatalf("member listing = %+v: the same apps and status, and no error code", member)
	}
}

func TestTheStatusWordsWhatTheServerHoldsAndOnlyOperatorsSeeTheLastError(t *testing.T) {
	f := newFixture(t)
	f.wantListing(StatusStale, 0, "")

	f.wantRefused(CodeUnreachable)
	f.wantListing(StatusError, 0, CodeUnreachable)

	f.publish(1, "crm")
	f.mustRefresh()
	f.wantListing(StatusOK, 1, "", "crm")
	if got := f.listing(false); got.FetchedAt == nil || !got.FetchedAt.Equal(clock) || got.ExpiresAt == nil {
		t.Fatalf("listing = %+v", got)
	}

	f.now = clock.Add(72 * time.Hour)
	f.wantListing(StatusStale, 1, "", "crm")
	f.now = clock

	_, other := newKey(t)
	f.signRaw([]byte(`{"format":1}`), other)
	f.wantRefused(CodeSignatureInvalid)
	f.wantListing(StatusStale, 1, CodeSignatureInvalid, "crm")

	f.publish(2, "crm", "stock")
	f.mustRefresh()
	f.wantListing(StatusOK, 2, "", "crm", "stock")
}

func TestARefreshThatFailsWithoutACodeStoresNoErrorAndRollsBack(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.mustRefresh()
	_, other := newKey(t)
	f.signRaw([]byte(`{"format":1}`), other)
	f.wantRefused(CodeSignatureInvalid)
	f.publish(2, "crm", "stock")
	wantErr := errors.New("the audit could not be written")
	if _, err := f.svc.RefreshWith(context.Background(), func(*sql.Tx, State) error { return wantErr }); !errors.Is(err, wantErr) {
		t.Fatalf("refresh = %v", err)
	}
	f.wantStored(1, "crm")
	f.wantListing(StatusStale, 1, CodeSignatureInvalid, "crm")
}

func TestARefreshItsCallerCancelledStoresNoError(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.mustRefresh()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.svc.RefreshWith(ctx, nil); err == nil {
		t.Fatal("a cancelled refresh succeeded")
	}
	f.wantListing(StatusOK, 1, "", "crm")
}

func TestTheStoredCodeIsClosedByTheSchema(t *testing.T) {
	f := newFixture(t)
	if _, err := f.db.Exec(`INSERT INTO gallery_refresh (id, attempted_at, error_code) VALUES (1, '2026-12-01T00:00:00Z', 'sk-not-a-code')`); err == nil {
		t.Fatal("the table took a code that is not one of the six")
	}
	for _, code := range StoredCodes {
		if _, err := f.db.Exec(`INSERT INTO gallery_refresh (id, attempted_at, error_code) VALUES (1, '2026-12-01T00:00:00Z', ?) ON CONFLICT (id) DO UPDATE SET error_code = excluded.error_code`, code); err != nil {
			t.Fatalf("%s: %v", code, err)
		}
	}
}

func TestTwoRefreshesNeverRunAtOnce(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	inHook, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	letGo := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(letGo)
	f.svc.beforeStore = func() {
		f.svc.beforeStore = nil
		close(inHook)
		<-release
	}
	first := make(chan error, 1)
	go func() {
		_, err := f.refresh()
		first <- err
	}()
	select {
	case <-inHook:
	case <-time.After(10 * time.Second):
		t.Fatal("the first refresh did not reach the store")
	}
	asked := f.requests(catalogFile)
	if _, err := f.refresh(); CodeOf(err) != CodeRefreshRunning {
		t.Fatalf("a second refresh = %v, want %s", err, CodeRefreshRunning)
	}
	stop := f.svc.Start(context.Background())
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the refresher did not give way to the refresh that was running")
	}
	if n := f.requests(catalogFile); n != asked {
		t.Fatalf("the catalog was fetched %d times, want %d: a refused refresh fetches nothing", n, asked)
	}
	letGo()
	select {
	case err := <-first:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first refresh did not end")
	}
	f.wantListing(StatusOK, 1, "", "crm")
}

func TestAnAppShowsWhichOutsideServicesItWillAskFor(t *testing.T) {
	f := newFixture(t)
	invoicing, err := os.ReadFile("../apps/templates/invoicing.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		ID               string `json:"id"`
		Version          int    `json:"version"`
		Name             string `json:"name"`
		Description      string `json:"description"`
		RecommendedSpace string `json:"recommended_space"`
	}
	if err := json.Unmarshal(invoicing, &doc); err != nil {
		t.Fatal(err)
	}
	c := f.build(1, "stock")
	c.Apps = append(c.Apps, entry{ID: doc.ID, Version: doc.Version, Name: doc.Name, Description: doc.Description, RecommendedSpace: doc.RecommendedSpace,
		Categories: []string{"finance"}, MinTemplateVersion: 1, Path: fmt.Sprintf(appPathFormat, doc.ID, doc.Version)})
	f.pin(&c, 1, invoicing)
	f.sign(c)
	f.mustRefresh()
	byID := map[string]ListedApp{}
	for _, a := range f.listing(false).Apps {
		byID[a.ID] = a
	}
	if len(byID) != 2 || !reflect.DeepEqual(byID[doc.ID].Integrations, []string{"payments"}) || !reflect.DeepEqual(byID[doc.ID].Categories, []string{"finance"}) {
		t.Fatalf("invoicing = %+v", byID[doc.ID])
	}
	stock := byID["stock"]
	if stock.Integrations == nil || len(stock.Integrations) != 0 || stock.Captures == nil || stock.Widgets == nil || stock.Name != "App stock" {
		t.Fatalf("stock = %+v: lists are empty, never null", stock)
	}
}

func TestAnAppReplacedUnderTheSameIDShowsItsNewSummaryAndAnUnreadableOneIsLeftOut(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm", "stock")
	f.mustRefresh()
	if got := f.listing(false); len(got.Apps) != 2 || got.Apps[0].Name != "App crm" {
		t.Fatalf("listing = %+v", got)
	}

	c := f.build(2, "crm", "stock")
	renamed := changedTemplate(t, "crm", func(doc map[string]any) { doc["name"] = "Other name" })
	c.Apps[0].Name = "Other name"
	f.pin(&c, 0, renamed)
	f.sign(c)
	f.mustRefresh()
	if got := f.listing(false); len(got.Apps) != 2 || got.Apps[0].Name != "Other name" {
		t.Fatalf("listing = %+v: the summary of the app it replaced", got)
	}

	if _, err := f.db.Exec(`UPDATE gallery_apps SET template = '{', sha256 = ? WHERE id = 'stock'`, c.Apps[1].SHA256[:63]+"0"); err != nil {
		t.Fatal(err)
	}
	if got := f.listing(false); len(got.Apps) != 1 || got.Apps[0].ID != "crm" || got.Status != StatusOK {
		t.Fatalf("listing = %+v: one stored app that can't be read must not take the list down", got)
	}
}

func TestAListingNeverMixesTheStateOfOneCatalogWithTheAppsOfAnother(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.mustRefresh()
	f.svc.betweenReads = func() {
		f.svc.betweenReads = nil
		f.publish(2, "crm", "stock")
		if _, err := f.svc.refresh(context.Background(), nil); err != nil {
			t.Error(err)
		}
	}
	f.wantListing(StatusOK, 2, "", "crm", "stock")
}

func TestAListingDoesNotReturnAMixedSnapshotAfterFourRetries(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.mustRefresh()
	sequence := int64(1)
	attempts := 0
	f.svc.betweenReads = func() {
		attempts++
		sequence++
		f.publish(sequence, fmt.Sprintf("app-%d", sequence))
		if _, err := f.svc.refresh(context.Background(), nil); err != nil {
			t.Error(err)
		}
	}
	got, err := f.svc.Listing(context.Background(), true)
	if CodeOf(err) != CodeListingChanging {
		t.Fatalf("listing = %+v, err = %v: a catalog replaced during every attempt must be answered with %s, never with one catalog's state and another's apps", got, err, CodeListingChanging)
	}
	if attempts != snapshotTries {
		t.Fatalf("read %d times, want %d", attempts, snapshotTries)
	}
	if len(got.Apps) != 0 || got.Sequence != 0 {
		t.Fatalf("listing = %+v: an error carries no part of a snapshot", got)
	}

	f.svc.betweenReads = nil
	f.wantListing(StatusOK, sequence, "", fmt.Sprintf("app-%d", sequence))

	rec := httptest.NewRecorder()
	f.svc.betweenReads = func() {
		sequence++
		f.publish(sequence, fmt.Sprintf("app-%d", sequence))
		if _, err := f.svc.refresh(context.Background(), nil); err != nil {
			t.Error(err)
		}
	}
	routes{svc: f.svc}.reply(rec, httptest.NewRequest(http.MethodGet, "/", nil), false)
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusServiceUnavailable || body["code"] != CodeListingChanging || rec.Header().Get("Retry-After") == "" || body["apps"] != nil {
		t.Fatalf("reply = %d %s %v, want 503 %s with Retry-After and no apps", rec.Code, rec.Body, rec.Header(), CodeListingChanging)
	}
}

func TestACatalogThatOnlyChangesCategoriesChangesTheListedCategories(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.mustRefresh()
	if got := f.listing(false); !reflect.DeepEqual(got.Apps[0].Categories, []string{"office"}) {
		t.Fatalf("listing = %+v", got)
	}
	c := f.build(2, "crm")
	c.Apps[0].Categories = []string{"finance", "sales"}
	f.sign(c)
	f.mustRefresh()
	if got := f.listing(false); !reflect.DeepEqual(got.Apps[0].Categories, []string{"finance", "sales"}) {
		t.Fatalf("listing = %+v: the categories of the catalog that was replaced", got)
	}
}

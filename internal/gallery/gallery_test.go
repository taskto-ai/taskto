package gallery

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/egress"
)

var clock = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

type fixture struct {
	t     *testing.T
	srv   *httptest.Server
	db    *sql.DB
	priv  ed25519.PrivateKey
	pub   ed25519.PublicKey
	svc   *Service
	now   time.Time
	mu    sync.Mutex
	files map[string][]byte
	asked map[string]int
	moved map[string]string
}

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

var (
	migratedOnce sync.Once
	migratedPath string
	migratedErr  error
)

func migratedTemplate() (string, error) {
	migratedOnce.Do(func() {
		dir, err := os.MkdirTemp("", "gallery-db")
		if err != nil {
			migratedErr = err
			return
		}
		migratedPath = filepath.Join(dir, db.FileName)
		ctx := context.Background()
		d, err := db.Open(ctx, migratedPath)
		if err != nil {
			migratedErr = err
			return
		}
		if _, err := dbtest.Migrate(ctx, d); err != nil {
			migratedErr = err
		}
		if err := d.Close(); err != nil && migratedErr == nil {
			migratedErr = err
		}
	})
	return migratedPath, migratedErr
}

func TestMain(m *testing.M) {
	code := m.Run()
	if migratedPath != "" {
		_ = os.RemoveAll(filepath.Dir(migratedPath))
	}
	os.Exit(code)
}

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	template, err := migratedTemplate()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(template)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), db.FileName)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, db: openDB(t), now: clock, files: map[string][]byte{}, asked: map[string]int{}, moved: map[string]string{}}
	f.pub, f.priv = newKey(t)
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	f.svc = f.service(f.pub)
	return f
}

func (f *fixture) client(policy egress.Policy) *http.Client {
	return f.clientWithTimeout(policy, requestTimeout)
}

func (f *fixture) clientWithTimeout(policy egress.Policy, timeout time.Duration) *http.Client {
	c := newClient(policy, timeout)
	c.Transport.(*http.Transport).TLSClientConfig = f.srv.Client().Transport.(*http.Transport).TLSClientConfig
	return c
}

func (f *fixture) service(keys ...ed25519.PublicKey) *Service {
	f.t.Helper()
	svc, err := New(f.db, Options{URL: f.srv.URL + "/gallery/", Keys: keys, Client: f.client(egress.Any), Now: func() time.Time { return f.now }})
	if err != nil {
		f.t.Fatal(err)
	}
	return svc
}

func (f *fixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	name := strings.TrimPrefix(r.URL.Path, "/gallery/")
	f.asked[name]++
	body, ok := f.files[name]
	target, redirected := f.moved[name]
	f.mu.Unlock()
	if redirected {
		http.Redirect(w, r, target, http.StatusFound)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(body)
}

func (f *fixture) set(name string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[name] = body
}

func (f *fixture) requests(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked[name]
}

func templateBytes(t *testing.T, id string, version int) []byte {
	t.Helper()
	raw, err := os.ReadFile("../apps/templates/inspection.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["id"], doc["version"], doc["name"], doc["description"] = id, version, "App "+id, "What "+id+" does"
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func changedTemplate(t *testing.T, id string, change func(doc map[string]any)) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(templateBytes(t, id, 1), &doc); err != nil {
		t.Fatal(err)
	}
	change(doc)
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) build(sequence int64, ids ...string) catalog {
	f.t.Helper()
	c := catalog{Format: 1, Sequence: sequence, PublishedAt: f.now.Add(-time.Hour).Format(timeLayout), ExpiresAt: f.now.Add(48 * time.Hour).Format(timeLayout), Apps: []entry{}}
	for _, id := range ids {
		raw := templateBytes(f.t, id, 1)
		sum := sha256.Sum256(raw)
		e := entry{ID: id, Version: 1, Name: "App " + id, Description: "What " + id + " does", RecommendedSpace: "shared",
			Categories: []string{"office"}, MinTemplateVersion: 1, Path: fmt.Sprintf(appPathFormat, id, 1), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(raw))}
		c.Apps = append(c.Apps, e)
		f.set(e.Path, raw)
	}
	return c
}

func (f *fixture) sign(c catalog) []byte {
	f.t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		f.t.Fatal(err)
	}
	f.signRaw(raw, f.priv)
	return raw
}

func (f *fixture) signRaw(raw []byte, key ed25519.PrivateKey) {
	f.set(catalogFile, raw)
	f.set(signatureFile, []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw))+"\n"))
}

func (f *fixture) publish(sequence int64, ids ...string) catalog {
	f.t.Helper()
	c := f.build(sequence, ids...)
	f.sign(c)
	return c
}

func (f *fixture) refresh() (State, error) {
	return f.svc.Refresh(context.Background())
}

func (f *fixture) mustRefresh() State {
	f.t.Helper()
	st, err := f.refresh()
	if err != nil {
		f.t.Fatal(err)
	}
	return st
}

func (f *fixture) wantRefused(code string) {
	f.t.Helper()
	if _, err := f.refresh(); CodeOf(err) != code {
		f.t.Fatalf("refresh = %v, want code %s", err, code)
	}
}

func (f *fixture) wantStored(sequence int64, ids ...string) {
	f.t.Helper()
	st, ok, err := f.svc.State(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	if !ok && sequence == 0 {
		ids = nil
	} else if st.Sequence != sequence {
		f.t.Fatalf("stored sequence = %d, want %d", st.Sequence, sequence)
	}
	list, err := f.svc.Apps(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	var got []string
	for _, a := range list {
		got = append(got, a.ID)
	}
	if strings.Join(got, ",") != strings.Join(ids, ",") {
		f.t.Fatalf("stored apps = %v, want %v", got, ids)
	}
}

func TestAValidCatalogIsStoredWithItsAppsAndNothingElse(t *testing.T) {
	f := newFixture(t)
	f.publish(3, "crm", "stock")
	st := f.mustRefresh()
	f.wantStored(3, "crm", "stock")
	sum := sha256.Sum256(f.pub)
	if st.KeyID != hex.EncodeToString(sum[:8]) || !st.FetchedAt.Equal(clock) || st.ExpiresAt.Before(clock) {
		t.Fatalf("state = %+v", st)
	}
	list, _ := f.svc.Apps(context.Background())
	if list[0].Name != "App crm" || list[0].RecommendedSpace != "shared" || len(list[0].Categories) != 1 || !bytes.Equal(list[0].Template, templateBytes(t, "crm", 1)) {
		t.Fatalf("app = %+v", list[0])
	}
	var rows int
	if err := f.db.QueryRow(`SELECT count(*) FROM apps`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("apps rows = %d, %v: nothing from a catalog is installed", rows, err)
	}
}

func TestGalleryTemplatesCanOnlyBeInstalledBeforeCatalogExpiry(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	state := f.mustRefresh()
	ctx := context.Background()
	f.now = state.ExpiresAt.Add(-time.Second)
	raw, err := f.svc.GalleryTemplate(ctx, "crm", nil)
	if err != nil || !bytes.Equal(raw.Raw, templateBytes(t, "crm", 1)) || raw.Source == "" || raw.Sequence != 1 || raw.Version != 1 || raw.SHA256 == "" {
		t.Fatalf("before expiry: template = %+v, error = %v", raw, err)
	}
	f.now = state.ExpiresAt
	if _, err := f.svc.GalleryTemplate(ctx, "crm", nil); !errors.Is(err, apps.ErrGalleryNotFound) {
		t.Fatalf("at expiry: error = %v", err)
	}
	f.wantStored(1, "crm")
}

func TestASignatureThatDoesNotHoldStoresNothingAndKeepsTheOldCatalog(t *testing.T) {
	_, other := newKey(t)
	cases := map[string]func(f *fixture, raw []byte){
		"another key": func(f *fixture, raw []byte) { f.signRaw(raw, other) },
		"a truncated sig": func(f *fixture, raw []byte) {
			f.set(signatureFile, []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(f.priv, raw)[:32])))
		},
		"not base64":      func(f *fixture, raw []byte) { f.set(signatureFile, []byte("%%% not a signature")) },
		"a missing sig":   func(f *fixture, raw []byte) { f.mu.Lock(); delete(f.files, signatureFile); f.mu.Unlock() },
		"an oversize sig": func(f *fixture, raw []byte) { f.set(signatureFile, bytes.Repeat([]byte("A"), MaxSignatureBytes+1)) },
		"a good sig padded past its limit": func(f *fixture, raw []byte) {
			good := base64.StdEncoding.EncodeToString(ed25519.Sign(f.priv, raw)) + "\n"
			f.set(signatureFile, append([]byte(good), bytes.Repeat([]byte(" "), MaxSignatureBytes+1-len(good))...))
		},
		"the signed bytes": func(f *fixture, raw []byte) { f.set(catalogFile, append(bytes.Clone(raw), ' ')) },
	}
	for name, tamper := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.publish(1, "crm")
			f.mustRefresh()
			raw := f.sign(f.build(2, "crm", "stock"))
			tamper(f, raw)
			if _, err := f.refresh(); err == nil || (CodeOf(err) != CodeSignatureInvalid && CodeOf(err) != CodeUnreachable) {
				t.Fatalf("refresh = %v", err)
			}
			f.wantStored(1, "crm")
		})
	}
}

func TestTheSignatureIsCheckedBeforeAnythingIsParsed(t *testing.T) {
	f := newFixture(t)
	_, other := newKey(t)
	f.signRaw([]byte(`{"format": 99, "this is": not json`), other)
	f.wantRefused(CodeSignatureInvalid)
	f.signRaw([]byte(`{"format": 99, "this is": not json`), f.priv)
	f.wantRefused(CodeCatalogInvalid)
}

func TestAnOlderOrDifferentCatalogAtTheSameSequenceIsARollback(t *testing.T) {
	f := newFixture(t)
	f.publish(5, "crm")
	f.mustRefresh()
	f.publish(4, "crm", "stock")
	f.wantRefused(CodeRollback)
	f.wantStored(5, "crm")
	f.publish(5, "crm", "stock")
	f.wantRefused(CodeRollback)
	f.wantStored(5, "crm")
	f.publish(6, "crm", "stock")
	f.mustRefresh()
	f.wantStored(6, "crm", "stock")
}

func TestTheSameCatalogAgainOnlyNotesTheFetchAndFetchesNoApp(t *testing.T) {
	f := newFixture(t)
	f.publish(2, "crm")
	f.mustRefresh()
	asked := f.requests("apps/crm-1.json")
	f.now = f.now.Add(time.Hour)
	st := f.mustRefresh()
	if f.requests("apps/crm-1.json") != asked || !st.FetchedAt.Equal(f.now) {
		t.Fatalf("app requests %d then %d, fetched at %v", asked, f.requests("apps/crm-1.json"), st.FetchedAt)
	}
	f.wantStored(2, "crm")
}

func TestAnExpiredCatalogIsRefusedAndTheOldOneKept(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.mustRefresh()
	c := f.build(2, "crm", "stock")
	c.ExpiresAt = f.now.Add(-time.Minute).Format(timeLayout)
	f.sign(c)
	f.wantRefused(CodeExpired)
	f.wantStored(1, "crm")
	f.publish(1, "crm")
	f.now = f.now.Add(72 * time.Hour)
	f.wantRefused(CodeExpired)
	f.wantStored(1, "crm")
}

func TestOneBadAppRefusesTheWholeCatalog(t *testing.T) {
	good := func(f *fixture) []byte { return templateBytes(f.t, "stock", 1) }
	cases := map[string]func(f *fixture, c *catalog){
		"other bytes than pinned": func(f *fixture, c *catalog) {
			f.set("apps/stock-1.json", bytes.Replace(good(f), []byte("What stock"), []byte("What STOCK"), 1))
		},
		"the same meaning in other bytes": func(f *fixture, c *catalog) {
			f.set("apps/stock-1.json", append(good(f), ' '))
			c.Apps[1].Size++
		},
		"a wrong size": func(f *fixture, c *catalog) { c.Apps[1].Size++ },
		"an unknown field": func(f *fixture, c *catalog) {
			f.pin(c, 1, changedTemplate(f.t, "stock", func(d map[string]any) { d["script"] = "x" }))
		},
		"two values": func(f *fixture, c *catalog) { f.pin(c, 1, append(good(f), []byte(` {}`)...)) },
		"a definition that does not check": func(f *fixture, c *catalog) {
			f.pin(c, 1, changedTemplate(f.t, "stock", func(d map[string]any) { d["definition"] = map[string]any{"screens": []any{}} }))
		},
		"another id": func(f *fixture, c *catalog) {
			f.pin(c, 1, changedTemplate(f.t, "stock", func(d map[string]any) { d["id"] = "other" }))
		},
		"another version": func(f *fixture, c *catalog) {
			f.pin(c, 1, changedTemplate(f.t, "stock", func(d map[string]any) { d["version"] = 2 }))
		},
		"another name":              func(f *fixture, c *catalog) { c.Apps[1].Name = "Another name" },
		"another description":       func(f *fixture, c *catalog) { c.Apps[1].Description = "Another description" },
		"another recommended space": func(f *fixture, c *catalog) { c.Apps[1].RecommendedSpace = "private" },
		"an app too large": func(f *fixture, c *catalog) {
			f.set("apps/stock-1.json", bytes.Repeat([]byte(" "), MaxAppBytes+1))
		},
	}
	for name, tamper := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.publish(1, "crm")
			f.mustRefresh()
			c := f.build(2, "crm", "stock")
			tamper(f, &c)
			f.sign(c)
			f.wantRefused(CodeAppInvalid)
			f.wantStored(1, "crm")
		})
	}
}

func TestAnAppOverTheFetchLimitIsRefusedAsTooLargeNotAsAnotherFile(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.mustRefresh()
	c := f.build(2, "crm", "stock")
	c.Apps[1].Size = MaxAppBytes
	f.set("apps/stock-1.json", bytes.Repeat([]byte(" "), MaxAppBytes+1))
	f.sign(c)
	_, err := f.refresh()
	if CodeOf(err) != CodeAppInvalid || !errors.Is(err, errTooLarge) {
		t.Fatalf("refresh = %v, want an app refused for its size before it was read whole", err)
	}
	f.wantStored(1, "crm")
}

func (f *fixture) pin(c *catalog, index int, raw []byte) {
	sum := sha256.Sum256(raw)
	c.Apps[index].SHA256, c.Apps[index].Size = hex.EncodeToString(sum[:]), int64(len(raw))
	f.set(c.Apps[index].Path, raw)
}

func TestACatalogThatIsNotWellFormedIsRefused(t *testing.T) {
	cases := map[string]func(c *catalog){
		"another format":                 func(c *catalog) { c.Format = 3 },
		"no sequence":                    func(c *catalog) { c.Sequence = 0 },
		"a path elsewhere":               func(c *catalog) { c.Apps[0].Path = "../crm-1.json" },
		"a path of another":              func(c *catalog) { c.Apps[0].Path = "apps/stock-1.json" },
		"a duplicate app":                func(c *catalog) { c.Apps = append(c.Apps, c.Apps[0]) },
		"a bad hash":                     func(c *catalog) { c.Apps[0].SHA256 = strings.ToUpper(c.Apps[0].SHA256) },
		"a zero size":                    func(c *catalog) { c.Apps[0].Size = 0 },
		"a bad category":                 func(c *catalog) { c.Apps[0].Categories = []string{"Not OK"} },
		"expiry before date":             func(c *catalog) { c.ExpiresAt = c.PublishedAt },
		"no min version":                 func(c *catalog) { c.Apps[0].MinTemplateVersion = 0 },
		"no categories":                  func(c *catalog) { c.Apps[0].Categories = nil },
		"no apps array":                  func(c *catalog) { c.Apps = nil },
		"a sequence past 2^53":           func(c *catalog) { c.Sequence = maxSequence + 1 },
		"a published_at that is no time": func(c *catalog) { c.PublishedAt = "yesterday" },
		"an id that is not lowercase": func(c *catalog) {
			c.Apps[0].ID = "Crm"
			c.Apps[0].Path = "apps/Crm-1.json"
		},
		"a version of zero": func(c *catalog) {
			c.Apps[0].Version = 0
			c.Apps[0].Path = "apps/crm-0.json"
		},
		"an empty name":                  func(c *catalog) { c.Apps[0].Name = " " },
		"an empty description":           func(c *catalog) { c.Apps[0].Description = " " },
		"another recommended space":      func(c *catalog) { c.Apps[0].RecommendedSpace = "everyone" },
		"a declared size past the limit": func(c *catalog) { c.Apps[0].Size = MaxAppBytes + 1 },
		"more categories than the limit": func(c *catalog) {
			c.Apps[0].Categories = nil
			for i := 0; i <= MaxCategories; i++ {
				c.Apps[0].Categories = append(c.Apps[0].Categories, fmt.Sprintf("cat-%d", i))
			}
		},
	}
	for name, tamper := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			c := f.build(1, "crm")
			tamper(&c)
			f.sign(c)
			f.wantRefused(CodeCatalogInvalid)
			f.wantStored(0)
		})
	}
	t.Run("more apps than the limit", func(t *testing.T) {
		f := newFixture(t)
		ids := make([]string, MaxApps+1)
		for i := range ids {
			ids[i] = fmt.Sprintf("app-%d", i)
		}
		f.sign(f.build(1, ids...))
		f.wantRefused(CodeCatalogInvalid)
		f.wantStored(0)
	})
	t.Run("a second JSON value", func(t *testing.T) {
		f := newFixture(t)
		valid, err := json.Marshal(f.build(1, "crm"))
		if err != nil {
			t.Fatal(err)
		}
		f.signRaw(append(valid, []byte(" {}")...), f.priv)
		f.wantRefused(CodeCatalogInvalid)
		f.wantStored(0)
	})
	t.Run("an unknown field and an oversize catalog", func(t *testing.T) {
		f := newFixture(t)
		f.signRaw([]byte(`{"format":1,"sequence":1,"published_at":"2026-12-01T00:00:00Z","expires_at":"2027-12-01T00:00:00Z","apps":[],"extra":1}`), f.priv)
		f.wantRefused(CodeCatalogInvalid)
		valid, err := json.Marshal(f.build(1, "crm"))
		if err != nil {
			t.Fatal(err)
		}
		f.signRaw(append(valid, bytes.Repeat([]byte(" "), MaxCatalogBytes)...), f.priv)
		f.wantRefused(CodeCatalogInvalid)
		f.wantStored(0)
	})
}

func TestACatalogWithNoAppsListReplacesNothing(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.mustRefresh()
	f.signRaw([]byte(`{"format":1,"sequence":2,"published_at":"2026-12-01T00:00:00Z","expires_at":"2027-12-01T00:00:00Z"}`), f.priv)
	f.wantRefused(CodeCatalogInvalid)
	f.wantStored(1, "crm")
	f.publish(2)
	f.mustRefresh()
	f.wantStored(2)
}

func TestACatalogThatExpiresWhileItsAppsAreDownloadedIsNotStored(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.mustRefresh()
	f.publish(2, "crm", "stock")
	f.svc.beforeStore = func() { f.now = f.now.Add(72 * time.Hour) }
	f.wantRefused(CodeExpired)
	f.wantStored(1, "crm")
}

func TestAnAppThatNeedsANewerTemplateVersionIsLeftOutNotDownloaded(t *testing.T) {
	f := newFixture(t)
	c := f.build(1, "crm", "stock")
	c.Apps[1].MinTemplateVersion = 99
	f.sign(c)
	f.mustRefresh()
	f.wantStored(1, "crm")
	if f.requests("apps/stock-1.json") != 0 {
		t.Fatal("the app that needs a newer template version was downloaded")
	}
}

func TestReviewSameCatalogIsReconsideredAfterTemplateVersionUpgrade(t *testing.T) {
	f := newFixture(t)
	c := f.build(1, "crm", "stock")
	c.Apps[1].MinTemplateVersion = f.svc.templateVersion + 1
	f.sign(c)
	f.mustRefresh()
	f.wantStored(1, "crm")
	f.svc.templateVersion++
	f.mustRefresh()
	f.wantStored(1, "crm", "stock")
	asked := f.requests("apps/stock-1.json")
	f.mustRefresh()
	if f.requests("apps/stock-1.json") != asked {
		t.Fatal("the unchanged catalog was downloaded again")
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.set("moved/catalog.json", f.files[catalogFile])
	f.mu.Lock()
	f.moved[catalogFile] = "/gallery/moved/catalog.json"
	f.mu.Unlock()
	f.wantRefused(CodeUnreachable)
	if f.requests("moved/catalog.json") != 0 {
		t.Fatal("the redirect was followed")
	}
}

func TestThePublicEgressPolicyRefusesALoopbackGallery(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	svc, err := New(f.db, Options{URL: f.srv.URL + "/gallery/", Keys: []ed25519.PublicKey{f.pub}, Client: f.client(egress.MustParse("public")), Now: func() time.Time { return f.now }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Refresh(context.Background()); CodeOf(err) != CodeUnreachable || egress.Refusal(err) == nil {
		t.Fatalf("refresh = %v", err)
	}
	if f.requests(catalogFile) != 0 {
		t.Fatal("the request reached the server")
	}
}

func TestTwoKeysAllowARotationAndNoOtherKeyIsTrusted(t *testing.T) {
	f := newFixture(t)
	newPub, newPriv := newKey(t)
	f.svc = f.service(f.pub, newPub)
	f.publish(1, "crm")
	if st := f.mustRefresh(); st.KeyID == "" {
		t.Fatal("no key id")
	}
	f.signRaw(f.sign(f.build(2, "crm")), newPriv)
	sum := sha256.Sum256(newPub)
	if st := f.mustRefresh(); st.KeyID != hex.EncodeToString(sum[:8]) {
		t.Fatalf("key id = %s", st.KeyID)
	}
	_, third := newKey(t)
	f.signRaw(f.sign(f.build(3, "crm")), third)
	f.wantRefused(CodeSignatureInvalid)
	f.wantStored(2, "crm")
}

func TestARefreshThatLosesToANewerCatalogWhileItRunsStoresNothing(t *testing.T) {
	f := newFixture(t)
	f.publish(3, "crm")
	f.svc.beforeStore = func() {
		f.svc.beforeStore = nil
		f.publish(7, "crm", "stock")
		if _, err := f.svc.refresh(context.Background(), nil); err != nil {
			t.Error(err)
		}
	}
	_, err := f.refresh()
	if CodeOf(err) != CodeRollback {
		t.Fatalf("refresh = %v", err)
	}
	f.wantStored(7, "crm", "stock")
}

func TestAFailingStoreKeepsTheOldCatalog(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.mustRefresh()
	if _, err := f.db.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON gallery_apps WHEN NEW.id = 'stock' BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	f.publish(2, "crm", "stock")
	if _, err := f.refresh(); err == nil {
		t.Fatal("the store did not fail")
	}
	f.wantStored(1, "crm")
	if _, err := f.db.Exec(`DROP TRIGGER refuse`); err != nil {
		t.Fatal(err)
	}
	f.mustRefresh()
	f.wantStored(2, "crm", "stock")
}

func (f *fixture) awaitRequests(name string, n int) {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for f.requests(name) < n {
		if time.Now().After(deadline) {
			f.t.Fatalf("%s was requested %d times, want %d", name, f.requests(name), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestTheRefresherFetchesAtStartWithoutWaitingForItsInterval(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.svc.interval = time.Hour
	stop := f.svc.Start(context.Background())
	t.Cleanup(stop)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, ok, err := f.svc.State(context.Background()); err == nil && ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing was stored at start")
		}
		time.Sleep(time.Millisecond)
	}
	stop()
	f.wantStored(1, "crm")
}

func TestTheRefresherFetchesAgainOnItsIntervalAndNotAfterStop(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.svc.interval = time.Millisecond
	stop := f.svc.Start(context.Background())
	t.Cleanup(stop)
	f.awaitRequests(catalogFile, 3)
	stop()
	time.Sleep(50 * time.Millisecond)
	after := f.requests(catalogFile)
	time.Sleep(50 * time.Millisecond)
	if f.requests(catalogFile) != after {
		t.Fatal("the refresher ran after stop")
	}
}

func TestStopCancelsAFetchThatIsRunning(t *testing.T) {
	f := newFixture(t)
	blocked := make(chan struct{}, 1)
	held := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blocked <- struct{}{}
		<-r.Context().Done()
	}))
	t.Cleanup(held.Close)
	svc, err := New(f.db, Options{URL: held.URL, Keys: []ed25519.PublicKey{f.pub}, Client: held.Client(), Now: func() time.Time { return f.now }})
	if err != nil {
		t.Fatal(err)
	}
	stop := svc.Start(context.Background())
	select {
	case <-blocked:
	case <-time.After(10 * time.Second):
		stop()
		t.Fatal("the refresher did not fetch")
	}
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("stop did not end the fetch it was waiting for")
	}
}

func TestStopWaitsForARefreshThatIsRunning(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	inHook, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	letGo := func() { releaseOnce.Do(func() { close(release) }) }
	f.svc.beforeStore = func() {
		f.svc.beforeStore = nil
		close(inHook)
		<-release
	}
	stop := f.svc.Start(context.Background())
	t.Cleanup(func() {
		letGo()
		stop()
	})
	select {
	case <-inHook:
	case <-time.After(10 * time.Second):
		t.Fatal("the refresher did not reach the store")
	}
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("stop returned while a refresh was still running")
	case <-time.After(100 * time.Millisecond):
	}
	letGo()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("stop did not return after the refresh ended")
	}
}

func TestTheRequestTimeoutEndsAFetchThatNeverAnswers(t *testing.T) {
	if got := NewClient(egress.Any).Timeout; got != 30*time.Second {
		t.Fatalf("the client's timeout = %v, want 30s", got)
	}
	f := newFixture(t)
	release := make(chan struct{})
	held := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(held.Close)
	t.Cleanup(func() { close(release) })
	client := held.Client()
	timed := newClient(egress.Any, 50*time.Millisecond)
	timed.Transport = client.Transport
	svc, err := New(f.db, Options{URL: held.URL, Keys: []ed25519.PublicKey{f.pub}, Client: timed, Now: func() time.Time { return f.now }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := svc.Refresh(ctx); CodeOf(err) != CodeUnreachable || ctx.Err() != nil {
		t.Fatalf("refresh = %v, context = %v: the client's own timeout should have ended the request", err, ctx.Err())
	}
}

func TestANewServiceRefusesWhatTheConfigurationRefuses(t *testing.T) {
	d := openDB(t)
	pub, _ := newKey(t)
	pub2, _ := newKey(t)
	pub3, _ := newKey(t)
	client := NewClient(egress.Any)
	cases := map[string]Options{
		"http":           {URL: "http://example.org/g", Keys: []ed25519.PublicKey{pub}, Client: client},
		"credentials":    {URL: "https://" + strings.Join([]string{"someone", "else"}, ":") + "@example.org/g", Keys: []ed25519.PublicKey{pub}, Client: client},
		"a query":        {URL: "https://example.org/g?a=b", Keys: []ed25519.PublicKey{pub}, Client: client},
		"a fragment":     {URL: "https://example.org/g#x", Keys: []ed25519.PublicKey{pub}, Client: client},
		"no key":         {URL: "https://example.org/g", Client: client},
		"three keys":     {URL: "https://example.org/g", Keys: []ed25519.PublicKey{pub, pub2, pub3}, Client: client},
		"a short key":    {URL: "https://example.org/g", Keys: []ed25519.PublicKey{pub[:16]}, Client: client},
		"no client":      {URL: "https://example.org/g", Keys: []ed25519.PublicKey{pub}},
		"a missing host": {URL: "https:///g", Keys: []ed25519.PublicKey{pub}, Client: client},
	}
	for name, opts := range cases {
		if _, err := New(d, opts); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSkillFileIsVerifiedBeforeTheCatalogIsReplaced(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "first")
	f.mustRefresh()
	c := f.build(2, "second")
	c.Format = 2
	raw := []byte("Write a clear sales email.\n")
	sum := sha256.Sum256(raw)
	e := skillEntry{ID: "sales-email", Version: 1, Title: "Sales email", Description: "Write sales emails", Categories: []string{"sales"}, Path: "skills/sales-email-1.md", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(raw))}
	c.Skills = []skillEntry{e}
	f.set(e.Path, []byte("tampered"))
	f.sign(c)
	f.wantRefused(CodeAppInvalid)
	f.wantStored(1, "first")
	f.set(e.Path, raw)
	f.mustRefresh()
	got, err := f.svc.Skills(context.Background())
	if err != nil || len(got) != 1 || got[0].Body != string(raw) {
		t.Fatalf("skills = %#v, %v", got, err)
	}
	f.wantStored(2, "second")
}

func TestGalleryFileBindsVersionAndSourceToSignedSnapshot(t *testing.T) {
	f := newFixture(t)
	f.publish(12, "crm")
	f.mustRefresh()
	get := func() apps.GalleryFile {
		t.Helper()
		file, err := f.svc.GalleryTemplate(t.Context(), "crm", nil)
		if err != nil {
			t.Fatal(err)
		}
		return file
	}
	first := get()
	c := f.build(13, "crm")
	e := &c.Apps[0]
	e.Version = 2
	raw := templateBytes(t, e.ID, e.Version)
	sum := sha256.Sum256(raw)
	e.Size, e.SHA256, e.Path = int64(len(raw)), hex.EncodeToString(sum[:]), fmt.Sprintf(appPathFormat, e.ID, e.Version)
	f.set(e.Path, raw)
	f.sign(c)
	f.mustRefresh()
	second := get()
	if second.Sequence != 13 || second.Version != 2 || first.Source == "" || first.Source != second.Source || second.SHA256 != e.SHA256 || !bytes.Equal(second.Raw, raw) {
		t.Fatal("did not read the signed update")
	}
	for _, address := range []string{"", f.svc.base + "/other"} {
		if _, err := f.db.Exec(`UPDATE gallery_state SET gallery_url = ?`, address); err != nil {
			t.Fatal(err)
		}
		if get().Source != "" {
			t.Fatal("assumed a source for an unidentified or replaced gallery")
		}
	}
}

func TestGallerySourceChangesWithSignerEvenAtSameURL(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.mustRefresh()
	first, err := f.svc.GalleryTemplate(t.Context(), "crm", nil)
	if err != nil || first.Source == "" {
		t.Fatal("missing original signer", err)
	}
	next, priv := newKey(t)
	f.svc = f.service(next)
	stale, err := f.svc.GalleryTemplate(t.Context(), "crm", nil)
	if err != nil || stale.Source != "" {
		t.Fatal("trusted previous signer", err)
	}
	f.priv = priv
	f.publish(2, "crm")
	f.mustRefresh()
	second, err := f.svc.GalleryTemplate(t.Context(), "crm", nil)
	if err != nil || second.Source == "" || first.Source == second.Source {
		t.Fatal("source unchanged", err)
	}
}

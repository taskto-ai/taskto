package serversettings

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/gallery"
)

var galleryNow = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

type catalogHost struct {
	t     *testing.T
	srv   *httptest.Server
	pub   ed25519.PublicKey
	priv  ed25519.PrivateKey
	mu    sync.Mutex
	files map[string][]byte
	asked int
}

func newCatalogHost(t *testing.T) *catalogHost {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	h := &catalogHost{t: t, pub: pub, priv: priv, files: map[string][]byte{}}
	h.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.asked++
		body, ok := h.files[strings.TrimPrefix(r.URL.Path, "/gallery/")]
		h.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *catalogHost) url() string { return h.srv.URL + "/gallery" }

func (h *catalogHost) key() string { return base64.StdEncoding.EncodeToString(h.pub) }

func (h *catalogHost) requests() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.asked
}

func (h *catalogHost) put(name string, body []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.files[name] = body
}

func (h *catalogHost) trust() *tls.Config {
	return h.srv.Client().Transport.(*http.Transport).TLSClientConfig
}

func (h *catalogHost) client(policy egress.Policy) *http.Client {
	c := gallery.NewClient(policy)
	c.Transport.(*http.Transport).TLSClientConfig = h.trust()
	return c
}

func hashOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (h *catalogHost) publish(sequence int64, expires time.Time, apps, skills []string) []byte {
	h.t.Helper()
	template, err := os.ReadFile("../apps/templates/inspection.json")
	if err != nil {
		h.t.Fatal(err)
	}
	appEntries, skillEntries := []map[string]any{}, []map[string]any{}
	for _, id := range apps {
		var doc map[string]any
		if err := json.Unmarshal(template, &doc); err != nil {
			h.t.Fatal(err)
		}
		doc["id"], doc["version"], doc["name"], doc["description"] = id, 1, "App "+id, "What "+id+" does"
		raw, _ := json.Marshal(doc)
		path := fmt.Sprintf("apps/%s-1.json", id)
		h.put(path, raw)
		appEntries = append(appEntries, map[string]any{"id": id, "version": 1, "name": "App " + id, "description": "What " + id + " does",
			"recommended_space": "shared", "categories": []string{"office"}, "min_template_version": 1, "path": path, "sha256": hashOf(raw), "size": len(raw)})
	}
	for _, id := range skills {
		raw := []byte("Write the message in three short paragraphs.\n")
		path := fmt.Sprintf("skills/%s-1.md", id)
		h.put(path, raw)
		skillEntries = append(skillEntries, map[string]any{"id": id, "version": 1, "title": "Sales email", "description": "Write a sales email",
			"categories": []string{"office"}, "path": path, "sha256": hashOf(raw), "size": len(raw)})
	}
	catalog, err := json.Marshal(map[string]any{"format": 2, "sequence": sequence, "published_at": galleryNow.Add(-time.Hour).Format(time.RFC3339),
		"expires_at": expires.Format(time.RFC3339), "apps": appEntries, "skills": skillEntries})
	if err != nil {
		h.t.Fatal(err)
	}
	h.sign(catalog, h.priv)
	return catalog
}

func (h *catalogHost) sign(catalog []byte, key ed25519.PrivateKey) {
	h.put("catalog.json", catalog)
	h.put("catalog.json.sig", []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, catalog))))
}

type probeLog struct {
	calls int
	after func()
	clock time.Time
}

func (w *world) galleryService(cfg config.Config, h *catalogHost, log *probeLog, names ...string) *Service {
	w.t.Helper()
	descs := editable(names...)
	s, err := New(w.db, w.key, cfg, Options{
		Descriptors: descs,
		Now:         func() time.Time { return log.clock },
		Probe: func(ctx context.Context, o gallery.Options) (gallery.Verified, error) {
			log.calls++
			o.Client.Transport.(*http.Transport).TLSClientConfig = h.trust()
			verified, err := gallery.Probe(ctx, o)
			if log.after != nil {
				log.after()
			}
			return verified, err
		},
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

func newProbeLog() *probeLog { return &probeLog{clock: galleryNow} }

func (w *world) saveGallery(s *Service, proof Proof, changes ...Change) (List, error) {
	w.t.Helper()
	list, err := w.proven(s, w.op, proof, changes...)
	var need *needsProbe
	if !errors.As(err, &need) {
		return list, err
	}
	probed, err := s.probeGallery(context.Background(), need.cfg)
	if err != nil {
		return List{}, err
	}
	proof.Probed = probed
	return w.proven(s, w.op, proof, changes...)
}

func galleryChange(h *catalogHost, egressValue string) []Change {
	return []Change{Set("app_gallery_url", h.url()), Set("app_gallery_key", h.key()), Set("app_gallery_egress", egressValue)}
}

func (w *world) running(h *catalogHost, clock time.Time) *gallery.Service {
	w.t.Helper()
	svc, err := gallery.New(w.db, gallery.Options{URL: h.url(), Keys: []ed25519.PublicKey{h.pub}, Client: h.client(egress.Any), Now: func() time.Time { return clock }})
	if err != nil {
		w.t.Fatal(err)
	}
	return svc
}

func (w *world) restart(cfg config.Config, h *catalogHost, clock time.Time) (*gallery.Service, config.Config) {
	w.t.Helper()
	s := w.service(cfg)
	applied, err := s.Overlay(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	svc, err := gallery.New(w.db, gallery.Options{URL: applied.AppGalleryURL, Keys: applied.AppGalleryKeys(), Client: h.client(applied.AppGalleryEgressPolicy()), Now: func() time.Time { return clock }})
	if err != nil {
		w.t.Fatal(err)
	}
	if err := svc.Activate(context.Background(), gallery.TripleOf(applied)); err != nil {
		w.t.Fatal(err)
	}
	return svc, applied
}

func (w *world) storedApps(svc *gallery.Service) string {
	w.t.Helper()
	apps, err := svc.Apps(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	var out []string
	for _, a := range apps {
		out = append(out, "app:"+a.ID)
	}
	rows, err := w.db.Query(`SELECT id FROM gallery_skills ORDER BY id`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, "skill:"+id)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return strings.Join(out, ",")
}

func (w *world) storedSequence() int64 {
	w.t.Helper()
	var n int64
	if err := w.db.QueryRow(`SELECT coalesce(max(sequence), 0) FROM gallery_state`).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) unchanged(before [3]int) {
	w.t.Helper()
	if got := [3]int{w.rows(), w.events(), w.count(`SELECT count(*) FROM gallery_pending`)}; got != before {
		w.t.Fatalf("a refused change wrote: rows, events, staged were %v, now %v", before, got)
	}
}

func (w *world) counts() [3]int {
	return [3]int{w.rows(), w.events(), w.count(`SELECT count(*) FROM gallery_pending`)}
}

func TestAGalleryChangeIsCheckedAgainstItsCatalogThenSavedWithTheCheckedCatalogStaged(t *testing.T) {
	w := newWorld(t)
	h := newCatalogHost(t)
	h.publish(7, galleryNow.Add(72*time.Hour), []string{"crm"}, []string{"sales-email"})
	log := newProbeLog()
	s := w.galleryService(host(t, nil, nil), h, log)

	list, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...)
	if err != nil {
		t.Fatal(err)
	}
	if log.calls != 1 || h.requests() == 0 {
		t.Fatalf("%d probes, %d requests", log.calls, h.requests())
	}
	for _, item := range list.Settings {
		switch item.Name {
		case "app_gallery_url", "app_gallery_key", "app_gallery_egress":
			if item.Source != SourceScreen || !item.PendingRestart || !item.Editable {
				t.Errorf("%+v", item)
			}
		}
	}
	if w.rows() != 3 || w.events() != 3 {
		t.Fatalf("%d rows, %d events", w.rows(), w.events())
	}
	var sequence int64
	var hash, url string
	if err := w.db.QueryRow(`SELECT sequence, catalog_sha256, url FROM gallery_pending`).Scan(&sequence, &hash, &url); err != nil || sequence != 7 || len(hash) != 64 || url != h.url() {
		t.Fatalf("staged: %d %s %s %v", sequence, hash, url, err)
	}
	if w.count(`SELECT count(*) FROM gallery_state`)+w.count(`SELECT count(*) FROM gallery_apps`)+w.count(`SELECT count(*) FROM gallery_skills`) != 0 {
		t.Fatal("saving the settings installed the catalog before the restart")
	}
	var widened []string
	rows, err := w.db.Query(`SELECT details FROM audit_events WHERE action = 'server_setting_changed' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var details string
		_ = rows.Scan(&details)
		widened = append(widened, details)
	}
	if !strings.Contains(strings.Join(widened, "\n"), `"setting":"app_gallery_egress","widened":true`) || strings.Contains(strings.Join(widened, "\n"), h.key()) {
		t.Fatalf("audit: %v", widened)
	}
}

func TestNothingIsFetchedBeforeTheChangeIsAuthorized(t *testing.T) {
	w := newWorld(t)
	h := newCatalogHost(t)
	h.publish(7, galleryNow.Add(72*time.Hour), nil, nil)
	log := newProbeLog()
	s := w.galleryService(host(t, []string{"-trusted-proxies", "192.0.2.0/24"}, nil), h, log)
	before := w.counts()

	_, err := w.saveGallery(s, Proof{}, galleryChange(h, "any")...)
	refusal(t, err, KindConfirm, ReasonPhrase)
	_, err = w.saveGallery(s, Proof{Confirm: "yes"}, galleryChange(h, "any")...)
	refusal(t, err, KindConfirm, ReasonPhrase)
	_, err = w.saveGallery(s, Proof{}, Set("app_gallery_url", h.url()))
	refusal(t, err, KindInvalid, ReasonCombination)
	_, err = w.saveGallery(s, Proof{Confirm: EgressPhrase}, append(galleryChange(h, "any"), Set("trusted_proxies", "192.0.2.0/25"))...)
	refusal(t, err, KindPinned, "")
	_, err = w.saveGallery(s, Proof{}, append(galleryChange(h, "public"), Set("push_contact", "mailto:ops@example.org"))...)
	refusal(t, err, KindNotEditable, "")
	for _, actor := range []int64{w.admin, w.member} {
		tx, _ := w.db.Begin()
		_, _, err = s.applyIn(context.Background(), tx, actor, galleryChange(h, "public"), &Proof{}, nil)
		_ = tx.Rollback()
		if !errors.Is(err, ErrNotOperator) {
			t.Fatalf("actor %d: %v", actor, err)
		}
	}
	if log.calls != 0 || h.requests() != 0 {
		t.Fatalf("%d probes and %d requests went out for changes nobody authorized", log.calls, h.requests())
	}
	w.unchanged(before)
}

func TestACatalogThatDoesNotVerifyRefusesTheChangeWithItsReasonAndKeepsTheOldOne(t *testing.T) {
	w := newWorld(t)
	h := newCatalogHost(t)
	old := newCatalogHost(t)
	old.publish(50, galleryNow.Add(72*time.Hour), []string{"stock"}, []string{"old-skill"})
	oldRunning := w.running(old, galleryNow)
	if _, err := oldRunning.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, otherKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	log := newProbeLog()
	s := w.galleryService(host(t, nil, nil), h, log)
	before := w.counts()
	badApp := func() {
		h.publish(3, galleryNow.Add(72*time.Hour), []string{"crm"}, nil)
		h.put("apps/crm-1.json", []byte(`{"tampered":true}`))
	}
	badSkill := func() {
		h.publish(3, galleryNow.Add(72*time.Hour), nil, []string{"sales-email"})
		h.put("skills/sales-email-1.md", []byte("another body\n"))
	}
	for name, tt := range map[string]struct {
		prepare func()
		reason  Reason
	}{
		"nothing is served": {func() { h.files = map[string][]byte{} }, ReasonFetch},
		"a signature of another key": {func() {
			h.sign(h.publish(3, galleryNow.Add(72*time.Hour), nil, nil), otherKey)
		}, ReasonSignature},
		"an expired catalog":                  {func() { h.publish(3, galleryNow.Add(-time.Minute), nil, nil) }, ReasonExpired},
		"a catalog not a catalog":             {func() { h.sign([]byte(`{"format":9}`), h.priv) }, ReasonParse},
		"an app that is not the pinned file":  {badApp, ReasonApp},
		"a skill that is not the pinned file": {badSkill, ReasonApp},
	} {
		h.files = map[string][]byte{}
		tt.prepare()
		_, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...)
		refusal(t, err, KindGallery, tt.reason)
		w.unchanged(before)
		if w.storedSequence() != 50 || w.storedApps(oldRunning) != "app:stock,skill:old-skill" {
			t.Fatalf("%s: the stored catalog changed", name)
		}
	}
	if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...); err == nil {
		t.Fatal("the last bad catalog saved")
	}
	h.files = map[string][]byte{}
	h.publish(3, galleryNow.Add(72*time.Hour), []string{"crm"}, nil)
	if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...); err != nil {
		t.Fatalf("the retry once the catalog is right: %v", err)
	}
}

func TestTheProbeGoesOutThroughTheEgressPolicyOfTheCandidate(t *testing.T) {
	w := newWorld(t)
	h := newCatalogHost(t)
	h.publish(7, galleryNow.Add(72*time.Hour), nil, nil)
	log := newProbeLog()
	s := w.galleryService(host(t, nil, nil), h, log)
	before := w.counts()
	_, err := w.saveGallery(s, Proof{}, galleryChange(h, "public")...)
	refusal(t, err, KindGallery, ReasonFetch)
	w.unchanged(before)
	if h.requests() != 0 {
		t.Fatalf("a public policy reached a loopback gallery: %d requests", h.requests())
	}
	if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...); err != nil {
		t.Fatal(err)
	}
}

func TestAChangeThatLeavesTheGalleryAsItWasFetchesNothing(t *testing.T) {
	w := newWorld(t)
	h := newCatalogHost(t)
	h.publish(7, galleryNow.Add(72*time.Hour), nil, nil)
	log := newProbeLog()
	s := w.galleryService(host(t, nil, nil), h, log)
	if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...); err != nil {
		t.Fatal(err)
	}
	calls, requests, events := log.calls, h.requests(), w.events()
	if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...); err != nil {
		t.Fatal(err)
	}
	if log.calls != calls || h.requests() != requests || w.events() != events {
		t.Fatalf("the same gallery again: %d probes, %d requests, %d events", log.calls-calls, h.requests()-requests, w.events()-events)
	}
}

func TestTheCommitChecksAgainWhatTheProbeAssumed(t *testing.T) {
	setup := func(t *testing.T) (*world, *catalogHost, *probeLog, *Service) {
		w := newWorld(t)
		h := newCatalogHost(t)
		h.publish(7, galleryNow.Add(time.Hour), nil, nil)
		log := newProbeLog()
		return w, h, log, w.galleryService(host(t, nil, nil), h, log)
	}
	t.Run("the operator is lost", func(t *testing.T) {
		w, h, log, s := setup(t)
		log.after = func() { w.exec(`UPDATE users SET disabled_at = '2026-12-05T00:00:00Z' WHERE id = ?`, w.op) }
		before := w.counts()
		_, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...)
		if !errors.Is(err, ErrNotOperator) {
			t.Fatalf("%v", err)
		}
		w.unchanged(before)
	})
	t.Run("a setting the candidate depends on moves", func(t *testing.T) {
		w, h, log, s := setup(t)
		if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...); err != nil {
			t.Fatal(err)
		}
		second, _, _ := ed25519.GenerateKey(rand.Reader)
		log.after = func() { w.exec(`UPDATE server_settings SET value = '10.0.0.0/8' WHERE name = 'app_gallery_egress'`) }
		before := w.counts()
		_, err := w.saveGallery(s, Proof{}, Set("app_gallery_key", h.key()+","+base64.StdEncoding.EncodeToString(second)))
		refusal(t, err, KindGallery, ReasonChanged)
		w.unchanged(before)
	})
	t.Run("the catalog expires", func(t *testing.T) {
		w, h, log, s := setup(t)
		log.after = func() { log.clock = galleryNow.Add(2 * time.Hour) }
		before := w.counts()
		_, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...)
		refusal(t, err, KindGallery, ReasonExpired)
		w.unchanged(before)
	})
	t.Run("another refresh raises the floor of the same gallery", func(t *testing.T) {
		w, h, log, s := setup(t)
		h.publish(5, galleryNow.Add(72*time.Hour), nil, nil)
		running := w.running(h, galleryNow)
		if _, err := running.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		h.publish(6, galleryNow.Add(72*time.Hour), nil, nil)
		log.after = func() {
			h.publish(9, galleryNow.Add(72*time.Hour), nil, nil)
			if _, err := running.Refresh(context.Background()); err != nil {
				t.Error(err)
			}
			h.publish(6, galleryNow.Add(72*time.Hour), nil, nil)
		}
		before := w.counts()
		_, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...)
		refusal(t, err, KindGallery, ReasonRollback)
		w.unchanged(before)
	})
}

func TestTheRollbackFloorOfAGalleryHoldsThroughAKeyRotationAnEgressEditAndAReEnable(t *testing.T) {
	w := newWorld(t)
	h := newCatalogHost(t)
	h.publish(50, galleryNow.Add(72*time.Hour), []string{"crm"}, nil)
	if _, err := w.running(h, galleryNow).Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	log := newProbeLog()
	s := w.galleryService(host(t, nil, nil), h, log)
	second, _, _ := ed25519.GenerateKey(rand.Reader)
	rotated := h.key() + "," + base64.StdEncoding.EncodeToString(second)
	h.publish(40, galleryNow.Add(72*time.Hour), []string{"crm"}, nil)
	before := w.counts()

	_, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, Set("app_gallery_url", h.url()), Set("app_gallery_key", rotated), Set("app_gallery_egress", "any"))
	refusal(t, err, KindGallery, ReasonRollback)
	_, err = w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...)
	refusal(t, err, KindGallery, ReasonRollback)
	w.unchanged(before)

	h.publish(50, galleryNow.Add(72*time.Hour), []string{"crm"}, nil)
	if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...); err != nil {
		t.Fatalf("the catalog the floor was made from: %v", err)
	}
	if _, err := w.saveGallery(s, Proof{}, Clear("app_gallery_url"), Clear("app_gallery_key"), Clear("app_gallery_egress")); err != nil {
		t.Fatalf("turning it off: %v", err)
	}
	if w.storedSequence() != 50 {
		t.Fatal("turning the gallery off lost its floor")
	}
	h.publish(40, galleryNow.Add(72*time.Hour), []string{"crm"}, nil)
	_, err = w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...)
	refusal(t, err, KindGallery, ReasonRollback)
}

func TestClearingTheGalleryIsOneChangeAndAPinnedPartRefusesIt(t *testing.T) {
	w := newWorld(t)
	h := newCatalogHost(t)
	h.publish(7, galleryNow.Add(72*time.Hour), nil, nil)
	log := newProbeLog()
	s := w.galleryService(host(t, nil, nil), h, log)
	if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...); err != nil {
		t.Fatal(err)
	}
	before := w.counts()
	_, err := w.saveGallery(s, Proof{}, Clear("app_gallery_url"))
	refusal(t, err, KindInvalid, ReasonCombination)
	_, err = w.saveGallery(s, Proof{}, Clear("app_gallery_key"))
	refusal(t, err, KindInvalid, ReasonCombination)
	w.unchanged(before)
	calls := log.calls
	if _, err := w.saveGallery(s, Proof{}, Clear("app_gallery_url"), Clear("app_gallery_key"), Clear("app_gallery_egress")); err != nil {
		t.Fatal(err)
	}
	if log.calls != calls || w.rows() != 0 {
		t.Fatalf("clearing probed %d times and left %d rows", log.calls-calls, w.rows())
	}

	pinned := w.galleryService(host(t, []string{"-app-gallery-url", h.url(), "-app-gallery-key", h.key()}, nil), h, newProbeLog())
	_, err = w.saveGallery(pinned, Proof{}, Clear("app_gallery_url"), Clear("app_gallery_key"), Clear("app_gallery_egress"))
	refusal(t, err, KindPinned, "")
	_, err = w.saveGallery(pinned, Proof{}, Clear("app_gallery_url"))
	refusal(t, err, KindPinned, "")
}

func TestARestartInstallsTheNewGalleryAloneAndAnOlderCatalogOfItIsRefused(t *testing.T) {
	w := newWorld(t)
	oldHost, newHost := newCatalogHost(t), newCatalogHost(t)
	oldHost.publish(50, galleryNow.Add(72*time.Hour), []string{"stock"}, []string{"old-skill"})
	oldSvc := w.running(oldHost, galleryNow)
	if _, err := oldSvc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	newHost.publish(3, galleryNow.Add(72*time.Hour), []string{"crm"}, []string{"sales-email"})
	log := newProbeLog()
	s := w.galleryService(host(t, nil, nil), newHost, log)
	if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(newHost, "any")...); err != nil {
		t.Fatalf("a different gallery may start lower: %v", err)
	}
	if got := w.storedApps(oldSvc); got != "app:stock,skill:old-skill" || w.storedSequence() != 50 {
		t.Fatalf("before the restart the old catalog stays: %s at %d", got, w.storedSequence())
	}

	newHost.publish(2, galleryNow.Add(72*time.Hour), []string{"crm"}, nil)
	svc, _ := w.restart(host(t, nil, nil), newHost, galleryNow)
	if _, err := svc.Refresh(context.Background()); gallery.CodeOf(err) != gallery.CodeRollback {
		t.Fatalf("a catalog older than the one checked at the change: %v", err)
	}
	if got := w.storedApps(svc); got != "app:stock,skill:old-skill" {
		t.Fatalf("a refused refresh replaced the old catalog: %s", got)
	}

	newHost.publish(3, galleryNow.Add(72*time.Hour), []string{"crm"}, []string{"sales-email"})
	svc, _ = w.restart(host(t, nil, nil), newHost, galleryNow)
	if _, err := svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.storedApps(svc); got != "app:crm,skill:sales-email" || w.storedSequence() != 3 {
		t.Fatalf("after the restart: %s at %d", got, w.storedSequence())
	}
	if w.count(`SELECT count(*) FROM gallery_pending`) != 0 {
		t.Fatal("the staged catalog outlived its activation")
	}
	var url string
	_ = w.db.QueryRow(`SELECT gallery_url FROM gallery_state`).Scan(&url)
	if url != newHost.url() {
		t.Fatalf("the stored catalog belongs to %q", url)
	}
}

func TestAStagedCatalogThatExpiredBeforeTheRestartLeavesTheOldFloor(t *testing.T) {
	w := newWorld(t)
	oldHost, newHost := newCatalogHost(t), newCatalogHost(t)
	oldHost.publish(50, galleryNow.Add(24*time.Hour*30), nil, nil)
	if _, err := w.running(oldHost, galleryNow).Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	newHost.publish(3, galleryNow.Add(time.Hour), nil, nil)
	log := newProbeLog()
	s := w.galleryService(host(t, nil, nil), newHost, log)
	if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(newHost, "any")...); err != nil {
		t.Fatal(err)
	}
	later := galleryNow.Add(3 * time.Hour)
	newHost.publish(4, later.Add(72*time.Hour), nil, nil)
	svc, _ := w.restart(host(t, nil, nil), newHost, later)
	if w.count(`SELECT count(*) FROM gallery_pending`) != 0 {
		t.Fatal("an expired staged catalog was kept")
	}
	if _, err := svc.Refresh(context.Background()); gallery.CodeOf(err) != gallery.CodeRollback {
		t.Fatalf("the old gallery's floor no longer holds: %v", err)
	}
}

func TestAHostPinAddedBetweenBootsDropsTheStagedSwitch(t *testing.T) {
	w := newWorld(t)
	oldHost, newHost, hostGallery := newCatalogHost(t), newCatalogHost(t), newCatalogHost(t)
	oldHost.publish(50, galleryNow.Add(72*time.Hour), []string{"stock"}, nil)
	oldSvc := w.running(oldHost, galleryNow)
	if _, err := oldSvc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	newHost.publish(3, galleryNow.Add(72*time.Hour), []string{"crm"}, nil)
	log := newProbeLog()
	s := w.galleryService(host(t, nil, nil), newHost, log)
	if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(newHost, "any")...); err != nil {
		t.Fatal(err)
	}
	hostGallery.publish(3, galleryNow.Add(72*time.Hour), []string{"hosted"}, nil)
	pinned := host(t, []string{"-app-gallery-url", hostGallery.url(), "-app-gallery-key", hostGallery.key(), "-app-gallery-egress", "any"}, nil)
	svc, applied := w.restart(pinned, hostGallery, galleryNow)
	if applied.AppGalleryURL != hostGallery.url() {
		t.Fatalf("the host's gallery lost: %s", applied.AppGalleryURL)
	}
	if w.count(`SELECT count(*) FROM gallery_pending`) != 0 {
		t.Fatal("a staged switch for a gallery the host no longer allows was kept")
	}
	if _, err := svc.Refresh(context.Background()); gallery.CodeOf(err) != gallery.CodeRollback {
		t.Fatalf("the host's gallery started below the floor: %v", err)
	}
	if got := w.storedApps(svc); got != "app:stock" {
		t.Fatalf("%s", got)
	}
}

func TestARestartKeepsTheSavedGalleryWhenAnUnrelatedSavedValueFailsTheCombination(t *testing.T) {
	w := newWorld(t)
	h := newCatalogHost(t)
	h.publish(7, galleryNow.Add(72*time.Hour), nil, nil)
	log := newProbeLog()
	s := w.galleryService(host(t, nil, nil), h, log, "smtp_host")
	if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "10.0.0.0/8,127.0.0.1")...); err != nil {
		t.Fatal(err)
	}
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('smtp_host', 'smtp.example.org', 'x')`)
	restarted := w.galleryService(host(t, nil, nil), h, newProbeLog(), "smtp_host")
	cfg, err := restarted.Overlay(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AppGalleryURL != h.url() || cfg.AppGalleryEgress != "10.0.0.0/8,127.0.0.1" || cfg.SMTPHost != "" {
		t.Fatalf("%+v", cfg)
	}
}

func TestAHostPinnedGallerySettingIsNeverChangedWhateverIsConfirmedOrProbed(t *testing.T) {
	w := newWorld(t)
	h := newCatalogHost(t)
	h.publish(7, galleryNow.Add(72*time.Hour), nil, nil)
	log := newProbeLog()
	s := w.galleryService(host(t, []string{"-app-gallery-url", h.url(), "-app-gallery-key", h.key(), "-app-gallery-egress", "public"}, nil), h, log)
	for _, change := range []Change{Set("app_gallery_egress", "any"), Set("app_gallery_url", h.url()+"/other"), Set("app_gallery_key", h.key()), Clear("app_gallery_egress")} {
		_, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, change)
		refusal(t, err, KindPinned, "")
	}
	if got := find(t, s, "app_gallery_egress"); got.Value != "public" || got.Source != SourceHost || got.Editable {
		t.Fatalf("%+v", got)
	}
	if log.calls != 0 || h.requests() != 0 || w.rows() != 0 || w.events() != 0 {
		t.Fatalf("%d probes, %d requests, %d rows, %d events", log.calls, h.requests(), w.rows(), w.events())
	}
}

func TestTheCheckedSequenceIsTheFloorOfTheFirstRefreshWhateverIsStored(t *testing.T) {
	for name, stored := range map[string]bool{"nothing stored yet": false, "the same gallery stored lower": true} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			h := newCatalogHost(t)
			if stored {
				h.publish(4, galleryNow.Add(72*time.Hour), nil, nil)
				if _, err := w.running(h, galleryNow).Refresh(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			h.publish(10, galleryNow.Add(72*time.Hour), nil, nil)
			s := w.galleryService(host(t, nil, nil), h, newProbeLog())
			if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...); err != nil {
				t.Fatal(err)
			}
			h.publish(9, galleryNow.Add(72*time.Hour), nil, nil)
			svc, _ := w.restart(host(t, nil, nil), h, galleryNow)
			if _, err := svc.Refresh(context.Background()); gallery.CodeOf(err) != gallery.CodeRollback {
				t.Fatalf("a catalog older than the one checked: %v", err)
			}
			h.publish(10, galleryNow.Add(72*time.Hour), nil, nil)
			if _, err := svc.Refresh(context.Background()); err != nil {
				t.Fatalf("the catalog that was checked: %v", err)
			}
		})
	}
}

func TestARefreshOfTheRunningGalleryKeepsTheSwitchStagedForTheNextStart(t *testing.T) {
	w := newWorld(t)
	oldHost, newHost := newCatalogHost(t), newCatalogHost(t)
	oldHost.publish(50, galleryNow.Add(72*time.Hour), []string{"stock"}, nil)
	running := w.running(oldHost, galleryNow)
	if _, err := running.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	newHost.publish(3, galleryNow.Add(72*time.Hour), []string{"crm"}, nil)
	s := w.galleryService(host(t, nil, nil), newHost, newProbeLog())
	if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(newHost, "any")...); err != nil {
		t.Fatal(err)
	}
	oldHost.publish(51, galleryNow.Add(72*time.Hour), []string{"stock"}, nil)
	if _, err := running.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.count(`SELECT count(*) FROM gallery_pending`) != 1 {
		t.Fatal("a refresh of the gallery in use removed the switch staged for the next start")
	}
	svc, _ := w.restart(host(t, nil, nil), newHost, galleryNow)
	if _, err := svc.Refresh(context.Background()); err != nil {
		t.Fatalf("the switch the operator verified: %v", err)
	}
	if got := w.storedApps(svc); got != "app:crm" {
		t.Fatal(got)
	}
}

func TestAWideningThatAnotherSaveCreatedDuringTheProbeNeedsThePhraseAgain(t *testing.T) {
	w := newWorld(t)
	h := newCatalogHost(t)
	h.publish(7, galleryNow.Add(72*time.Hour), nil, nil)
	log := newProbeLog()
	s := w.galleryService(host(t, nil, nil), h, log)
	if _, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, galleryChange(h, "any")...); err != nil {
		t.Fatal(err)
	}
	log.after = func() {
		log.after = nil
		if _, err := w.saveGallery(s, Proof{}, Set("app_gallery_egress", "public,127.0.0.1")); err != nil {
			t.Fatal(err)
		}
	}
	_, err := w.saveGallery(s, Proof{}, Set("app_gallery_egress", "127.0.0.1,10.0.0.0/8"))
	refusal(t, err, KindConfirm, ReasonPhrase)
}

func TestAGalleryChangeBatchedWithAnUnreceiptedRetentionCutFetchesNothing(t *testing.T) {
	w := newWorld(t)
	h := newCatalogHost(t)
	h.publish(7, galleryNow.Add(72*time.Hour), []string{"crm"}, nil)
	log := newProbeLog()
	s := w.galleryService(host(t, nil, nil), h, log, "audit_retention")
	w.auditEventsAt(savedAt.Add(-40*day), 3)
	before := w.snapshot()
	staged := w.count(`SELECT count(*) FROM gallery_pending`)
	_, err := w.saveGallery(s, Proof{Confirm: EgressPhrase}, append(galleryChange(h, "any"), Set("audit_retention", "30"))...)
	wantReceiptRefusal(t, err, "audit_retention", 3)
	if log.calls != 0 || h.requests() != 0 {
		t.Fatalf("a refused batch was probed: %d probes, %d requests", log.calls, h.requests())
	}
	w.wantUnchanged(before)
	if got := w.count(`SELECT count(*) FROM gallery_pending`); got != staged {
		t.Fatalf("%d staged, was %d", got, staged)
	}
}

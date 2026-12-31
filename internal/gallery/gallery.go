package gallery

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/skills"
)

const (
	CodeUnreachable      = "gallery_unreachable"
	CodeSignatureInvalid = "gallery_signature_invalid"
	CodeCatalogInvalid   = "gallery_catalog_invalid"
	CodeRollback         = "gallery_rollback"
	CodeExpired          = "gallery_expired"
	CodeAppInvalid       = "gallery_app_invalid"
	CodeRefreshRunning   = "gallery_refresh_running"
	CodeListingChanging  = "gallery_listing_changing"
	CatalogFormat        = 2
	MaxSkills            = 200
	MaxCatalogBytes      = 1 << 20
	MaxSignatureBytes    = 1 << 10
	MaxAppBytes          = 1 << 20
	MaxApps              = 200
	MaxCategories        = 8
	MaxKeys              = 2
	maxSequence          = 1 << 53
	requestTimeout       = 30 * time.Second
	refreshTimeout       = 5 * time.Minute
	DefaultInterval      = 24 * time.Hour
	timeLayout           = time.RFC3339
	catalogFile          = "catalog.json"
	signatureFile        = "catalog.json.sig"
	appPathFormat        = "apps/%s-%d.json"
	signatureKeyIDBytes  = 8
)

var StoredCodes = []string{CodeUnreachable, CodeSignatureInvalid, CodeCatalogInvalid, CodeRollback, CodeExpired, CodeAppInvalid}

var (
	idPattern       = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	categoryPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	hashPattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	errTooLarge     = errors.New("the answer is larger than the limit")
)

type Error struct {
	Code   string
	Detail string
	Err    error
}

func (e *Error) Error() string {
	msg := e.Code + ": " + e.Detail
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *Error) Unwrap() error { return e.Err }

func fail(code string, err error, format string, args ...any) *Error {
	return &Error{Code: code, Detail: fmt.Sprintf(format, args...), Err: err}
}

func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

type Options struct {
	URL      string
	Keys     []ed25519.PublicKey
	Client   *http.Client
	Now      func() time.Time
	Interval time.Duration
}

type Service struct {
	db           *sql.DB
	base         string
	keys         []ed25519.PublicKey
	client       *http.Client
	now          func() time.Time
	interval     time.Duration
	beforeStore  func()
	betweenReads func()
	running      sync.Mutex
	floor        *Floor
	activated    *Triple
	summaries    map[string]ListedApp
	summaryMu    sync.Mutex

	templateVersion int
}

type State struct {
	Sequence      int64
	CatalogSHA256 string
	KeyID         string
	PublishedAt   time.Time
	ExpiresAt     time.Time
	FetchedAt     time.Time
}

type App struct {
	ID               string
	Version          int
	Name             string
	Description      string
	RecommendedSpace string
	Categories       []string
	Template         []byte
	SHA256           string
}

type catalog struct {
	Format      int          `json:"format"`
	Sequence    int64        `json:"sequence"`
	PublishedAt string       `json:"published_at"`
	ExpiresAt   string       `json:"expires_at"`
	Apps        []entry      `json:"apps"`
	Skills      []skillEntry `json:"skills,omitzero"`
}

type entry struct {
	ID                 string   `json:"id"`
	Version            int      `json:"version"`
	Name               string   `json:"name"`
	Description        string   `json:"description"`
	RecommendedSpace   string   `json:"recommended_space"`
	Categories         []string `json:"categories"`
	MinTemplateVersion int      `json:"min_template_version"`
	Path               string   `json:"path"`
	SHA256             string   `json:"sha256"`
	Size               int64    `json:"size"`
}

type skillEntry struct {
	ID          string   `json:"id"`
	Version     int      `json:"version"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Categories  []string `json:"categories"`
	Path        string   `json:"path"`
	SHA256      string   `json:"sha256"`
	Size        int64    `json:"size"`
}

type GallerySkill struct {
	ID          string   `json:"id"`
	Version     int      `json:"version"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Categories  []string `json:"categories" apitypes:"nonnull"`
	Body        string   `json:"body"`
	Revision    string   `json:"revision"`
	Updates     []int64  `json:"updates" apitypes:"nonnull"`
	Source      string   `json:"-"`
	SHA256      string   `json:"-"`
}

type SkillGalleryList struct {
	Skills []GallerySkill `json:"skills" apitypes:"nonnull"`
}

func NewClient(policy egress.Policy) *http.Client {
	return newClient(policy, requestTimeout)
}

func newClient(policy egress.Policy, timeout time.Duration) *http.Client {
	return policy.Client(timeout)
}

func New(db *sql.DB, opts Options) (*Service, error) {
	u, err := url.Parse(opts.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("gallery: want an https URL with no credentials, query or fragment")
	}
	if len(opts.Keys) < 1 || len(opts.Keys) > MaxKeys {
		return nil, fmt.Errorf("gallery: want one or two public keys, got %d", len(opts.Keys))
	}
	for _, k := range opts.Keys {
		if len(k) != ed25519.PublicKeySize {
			return nil, errors.New("gallery: a public key is not an Ed25519 key")
		}
	}
	if opts.Client == nil {
		return nil, errors.New("gallery: a client is required")
	}
	s := &Service{db: db, base: canonicalAddress(opts.URL), keys: opts.Keys, client: opts.Client, now: opts.Now, interval: opts.Interval, templateVersion: apps.TemplateVersion}
	if s.now == nil {
		s.now = time.Now
	}
	if s.interval <= 0 {
		s.interval = DefaultInterval
	}
	return s, nil
}

func (s *Service) Start(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			if _, err := s.Refresh(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("app gallery: refresh failed", "code", CodeOf(err), "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

type Hook func(tx *sql.Tx, st State) error

func (s *Service) Refresh(ctx context.Context) (State, error) {
	return s.RefreshWith(ctx, nil)
}

func (s *Service) RefreshWith(ctx context.Context, inTx Hook) (State, error) {
	if !s.running.TryLock() {
		return State{}, fail(CodeRefreshRunning, nil, "a refresh is already running")
	}
	defer s.running.Unlock()
	st, err := s.refresh(ctx, inTx)
	if err != nil {
		s.recordFailure(ctx, err)
	}
	return st, err
}

type snapshot struct {
	cat   parsed
	hash  string
	keyID string
}

func (s *Service) fetchCatalog(ctx context.Context) (snapshot, error) {
	raw, err := s.get(ctx, catalogFile, MaxCatalogBytes)
	if err != nil {
		return snapshot{}, s.fetchError(err, CodeCatalogInvalid)
	}
	sig, err := s.get(ctx, signatureFile, MaxSignatureBytes)
	if err != nil {
		return snapshot{}, s.fetchError(err, CodeSignatureInvalid)
	}
	keyID, err := s.verify(raw, sig)
	if err != nil {
		return snapshot{}, err
	}
	cat, err := s.parse(raw)
	if err != nil {
		return snapshot{}, err
	}
	sum := sha256.Sum256(raw)
	return snapshot{cat: cat, hash: hex.EncodeToString(sum[:]), keyID: keyID}, nil
}

func (s *Service) refresh(ctx context.Context, inTx Hook) (State, error) {
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	snap, err := s.fetchCatalog(ctx)
	if err != nil {
		return State{}, err
	}
	if same, err := s.compare(ctx, s.db, snap.cat.Sequence, snap.hash); err != nil {
		return State{}, err
	} else if same {
		return s.touch(ctx, snap, inTx)
	}
	list, err := s.fetchApps(ctx, snap.cat)
	if err != nil {
		return State{}, err
	}
	skillList, err := s.fetchSkills(ctx, snap.cat)
	if err != nil {
		return State{}, err
	}
	if s.beforeStore != nil {
		s.beforeStore()
	}
	return s.store(ctx, snap.cat, snap.hash, snap.keyID, list, skillList, inTx)
}

func (s *Service) recordFailure(ctx context.Context, err error) {
	code := CodeOf(err)
	if ctx.Err() != nil || !slices.Contains(StoredCodes, code) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.mark(ctx, s.db, code); err != nil {
		slog.Warn("app gallery: the last error could not be stored", "error", err)
	}
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (s *Service) mark(ctx context.Context, x execer, code string) error {
	var stored any
	if code != "" {
		stored = code
	}
	_, err := x.ExecContext(ctx, `INSERT INTO gallery_refresh (id, attempted_at, error_code) VALUES (1, ?, ?)
		ON CONFLICT (id) DO UPDATE SET attempted_at = excluded.attempted_at, error_code = excluded.error_code`,
		s.now().UTC().Format(timeLayout), stored)
	return err
}

type Attempt struct {
	At        time.Time
	ErrorCode string
}

func (s *Service) LastAttempt(ctx context.Context) (Attempt, bool, error) {
	var at string
	var code sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT attempted_at, error_code FROM gallery_refresh WHERE id = 1`).Scan(&at, &code)
	if errors.Is(err, sql.ErrNoRows) {
		return Attempt{}, false, nil
	}
	if err != nil {
		return Attempt{}, false, err
	}
	when, err := time.Parse(timeLayout, at)
	if err != nil {
		return Attempt{}, false, err
	}
	return Attempt{At: when, ErrorCode: code.String}, true, nil
}

func (s *Service) fetchError(err error, tooLarge string) error {
	if errors.Is(err, errTooLarge) {
		return fail(tooLarge, err, "the answer is larger than its limit")
	}
	return fail(CodeUnreachable, err, "the gallery could not be read")
}

func (s *Service) get(ctx context.Context, path string, limit int64) ([]byte, error) {
	target, err := url.JoinPath(s.base, path)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errTooLarge
	}
	return body, nil
}

func (s *Service) verify(raw, sig []byte) (string, error) {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || len(decoded) != ed25519.SignatureSize {
		return "", fail(CodeSignatureInvalid, nil, "the signature is not a base64 Ed25519 signature")
	}
	for _, key := range s.keys {
		if ed25519.Verify(key, raw, decoded) {
			sum := sha256.Sum256(key)
			return hex.EncodeToString(sum[:signatureKeyIDBytes]), nil
		}
	}
	return "", fail(CodeSignatureInvalid, nil, "no trusted key made this signature")
}

type parsed struct {
	catalog
	publishedAt time.Time
	expiresAt   time.Time
}

func decodeStrict(raw []byte, into any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one JSON value")
	}
	return nil
}

func (s *Service) parse(raw []byte) (parsed, error) {
	var c catalog
	if err := decodeStrict(raw, &c); err != nil {
		return parsed{}, fail(CodeCatalogInvalid, err, "the catalog is not valid")
	}
	invalid := func(format string, args ...any) (parsed, error) {
		return parsed{}, fail(CodeCatalogInvalid, nil, format, args...)
	}
	if c.Format != 1 && c.Format != CatalogFormat {
		return invalid("format %d is not supported", c.Format)
	}
	if c.Sequence < 1 || c.Sequence > maxSequence {
		return invalid("the sequence is out of range")
	}
	published, err := time.Parse(timeLayout, c.PublishedAt)
	if err != nil {
		return invalid("published_at is not a time")
	}
	expires, err := time.Parse(timeLayout, c.ExpiresAt)
	if err != nil || !expires.After(published) {
		return invalid("expires_at is not a time after published_at")
	}
	if !s.now().Before(expires) {
		return parsed{}, fail(CodeExpired, nil, "the catalog expired")
	}
	if c.Apps == nil {
		return invalid("apps is required")
	}
	if len(c.Apps) > MaxApps {
		return invalid("more than %d apps", MaxApps)
	}
	if c.Format == 1 && c.Skills != nil {
		return invalid("skills require format 2")
	}
	if c.Format == 2 && c.Skills == nil {
		return invalid("skills is required")
	}
	if len(c.Skills) > MaxSkills {
		return invalid("too many skills")
	}
	skillSeen := map[string]bool{}
	for _, e := range c.Skills {
		if err := e.check(); err != nil {
			return parsed{}, fail(CodeCatalogInvalid, err, "a skill of the catalog is not valid")
		}
		if skillSeen[e.ID] {
			return invalid("the skill %q is listed twice", e.ID)
		}
		skillSeen[e.ID] = true
	}
	seen := map[string]bool{}
	for _, e := range c.Apps {
		if err := e.check(); err != nil {
			return parsed{}, fail(CodeCatalogInvalid, err, "an app of the catalog is not valid")
		}
		if seen[e.ID] {
			return invalid("the app %q is listed twice", e.ID)
		}
		seen[e.ID] = true
	}
	return parsed{catalog: c, publishedAt: published.UTC(), expiresAt: expires.UTC()}, nil
}

func (e entry) check() error {
	switch {
	case !idPattern.MatchString(e.ID) || e.Version < 1:
		return errors.New("an id is lowercase letters, digits and -, and a version is from 1")
	case strings.TrimSpace(e.Name) == "" || strings.TrimSpace(e.Description) == "":
		return errors.New("a name and a description are required")
	case e.RecommendedSpace != "private" && e.RecommendedSpace != "shared":
		return errors.New("recommended_space is private or shared")
	case e.MinTemplateVersion < 1:
		return errors.New("min_template_version is from 1")
	case e.Path != fmt.Sprintf(appPathFormat, e.ID, e.Version):
		return errors.New("path is apps/<id>-<version>.json")
	case !hashPattern.MatchString(e.SHA256):
		return errors.New("sha256 is 64 lowercase hex digits")
	case e.Size < 1 || e.Size > MaxAppBytes:
		return errors.New("size is out of range")
	case e.Categories == nil:
		return errors.New("categories is required")
	case len(e.Categories) > MaxCategories:
		return errors.New("too many categories")
	}
	for _, c := range e.Categories {
		if !categoryPattern.MatchString(c) {
			return errors.New("a category is lowercase letters, digits and -")
		}
	}
	return nil
}

func (e skillEntry) check() error {
	if len(e.ID) < 2 || !idPattern.MatchString(e.ID) || e.Version < 1 || e.Path != fmt.Sprintf("skills/%s-%d.md", e.ID, e.Version) || !hashPattern.MatchString(e.SHA256) || e.Size < 1 || e.Size > skills.MaxBody || e.Categories == nil || len(e.Categories) > MaxCategories {
		return errors.New("invalid skill metadata")
	}
	for _, c := range e.Categories {
		if !categoryPattern.MatchString(c) {
			return errors.New("invalid category")
		}
	}
	return skills.ValidateInput(skills.Input{Name: e.ID, Title: e.Title, Description: e.Description, Body: "placeholder"})
}

func (e skillEntry) verify(raw []byte) error {
	sum := sha256.Sum256(raw)
	if int64(len(raw)) != e.Size || hex.EncodeToString(sum[:]) != e.SHA256 || strings.HasPrefix(string(raw), "---\n") || strings.HasPrefix(string(raw), "---\r\n") {
		return fail(CodeAppInvalid, nil, "skill does not match catalog")
	}
	if err := skills.ValidateInput(skills.Input{Name: e.ID, Title: e.Title, Description: e.Description, Body: string(raw)}); err != nil {
		return fail(CodeAppInvalid, err, "invalid skill")
	}
	return nil
}

func (s *Service) fetchSkills(ctx context.Context, c parsed) ([]GallerySkill, error) {
	out := []GallerySkill{}
	for _, e := range c.Skills {
		raw, err := s.get(ctx, e.Path, skills.MaxBody)
		if err != nil {
			if errors.Is(err, errTooLarge) {
				return nil, fail(CodeAppInvalid, err, "skill too large")
			}
			return nil, fail(CodeUnreachable, err, "skill could not be read")
		}
		if err := e.verify(raw); err != nil {
			return nil, err
		}
		out = append(out, GallerySkill{ID: e.ID, Version: e.Version, Title: e.Title, Description: e.Description, Categories: e.Categories, Body: string(raw), SHA256: e.SHA256})
	}
	return out, nil
}

func (s *Service) fetchApps(ctx context.Context, c parsed) ([]App, error) {
	var out []App
	for _, e := range c.Apps {
		if e.MinTemplateVersion > s.templateVersion {
			continue
		}
		raw, err := s.get(ctx, e.Path, MaxAppBytes)
		if err != nil {
			if errors.Is(err, errTooLarge) {
				return nil, fail(CodeAppInvalid, err, "the app %q is larger than its limit", e.ID)
			}
			return nil, fail(CodeUnreachable, err, "the app %q could not be read", e.ID)
		}
		app, err := e.verify(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, app)
	}
	return out, nil
}

func (e entry) verify(raw []byte) (App, error) {
	bad := func(err error, format string, args ...any) (App, error) {
		return App{}, fail(CodeAppInvalid, err, format, args...)
	}
	sum := sha256.Sum256(raw)
	if int64(len(raw)) != e.Size || hex.EncodeToString(sum[:]) != e.SHA256 {
		return bad(nil, "the app %q is not the file the catalog pinned", e.ID)
	}
	t, err := apps.ParseTemplate(raw)
	if err != nil {
		return bad(err, "the app %q is not a valid template", e.ID)
	}
	if t.ID != e.ID || t.Version != e.Version || t.Name != e.Name || t.Description != e.Description || t.RecommendedSpace != e.RecommendedSpace {
		return bad(nil, "the app %q differs from what the catalog says of it", e.ID)
	}
	return App{ID: e.ID, Version: e.Version, Name: t.Name, Description: t.Description, RecommendedSpace: t.RecommendedSpace, Categories: e.Categories, Template: raw, SHA256: e.SHA256}, nil
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Service) compare(ctx context.Context, q queryer, sequence int64, hash string) (same bool, err error) {
	if s.floor != nil {
		switch {
		case sequence < s.floor.Sequence:
			return false, fail(CodeRollback, nil, "the catalog's sequence %d is older than the %d that was checked", sequence, s.floor.Sequence)
		case sequence == s.floor.Sequence && s.floor.SHA256 != "" && hash != s.floor.SHA256:
			return false, fail(CodeRollback, nil, "another catalog has the checked sequence %d", sequence)
		}
	}
	var stored int64
	var storedHash, storedURL string
	var storedVersion int
	err = q.QueryRowContext(ctx, `SELECT sequence, catalog_sha256, template_version, gallery_url FROM gallery_state WHERE id = 1`).Scan(&stored, &storedHash, &storedVersion, &storedURL)
	if err == nil && s.floor != nil && storedURL != "" && canonicalAddress(storedURL) != s.base {
		return false, nil
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	case sequence < stored:
		return false, fail(CodeRollback, nil, "the catalog's sequence %d is older than the stored %d", sequence, stored)
	case sequence == stored && storedHash != hash:
		return false, fail(CodeRollback, nil, "another catalog has the stored sequence %d", stored)
	}
	return sequence == stored && storedVersion == s.templateVersion, nil
}

func (s *Service) touch(ctx context.Context, snap snapshot, inTx Hook) (State, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return State{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE gallery_state SET fetched_at = ?, key_id = ?, gallery_url = ? WHERE id = 1 AND catalog_sha256 = ?`,
		s.now().UTC().Format(timeLayout), snap.keyID, s.base, snap.hash); err != nil {
		return State{}, err
	}
	st, _, err := s.stateOf(ctx, tx)
	if err != nil {
		return State{}, err
	}
	if err := s.consumeActivated(ctx, tx); err != nil {
		return State{}, err
	}
	if err := s.finish(ctx, tx, st, inTx); err != nil {
		return State{}, err
	}
	if err := tx.Commit(); err != nil {
		return State{}, err
	}
	s.floor, s.activated = nil, nil
	return st, nil
}

func (s *Service) finish(ctx context.Context, tx *sql.Tx, st State, inTx Hook) error {
	if err := s.mark(ctx, tx, ""); err != nil {
		return err
	}
	if inTx != nil {
		return inTx(tx, st)
	}
	return nil
}

func (s *Service) store(ctx context.Context, c parsed, hash, keyID string, list []App, skillList []GallerySkill, inTx Hook) (State, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return State{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if !s.now().Before(c.expiresAt) {
		return State{}, fail(CodeExpired, nil, "the catalog expired while its apps were downloaded")
	}
	if _, err := s.compare(ctx, tx, c.Sequence, hash); err != nil {
		return State{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM gallery_apps`); err != nil {
		return State{}, err
	}
	for _, a := range list {
		categories, err := json.Marshal(a.Categories)
		if err != nil {
			return State{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO gallery_apps (id, version, name, description, recommended_space, categories, template, sha256) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			a.ID, a.Version, a.Name, a.Description, a.RecommendedSpace, string(categories), string(a.Template), a.SHA256); err != nil {
			return State{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM gallery_skills`); err != nil {
		return State{}, err
	}
	for _, skill := range skillList {
		categories, err := json.Marshal(skill.Categories)
		if err != nil {
			return State{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO gallery_skills (id, version, title, description, categories, body, sha256) VALUES (?, ?, ?, ?, ?, ?, ?)`, skill.ID, skill.Version, skill.Title, skill.Description, string(categories), skill.Body, skill.SHA256); err != nil {
			return State{}, err
		}
	}
	fetched := s.now().UTC()
	if _, err := tx.ExecContext(ctx, `INSERT INTO gallery_state (id, sequence, catalog_sha256, template_version, key_id, published_at, expires_at, fetched_at, gallery_url) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET sequence = excluded.sequence, catalog_sha256 = excluded.catalog_sha256, template_version = excluded.template_version, key_id = excluded.key_id,
		published_at = excluded.published_at, expires_at = excluded.expires_at, fetched_at = excluded.fetched_at, gallery_url = excluded.gallery_url`,
		c.Sequence, hash, s.templateVersion, keyID, c.publishedAt.Format(timeLayout), c.expiresAt.Format(timeLayout), fetched.Format(timeLayout), s.base); err != nil {
		return State{}, err
	}
	if err := s.consumeActivated(ctx, tx); err != nil {
		return State{}, err
	}
	st := State{Sequence: c.Sequence, CatalogSHA256: hash, KeyID: keyID, PublishedAt: c.publishedAt, ExpiresAt: c.expiresAt, FetchedAt: fetched}
	if err := s.finish(ctx, tx, st, inTx); err != nil {
		return State{}, err
	}
	if err := tx.Commit(); err != nil {
		return State{}, err
	}
	s.floor, s.activated = nil, nil
	return st, nil
}

func (s *Service) State(ctx context.Context) (State, bool, error) {
	return s.stateOf(ctx, s.db)
}

func (s *Service) stateOf(ctx context.Context, q queryer) (State, bool, error) {
	var st State
	var published, expires, fetched string
	err := q.QueryRowContext(ctx, `SELECT sequence, catalog_sha256, key_id, published_at, expires_at, fetched_at FROM gallery_state WHERE id = 1`).
		Scan(&st.Sequence, &st.CatalogSHA256, &st.KeyID, &published, &expires, &fetched)
	if errors.Is(err, sql.ErrNoRows) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, err
	}
	for field, text := range map[*time.Time]string{&st.PublishedAt: published, &st.ExpiresAt: expires, &st.FetchedAt: fetched} {
		if *field, err = time.Parse(timeLayout, text); err != nil {
			return State{}, false, err
		}
	}
	return st, true, nil
}

func (s *Service) Apps(ctx context.Context) ([]App, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, version, name, description, recommended_space, categories, template, sha256 FROM gallery_apps ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []App
	for rows.Next() {
		var a App
		var categories, template string
		if err := rows.Scan(&a.ID, &a.Version, &a.Name, &a.Description, &a.RecommendedSpace, &categories, &template, &a.SHA256); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(categories), &a.Categories); err != nil {
			return nil, err
		}
		a.Template = []byte(template)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Service) Skills(ctx context.Context) ([]GallerySkill, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT g.id, g.version, g.title, g.description, g.categories, g.body, g.sha256, c.gallery_url, c.expires_at, c.catalog_sha256,c.key_id FROM gallery_skills g JOIN gallery_state c ON c.id=1 ORDER BY g.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GallerySkill{}
	for rows.Next() {
		a := GallerySkill{Updates: []int64{}}
		var categories, address, expires, signer string
		if err := rows.Scan(&a.ID, &a.Version, &a.Title, &a.Description, &categories, &a.Body, &a.SHA256, &address, &expires, &a.Revision, &signer); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(categories), &a.Categories); err != nil {
			return nil, err
		}
		expiry, err := time.Parse(timeLayout, expires)
		a.Source = s.skillSource(signer)
		if a.Source == "" || err != nil || !s.now().Before(expiry) || address == "" || canonicalAddress(address) != s.base || fmt.Sprintf("%x", sha256.Sum256([]byte(a.Body))) != a.SHA256 {
			continue
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Service) GalleryTemplate(ctx context.Context, id string, tx *sql.Tx) (apps.GalleryFile, error) {
	if s == nil {
		return apps.GalleryFile{}, apps.ErrGalleryNotFound
	}
	var file apps.GalleryFile
	var expiry, address, signer string
	var q queryer = s.db
	if tx != nil {
		q = tx
	}
	err := q.QueryRowContext(ctx, `
 SELECT a.template, a.sha256, a.version, c.expires_at, c.gallery_url, c.sequence, c.key_id
		FROM gallery_apps a JOIN gallery_state c ON c.id = 1
		WHERE a.id = ?`, id).Scan(&file.Raw, &file.SHA256, &file.Version, &expiry, &address, &file.Sequence, &signer)
	if errors.Is(err, sql.ErrNoRows) {
		return apps.GalleryFile{}, apps.ErrGalleryNotFound
	}
	if err != nil {
		return apps.GalleryFile{}, err
	}
	expiresAt, err := time.Parse(timeLayout, expiry)
	if err != nil {
		return apps.GalleryFile{}, err
	}
	if !s.now().Before(expiresAt) {
		return apps.GalleryFile{}, apps.ErrGalleryNotFound
	}
	if address != "" && canonicalAddress(address) == s.base {
		for _, key := range s.keys {
			sum := sha256.Sum256(key)
			if hex.EncodeToString(sum[:signatureKeyIDBytes]) == signer {
				file.Source = fmt.Sprintf("%x", sha256.Sum256([]byte(s.base+"\x00"+string(key))))
				break
			}
		}
	}
	return file, nil
}

func (s *Service) skillSource(signer string) string {
	for _, key := range s.keys {
		sum := sha256.Sum256(key)
		if hex.EncodeToString(sum[:signatureKeyIDBytes]) == signer {
			return fmt.Sprintf("%x", sha256.Sum256([]byte(s.base+"\x00"+string(key))))
		}
	}
	return ""
}

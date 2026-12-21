package publish

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/ratelimit"
	"taskto.ai/taskto/internal/recordstore"
	"taskto.ai/taskto/internal/retention"
	"taskto.ai/taskto/internal/serverkey"
)

const (
	KindDocument = "document"
	PagePrefix   = "/p/"

	MaxSnapshot = 1 << 20
	MaxTitle    = 200
	MaxSubject  = 1024

	publicReads  = 120
	tokenBytes   = 32
	tokenPurpose = "publication token"
)

var (
	ErrNotFound     = apierr.New(http.StatusNotFound, apierr.CodePublicationNotFound, "publication not found")
	errPublicOff    = apierr.New(http.StatusForbidden, apierr.CodePublicationPublicOff, "public links are off for this workspace")
	errNoPublicURL  = apierr.New(http.StatusConflict, apierr.CodePublicationNoPublicURL, "the server has no public address, so a link can't be made")
	errBundleLarge  = apierr.New(http.StatusRequestEntityTooLarge, apierr.CodePublicationTooLarge, "publication bundle too large", apierr.Params{"max": bundleLimit})
	errTooLarge     = apierr.New(http.StatusRequestEntityTooLarge, apierr.CodePublicationTooLarge, "the document is too large to publish", apierr.Params{"max": MaxSnapshot})
	errExists       = apierr.New(http.StatusConflict, apierr.CodePublicationExists, "this document is already published")
	errAdminOnly    = apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	errNotPublisher = apierr.New(http.StatusForbidden, apierr.CodePublicationNotPublisher, "only the person who published it, or a workspace admin, can update this link")
	errInvalid      = apierr.New(http.StatusBadRequest, apierr.CodePublicationInvalid, "a document's title is 1 to 200 characters, and the publication files must be supported", apierr.Params{"max": MaxTitle})
)

type Publication struct {
	SpaceName    string `json:"space_name,omitempty"`
	CanWrite     bool   `json:"can_write,omitempty"`
	Archived     bool   `json:"archived,omitempty"`
	Automatic    bool   `json:"automatic,omitempty"`
	Indexable    bool   `json:"indexable,omitempty"`
	MemberAccess bool   `json:"member_access,omitempty"`

	Format        string `json:"format,omitempty"`
	ID            int64  `json:"id"`
	SpaceID       int64  `json:"space_id"`
	Kind          string `json:"kind"`
	Subject       string `json:"subject"`
	Title         string `json:"title"`
	Access        string `json:"access"`
	TokenHint     string `json:"token_hint"`
	CreatedBy     *int64 `json:"created_by"`
	CreatedByName string `json:"created_by_name"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
	Views         int64  `json:"views"`
	Ended         bool   `json:"ended"`
	LastOpenedAt  string `json:"last_opened_at,omitempty"`
}

type PublicationCreated struct {
	Publication   Publication `json:"publication"`
	URL           string      `json:"url"`
	SourceChanged *bool       `json:"source_changed,omitempty"`
	SnapshotAt    string      `json:"snapshot_at,omitempty"`
}

type PublicationList struct {
	Enabled      bool          `json:"enabled"`
	Available    bool          `json:"available"`
	Publications []Publication `json:"publications" apitypes:"nonnull"`
}

type WorkspacePublications struct {
	PublicLinks        string        `json:"public_links"`
	Available          bool          `json:"available"`
	PublicFormDailyCap int           `json:"public_form_daily_cap"`
	Publications       []Publication `json:"publications" apitypes:"nonnull"`
}

type PublicPage struct {
	indexable bool

	Format    string `json:"format,omitempty"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	UpdatedAt string `json:"updated_at"`

	Files    []SnapshotFile       `json:"files,omitempty"`
	Messages []ChatMessage        `json:"messages,omitempty"`
	Form     *apps.PublicFormView `json:"form,omitempty"`
}

type PublishRequest struct {
	Automatic    bool `json:"automatic,omitempty"`
	Indexable    bool `json:"indexable,omitempty"`
	MemberAccess bool `json:"member_access,omitempty"`

	Assets   []string `json:"assets,omitempty"`
	Kind     string   `json:"kind"`
	Subject  string   `json:"subject"`
	Title    string   `json:"title"`
	Access   string   `json:"access"`
	Password *string  `json:"password,omitempty"`
}

type Service struct {
	lookupTXT          func(context.Context, string) ([]string, error)
	domains            *ratelimit.Limiter
	db                 *sql.DB
	spaces             *access.Checker
	docs               *knowledge.Store
	key                *serverkey.Key
	publicURL          string
	reads              *ratelimit.Limiter
	assetReads         *ratelimit.Limiter
	accounts           *auth.Service
	unlockPublications *ratelimit.Limiter
	unlockClients      *ratelimit.Limiter
	submitClients      *ratelimit.Limiter
	submitTokens       *ratelimit.Limiter
	forms              Forms
	records            *recordstore.Service
	now                func() time.Time
}

func New(db *sql.DB, spaces *access.Checker, docs *knowledge.Store, key *serverkey.Key, publicURL string) *Service {
	return &Service{lookupTXT: net.DefaultResolver.LookupTXT, domains: ratelimit.New(10, time.Minute, time.Now), db: db, spaces: spaces, docs: docs, key: key, publicURL: publicURL, now: time.Now,
		assetReads: ratelimit.New(64*publicReads, time.Minute, time.Now),
		reads:      ratelimit.New(publicReads, time.Minute, time.Now), unlockPublications: ratelimit.New(10, 15*time.Minute, time.Now), unlockClients: ratelimit.New(30, 15*time.Minute, time.Now),
		submitClients: ratelimit.New(formClientHits, formClientSpan, time.Now), submitTokens: ratelimit.New(publicReads, time.Minute, time.Now)}
}

const columns = `id, space_id, kind, subject, title, access, token_hint, created_by,
	COALESCE((SELECT name FROM users WHERE users.id = publications.created_by), ''), created_at, updated_at, views, automatic, indexable, member_access,
	EXISTS (SELECT 1 FROM publications p JOIN publication_snapshots n ON n.publication_id = p.id WHERE p.id = publications.id AND ` + removedSince + `)`

const removedSince = `(EXISTS (SELECT 1 FROM document_removals r WHERE r.space_id = p.space_id
	AND r.space_generation = p.space_generation AND r.path = p.subject AND r.id > n.removal_seq)
	OR EXISTS (SELECT 1 FROM json_each(n.assets) a WHERE EXISTS (SELECT 1 FROM document_removals r WHERE r.space_id = p.space_id
	AND r.space_generation = p.space_generation AND r.path = n.folder || a.value AND r.id > n.removal_seq)))`

const now = `strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`

type scanner interface{ Scan(dest ...any) error }

type rower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func scan(row scanner, extra ...any) (p Publication, err error) {
	err = row.Scan(append([]any{&p.ID, &p.SpaceID, &p.Kind, &p.Subject, &p.Title, &p.Access, &p.TokenHint, &p.CreatedBy, &p.CreatedByName, &p.CreatedAt, &p.UpdatedAt, &p.Views, &p.Automatic, &p.Indexable, &p.MemberAccess, &p.Ended}, extra...)...)
	p.Format = formatOf(p.Kind, p.Subject)
	return p, err
}

func (s *Service) hash(token string) string {
	return hex.EncodeToString(s.key.MAC(tokenPurpose, []byte(token)))
}

func (s *Service) protectedHash(token string) string {
	return hex.EncodeToString(s.key.MAC("protected publication token", []byte(token)))
}

func (s *Service) hashForMode(token, mode string) string {
	if mode == "public" {
		return s.hash(token)
	}
	return s.protectedHash(token)
}

func (s *Service) link(token string) string { return s.publicURL + PagePrefix + token }

func (s *Service) newToken(mode string) (token, hash string, sealed []byte, err error) {
	raw := make([]byte, tokenBytes)
	if _, err = rand.Read(raw); err != nil {
		return
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	if mode == "conversation" {
		token = chatPrefix + token
		mode = "public"
	}
	hash = s.hashForMode(token, mode)
	sealed, err = s.key.Seal([]byte(token), []byte(hash))
	return
}

func (s *Service) write(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) mayWrite(ctx context.Context, tx *sql.Tx, actor int64, sp access.Space) error {
	cur, err := s.spaces.CheckTx(ctx, tx, actor, sp.ID)
	switch {
	case err != nil:
		return err
	case cur.Generation != sp.Generation || cur.WorkspaceID != sp.WorkspaceID:
		return access.ErrNotFound
	case !cur.Access.Allows(access.Write):
		return knowledge.ErrReadOnly
	}
	return nil
}

func publicLinks(ctx context.Context, q rower, workspace int64) (string, error) {
	var on string
	err := q.QueryRowContext(ctx, `SELECT public_links FROM workspaces WHERE id = ?`, workspace).Scan(&on)
	return on, err
}

func (s *Service) writeSpace(ctx context.Context, actor int64, sp access.Space, publishing bool, fn func(tx *sql.Tx) error) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := s.mayWrite(ctx, tx, actor, sp); err != nil {
			return err
		}
		if publishing {
			switch on, err := publicLinks(ctx, tx, sp.WorkspaceID); {
			case err != nil:
				return err
			case on != "on":
				return errPublicOff
			}
		}
		return fn(tx)
	})
}

const removalBoundary = `COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'document_removals'), 0)`

func RemovalLog(db *sql.DB) func(sp access.Space, path string) error {
	return func(sp access.Space, path string) error {
		res, err := db.ExecContext(context.Background(), `INSERT INTO document_removals (space_id, space_generation, path)
			SELECT id, generation, ? FROM spaces WHERE id = ? AND workspace_id = ? AND (? = 0 OR generation = ?)`,
			path, sp.ID, sp.WorkspaceID, sp.Generation, sp.Generation)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return cmp.Or(err, knowledge.ErrSpaceRemoved)
		}
		return nil
	}
}

func RemovalBatch(db *sql.DB) func(sp access.Space, paths []string) error {
	return func(sp access.Space, paths []string) error {
		ctx := context.Background()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		for _, path := range paths {
			res, err := tx.ExecContext(ctx, `INSERT INTO document_removals (space_id, space_generation, path)
				SELECT id, generation, ? FROM spaces WHERE id = ? AND workspace_id = ? AND (? = 0 OR generation = ?)`,
				path, sp.ID, sp.WorkspaceID, sp.Generation, sp.Generation)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return cmp.Or(err, knowledge.ErrSpaceRemoved)
			}
		}
		return tx.Commit()
	}
}

func cleanTitle(title, subject string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		title = subject[strings.LastIndexByte(subject, '/')+1:]
	}
	if n := utf8.RuneCountInString(title); n < 1 || n > MaxTitle || !utf8.ValidString(title) || strings.ContainsAny(title, "\r\n") {
		return "", errInvalid
	}
	return title, nil
}

func (s *Service) record(ctx context.Context, tx *sql.Tx, actor int64, action string, p Publication, workspace int64) error {
	details := audit.Details{"kind": p.Kind, "access": p.Access, "space_id": p.SpaceID}
	if p.Automatic || p.Indexable || p.MemberAccess {
		details["automatic"], details["indexable"], details["member_access"] = p.Automatic, p.Indexable, p.MemberAccess
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: actor, Action: action,
		TargetType: audit.TargetPublication, Target: p.ID,
		Details: details})
}

func (s *Service) Publish(ctx context.Context, actor int64, sp access.Space, req PublishRequest) (PublicationCreated, error) {
	if (req.Kind != KindDocument && req.Kind != KindAppForm) || req.Subject == "" || len(req.Subject) > MaxSubject {
		return PublicationCreated{}, errInvalid
	}
	if req.Kind == KindAppForm && (strings.TrimSpace(req.Title) == "" || len(req.Assets) != 0) {
		return PublicationCreated{}, errInvalid
	}
	if req.Access == "" {
		req.Access = "public"
	}
	if req.Access != "public" && req.Access != "team" && req.Access != "password" {
		return PublicationCreated{}, errInvalid
	}
	if req.Kind == KindAppForm && (req.Automatic || req.Indexable || req.MemberAccess) || req.Indexable && req.Access != "public" || req.MemberAccess && req.Access != "password" {
		return PublicationCreated{}, errInvalid
	}
	passwordHash, err := s.passwordHash(ctx, req.Access, req.Password)
	if err != nil {
		return PublicationCreated{}, err
	}
	title, err := cleanTitle(req.Title, req.Subject)
	if err != nil {
		return PublicationCreated{}, err
	}
	if s.publicURL == "" {
		return PublicationCreated{}, errNoPublicURL
	}
	var boundary int64
	var snap snapshot
	if req.Kind == KindDocument {
		if knowledge.IsPersonalFile(sp, req.Subject) {
			return PublicationCreated{}, errInvalid
		}
		if err := s.db.QueryRowContext(ctx, `SELECT `+removalBoundary).Scan(&boundary); err != nil {
			return PublicationCreated{}, err
		}
		if snap, err = s.snapshot(ctx, sp, req.Subject, req.Assets); err != nil {
			return PublicationCreated{}, err
		}
	}
	token, hash, sealed, err := s.newToken(req.Access)
	if err != nil {
		return PublicationCreated{}, err
	}
	var created Publication
	err = s.writeSpace(ctx, actor, sp, req.Access != "team", func(tx *sql.Tx) error {
		if req.Kind == KindAppForm {
			if err := s.mayPublishForm(ctx, tx, actor, sp, req.Subject); err != nil {
				return err
			}
		}
		created, err = scan(tx.QueryRowContext(ctx, `
			INSERT INTO publications (workspace_id, space_id, space_generation, kind, subject, token_hash, token_hint, token_sealed, title, created_by, access, password_hash,automatic,indexable,member_access)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,?,?,?) RETURNING `+columns,
			sp.WorkspaceID, sp.ID, sp.Generation, req.Kind, req.Subject, hash, token[len(token)-4:], sealed, title, actor, req.Access, passwordHash, req.Automatic, req.Indexable, req.MemberAccess))
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				return errExists
			}
			return err
		}
		if req.Kind == KindDocument {
			if _, err := tx.ExecContext(ctx, `INSERT INTO publication_snapshots (publication_id, content, source_version, removal_seq, files, assets, folder) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				created.ID, string(snap.Content), snap.Version, boundary, snap.files, snap.assets, strings.TrimSuffix(req.Subject, path.Base(req.Subject))); err != nil {
				return err
			}
		}
		return s.record(ctx, tx, actor, audit.PublicationCreated, created, sp.WorkspaceID)
	})
	if err != nil {
		return PublicationCreated{}, err
	}
	return PublicationCreated{Publication: created, URL: s.link(token)}, nil
}

func live(ctx context.Context, q rower, id int64, sp access.Space, more string, into ...any) (Publication, error) {
	p, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+more+` FROM publications
		WHERE id = ? AND workspace_id = ? AND space_id = ? AND space_generation = ? AND revoked_at IS NULL`,
		id, sp.WorkspaceID, sp.ID, sp.Generation), into...)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return p, err
}

func (s *Service) Update(ctx context.Context, actor int64, sp access.Space, id int64) error {
	return s.update(ctx, actor, sp, id, nil)
}

func (s *Service) update(ctx context.Context, actor int64, sp access.Space, id int64, auto *refreshTarget) error {
	p, err := live(ctx, s.db, id, sp, "")
	if err != nil {
		return err
	}
	if p.Kind == KindAppForm || auto != nil && p.Ended {
		return ErrNotFound
	}
	var manifest string
	if err := s.db.QueryRowContext(ctx, "SELECT assets FROM publication_snapshots WHERE publication_id=?", id).Scan(&manifest); err != nil {
		return ErrNotFound
	}
	var assets []string
	if err := json.Unmarshal([]byte(manifest), &assets); err != nil {
		return err
	}
	snap, err := s.snapshot(ctx, sp, p.Subject, assets)
	if err != nil {
		return err
	}
	return s.writeSpace(ctx, actor, sp, false, func(tx *sql.Tx) error {
		var revision int64
		current, err := live(ctx, tx, id, sp, ", revision", &revision)
		if err != nil {
			return err
		}
		if current.Access != "team" {
			on, err := publicLinks(ctx, tx, sp.WorkspaceID)
			if err != nil {
				return err
			}
			if on != "on" {
				return errPublicOff
			}
		}
		if auto != nil && (!current.Automatic || revision != auto.revision || current.CreatedBy == nil || *current.CreatedBy != actor) {
			return ErrNotFound
		}
		p = current
		if err := s.mustPublisher(ctx, tx, actor, sp, id); err != nil {
			return err
		}
		if auto != nil {
			var same bool
			if err := tx.QueryRowContext(ctx, "SELECT source_version=? AND files IS ? FROM publication_snapshots WHERE publication_id=?", snap.Version, snap.files, id).Scan(&same); err != nil {
				return err
			}
			if same {
				return nil
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE publication_snapshots SET content = ?, files = ?, source_version = ?, taken_at = `+now+`, removal_seq = `+removalBoundary+`
			WHERE publication_id = ?
			AND NOT EXISTS (SELECT 1 FROM publications p JOIN publication_snapshots n ON n.publication_id = p.id WHERE n.publication_id = publication_snapshots.publication_id AND `+removedSince+`)`,
			string(snap.Content), snap.files, snap.Version, id, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, `UPDATE publications SET revision=revision+1, updated_at = `+now+` WHERE id = ?`, id); err != nil {
			return err
		}
		return s.record(ctx, tx, actor, audit.PublicationUpdated, p, sp.WorkspaceID)
	})
}

func (s *Service) mustPublisher(ctx context.Context, tx *sql.Tx, actor int64, sp access.Space, id int64) error {
	p, err := live(ctx, tx, id, sp, "")
	if err != nil || (p.CreatedBy != nil && *p.CreatedBy == actor) {
		return err
	}
	return mustAdmin(ctx, tx, sp.WorkspaceID, actor, errNotPublisher)
}

func mustAdmin(ctx context.Context, tx *sql.Tx, workspace, actor int64, otherwise error) error {
	if role, member, err := auth.MemberRole(ctx, tx, workspace, actor); err != nil {
		return err
	} else if !member || role != auth.RoleAdmin {
		return otherwise
	}
	return nil
}

const dropUnheldSnapshot = `DELETE FROM publication_snapshots WHERE publication_id = ?
	AND NOT EXISTS (SELECT 1 FROM publications p WHERE p.id = publication_snapshots.publication_id AND ` + retention.PublicationCopyHeld + `)`

func (s *Service) revoke(ctx context.Context, tx *sql.Tx, actor, workspace int64, scope string, args ...any) error {
	p, err := scan(tx.QueryRowContext(ctx, `UPDATE publications SET revoked_at = `+now+`, revoked_by = ?, token_sealed = NULL
		WHERE workspace_id = ? AND revoked_at IS NULL AND `+scope+` RETURNING `+columns,
		append([]any{actor, workspace}, args...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, dropUnheldSnapshot, p.ID); err != nil {
		return err
	}
	return s.record(ctx, tx, actor, audit.PublicationRevoked, p, workspace)
}

func (s *Service) Revoke(ctx context.Context, actor int64, sp access.Space, id int64) error {
	return s.writeSpace(ctx, actor, sp, false, func(tx *sql.Tx) error {
		return s.revoke(ctx, tx, actor, sp.WorkspaceID, `id = ? AND space_id = ? AND space_generation = ?`, id, sp.ID, sp.Generation)
	})
}

func (s *Service) RevokeAny(ctx context.Context, actor, workspace, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := mustAdmin(ctx, tx, workspace, actor, errAdminOnly); err != nil {
			return err
		}
		return s.revoke(ctx, tx, actor, workspace, `id = ? AND `+sharedLive, id)
	})
}

const liveRows = `SELECT ` + columns + `, COALESCE(last_opened_at, '') FROM publications WHERE workspace_id = ? AND revoked_at IS NULL AND `

const sharedLive = `EXISTS (SELECT 1 FROM spaces s WHERE s.id = publications.space_id AND s.generation = publications.space_generation AND s.kind = 'shared')`

func (s *Service) Detail(ctx context.Context, actor int64, sp access.Space, id int64) (PublicationCreated, error) {
	detail, err := s.readDetail(ctx, actor, sp, id, nil)
	if err != nil || detail.Publication.Kind != KindDocument {
		return detail, err
	}
	entry, err := s.docs.Metadata(knowledge.WikiContext(ctx, sp), sp, detail.Publication.Subject)
	if err != nil {
		entry = knowledge.Entry{}
	}
	return s.readDetail(ctx, actor, sp, id, &entry)
}

func (s *Service) readDetail(ctx context.Context, actor int64, sp access.Space, id int64, source *knowledge.Entry) (created PublicationCreated, err error) {
	err = s.spaces.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		if err := s.mayWrite(ctx, tx, actor, sp); err != nil {
			return err
		}
		var hash string
		var sealed []byte
		p, err := live(ctx, tx, id, sp, `, token_hash, token_sealed`, &hash, &sealed)
		if err != nil {
			return err
		}
		if err := formManagedBy(ctx, snap, actor, p, access.CapPublish); err != nil {
			return err
		}
		if p.CreatedBy == nil || *p.CreatedBy != actor {
			if err := mustAdmin(ctx, tx, sp.WorkspaceID, actor, ErrNotFound); err != nil {
				return err
			}
		}
		if p.Ended {
			return ErrNotFound
		}
		created.Publication = p
		if p.Kind == KindDocument {
			if source == nil {
				return nil
			}
			var version string
			err := tx.QueryRowContext(ctx, `SELECT source_version, taken_at FROM publication_snapshots WHERE publication_id = ?`, id).Scan(&version, &created.SnapshotAt)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			if source.Path == p.Subject && source.Version != "" && version != "" {
				changed := source.Version != version
				created.SourceChanged = &changed
			}
		}
		token, err := s.key.Open(sealed, []byte(hash))
		if err != nil {
			return err
		}
		created.URL = s.link(string(token))
		return nil
	})
	if err != nil {
		return PublicationCreated{}, err
	}
	return created, nil
}

type publicationScope int

const (
	spaceList publicationScope = iota
	sharedAdminList
	publishedList
)

func (s *Service) list(ctx context.Context, actor, workspace int64, scope publicationScope, query string, args ...any) (on string, all []Publication, err error) {
	err = s.spaces.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		adminList := scope == sharedAdminList
		var admin bool
		if scope == publishedList {
			role, member, err := auth.MemberRole(ctx, tx, workspace, actor)
			if err != nil {
				return err
			}
			if !member {
				return access.ErrNotFound
			}
			admin = role == auth.RoleAdmin
		}
		if adminList {
			if err := mustAdmin(ctx, tx, workspace, actor, errAdminOnly); err != nil {
				return err
			}
		}
		if on, err = publicLinks(ctx, tx, workspace); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, query, append([]any{workspace}, args...)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		all = []Publication{}
		checked := map[int64]access.Space{}
		for rows.Next() {
			var lastOpenedAt string
			p, err := scan(rows, &lastOpenedAt)
			if err != nil {
				return err
			}
			if scope == publishedList {
				sp, ok := checked[p.SpaceID]
				if !ok {
					sp, err = snap.Check(ctx, actor, p.SpaceID)
					if err != nil && !errors.Is(err, access.ErrNotFound) {
						return err
					}
					if err != nil {
						sp = access.Space{}
					}
					checked[p.SpaceID] = sp
				}
				if sp.WorkspaceID != workspace || sp.ID != p.SpaceID {
					continue
				}
				p.SpaceName = sp.Name
				p.Archived = sp.ArchivedAt != nil
				p.CanWrite = !p.Archived && sp.Access.Allows(access.Write)
			}
			if p.Kind == KindAppForm {
				switch err := formManagedBy(ctx, snap, actor, p, access.CapView); {
				case errors.Is(err, ErrNotFound) && !adminList:
					continue
				case errors.Is(err, ErrNotFound):
					p.Subject, p.Title, p.TokenHint = "", "", ""
				case err != nil:
					return err
				}
			}
			if (adminList || scope == publishedList && (admin || p.CreatedBy != nil && *p.CreatedBy == actor)) && p.Subject != "" {
				p.LastOpenedAt = lastOpenedAt
			}
			all = append(all, p)
		}
		return rows.Err()
	})
	return on, all, err
}

func formManagedBy(ctx context.Context, snap *access.Checker, actor int64, p Publication, need access.Capability) error {
	if p.Kind != KindAppForm {
		return nil
	}
	appID, _, ok := parseFormSubject(p.Subject)
	if !ok {
		return ErrNotFound
	}
	acc, err := snap.App(ctx, actor, p.SpaceID, appID)
	if err != nil {
		return notFoundIfGone(err)
	}
	if !acc.Has(need) {
		return ErrNotFound
	}
	return nil
}

func (s *Service) List(ctx context.Context, actor int64, sp access.Space) (PublicationList, error) {
	on, all, err := s.list(ctx, actor, sp.WorkspaceID, spaceList, liveRows+`space_id = ? AND space_generation = ? ORDER BY id`, sp.ID, sp.Generation)
	return PublicationList{Enabled: s.publicURL != "" && on == "on", Available: s.publicURL != "", Publications: all}, err
}

func (s *Service) ListWorkspace(ctx context.Context, actor, workspace int64) (WorkspacePublications, error) {
	on, all, err := s.list(ctx, actor, workspace, sharedAdminList, liveRows+sharedLive+` ORDER BY id`)
	if err != nil {
		return WorkspacePublications{}, err
	}
	out := WorkspacePublications{PublicLinks: on, Available: s.publicURL != "", Publications: all}
	err = s.db.QueryRowContext(ctx, `SELECT public_form_daily_cap FROM workspaces WHERE id = ?`, workspace).Scan(&out.PublicFormDailyCap)
	return out, err
}

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

func (s *Service) Published(ctx context.Context, actor, workspace int64) (PublicationList, error) {
	on, all, err := s.list(ctx, actor, workspace, publishedList, liveRows+`EXISTS (SELECT 1 FROM spaces s WHERE s.id=publications.space_id AND s.workspace_id=publications.workspace_id AND s.generation=publications.space_generation) ORDER BY id DESC`)
	return PublicationList{Enabled: s.publicURL != "" && on == "on", Available: s.publicURL != "", Publications: all}, err
}

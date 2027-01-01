package publish

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

const maxTokenLength = 64

func (s *Service) PublicRoutes(mux *http.ServeMux, web http.Handler, accounts *auth.Service) {
	mux.HandleFunc("POST /api/public/p/{token}/unlock", func(w http.ResponseWriter, r *http.Request) { s.handleUnlock(w, r, accounts) })
	mux.HandleFunc("POST /api/public/p/{token}/submit", func(w http.ResponseWriter, r *http.Request) { s.handleSubmit(w, r, accounts) })
	mux.HandleFunc("GET /api/public/p/{token}", func(w http.ResponseWriter, r *http.Request) { s.handlePublic(w, r, accounts) })
	page := func(w http.ResponseWriter, r *http.Request) {
		harden(w)
		token := r.PathValue("token")
		if validToken(token) {
			if ok, _ := s.reads.Take("shell:" + client(r)); ok && s.indexable(r.Context(), token) {
				w.Header().Del("X-Robots-Tag")
			}
		}
		serveShell(w, r, web)
	}
	mux.HandleFunc("GET "+PagePrefix+"{token}", page)
	mux.HandleFunc("GET "+PagePrefix+"{token}/{$}", page)
}

const framePolicy = "frame-src data:"

func serveShell(w http.ResponseWriter, r *http.Request, web http.Handler) {
	w.Header().Set("Content-Security-Policy", framePolicy)
	web.ServeHTTP(w, r)
}

func harden(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Referrer-Policy", "no-referrer")
}

func client(r *http.Request) string {
	host := audit.ClientFrom(r.Context())
	if host == "" {
		var err error
		if host, _, err = net.SplitHostPort(r.RemoteAddr); err != nil {
			host = r.RemoteAddr
		}
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.WithZone("").Unmap()
		prefix, _ := addr.Prefix(min(addr.BitLen(), 64))
		return prefix.Addr().String()
	}
	return host
}

func validToken(token string) bool { return token != "" && len(token) <= maxTokenLength }

func tooManyReads(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int((wait+time.Second-1)/time.Second))))
	apierr.Write(w, http.StatusTooManyRequests, apierr.CodePublicationRateLimited, "too many requests")
}

func (s *Service) handlePublic(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	harden(w)
	if ok, wait := s.reads.Take("client:" + client(r)); !ok {
		tooManyReads(w, wait)
		return
	}
	token := r.PathValue("token")
	if !validToken(token) {
		apierr.WriteError(w, ErrNotFound)
		return
	}
	if ok, wait := s.reads.Take("token:" + s.hash(token)); !ok {
		tooManyReads(w, wait)
		return
	}
	if strings.HasPrefix(token, chatPrefix) {
		s.readChat(w, r, token)
		return
	}
	visitor := func(ctx context.Context, tx *sql.Tx) (int64, error) { return accounts.PublicationUserTx(ctx, tx, r) }
	page, id, err := s.page(r.Context(), token, visitor, func(id int64, hash string) bool { return s.cookieValid(r, id, hash) })
	if errors.Is(err, errPasswordRequired) {
		apierr.Write(w, http.StatusUnauthorized, apierr.CodePublicationPasswordRequired, "password required")
		return
	}
	if errors.Is(err, errLoginRequired) {
		apierr.Write(w, http.StatusUnauthorized, apierr.CodePublicationLoginRequired, "workspace login required")
		return
	}
	if errors.Is(err, ErrNotFound) {
		apierr.WriteError(w, ErrNotFound)
		return
	}
	if err != nil {
		if r.Context().Err() == nil {
			slog.Error("publish: reading a public page", "err", err)
			apierr.Internal(w)
		}
		return
	}
	s.servePage(w, r, page, id)
}
func (s *Service) servePage(w http.ResponseWriter, r *http.Request, page PublicPage, id int64) {
	if r.Method == http.MethodGet {
		if _, err := s.db.ExecContext(r.Context(), `UPDATE publications SET views = views + 1, last_opened_at = strftime('%Y-%m-%dT%H:%M:00.000Z', 'now') WHERE id = ? AND revoked_at IS NULL`, id); err != nil {
			slog.Warn("publish: counting a view", "err", err)
		}
	}
	if page.indexable {
		w.Header().Del("X-Robots-Tag")
	}
	writeJSON(w, http.StatusOK, page)
}

var errPasswordRequired = errors.New("publication: password required")

var errLoginRequired = errors.New("publication: workspace login required")

type publicationVisitor struct {
	id, space, creator, workspace int64
	kind, subject, title, mode    string
	passwordHash                  sql.NullString
	memberAccess, indexable       bool
}

func (s *Service) findVisitorTx(ctx context.Context, tx *sql.Tx, token string) (publicationVisitor, error) {
	return s.findByHash(ctx, tx, s.hash(token), s.protectedHash(token))
}
func (s *Service) findByHash(ctx context.Context, tx *sql.Tx, public, protected string) (publicationVisitor, error) {
	var v publicationVisitor
	err := tx.QueryRowContext(ctx, `
		SELECT p.id, p.space_id, p.created_by, p.workspace_id, p.kind, p.subject, p.title, p.access, p.password_hash,p.member_access,p.indexable
		FROM publications p
		JOIN workspaces w ON w.id = p.workspace_id
		JOIN spaces s ON s.id = p.space_id AND s.generation = p.space_generation AND s.workspace_id = p.workspace_id AND s.archived_at IS NULL
		WHERE p.revoked_at IS NULL AND p.created_by IS NOT NULL
		AND ((p.access = 'public' AND w.public_links = 'on' AND p.token_hash = ?) OR ((p.access = 'team' OR (p.access = 'password' AND w.public_links = 'on')) AND p.token_hash = ?))`,
		public, protected).
		Scan(&v.id, &v.space, &v.creator, &v.workspace, &v.kind, &v.subject, &v.title, &v.mode, &v.passwordHash, &v.memberAccess, &v.indexable)
	if errors.Is(err, sql.ErrNoRows) {
		return publicationVisitor{}, ErrNotFound
	}
	return v, err
}

func (s *Service) authorizeVisitorTx(ctx context.Context, tx *sql.Tx, v publicationVisitor, userID int64, unlocked func(int64, string) bool) error {
	if _, err := s.spaces.CheckTx(ctx, tx, v.creator, v.space); errors.Is(err, access.ErrNotFound) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if v.mode == "team" || v.mode == "password" && v.memberAccess && userID != 0 {
		var member bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
			WHERE m.workspace_id = ? AND m.user_id = ? AND u.disabled_at IS NULL
			)`, v.workspace, userID).Scan(&member); err != nil {
			return err
		}
		if member {
			return nil
		}
		if v.mode == "team" {
			return errLoginRequired
		}
	}
	if v.mode == "password" && (!v.passwordHash.Valid || unlocked == nil || !unlocked(v.id, v.passwordHash.String)) {
		return errPasswordRequired
	}
	return nil
}

type visitorFunc func(context.Context, *sql.Tx) (int64, error)

func anonymous(context.Context, *sql.Tx) (int64, error) { return 0, nil }

func (s *Service) page(ctx context.Context, token string, visitor visitorFunc, unlocked func(int64, string) bool) (page PublicPage, id int64, err error) {
	err = s.spaces.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		v, err := s.findVisitorTx(ctx, tx, token)
		if err != nil {
			return err
		}
		userID, err := visitor(ctx, tx)
		if err != nil {
			return err
		}
		if v.kind == KindAppForm {
			form, err := s.formView(ctx, snap, tx, v)
			if err != nil {
				return err
			}
			if err = s.authorizeVisitorTx(ctx, tx, v, userID, unlocked); err != nil {
				return err
			}
			id, page.Kind, page.Title, page.Form = v.id, v.kind, v.title, &form
			return nil
		}
		id = v.id
		return s.documentPage(ctx, tx, v, userID, unlocked, &page)
	})
	if err != nil {
		return PublicPage{}, 0, err
	}
	return page, id, nil
}

func (s *Service) documentPage(ctx context.Context, tx *sql.Tx, v publicationVisitor, userID int64, unlocked func(int64, string) bool, page *PublicPage) error {
	var live bool
	err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM publication_snapshots n JOIN publications p ON p.id = n.publication_id
			WHERE p.id = ? AND NOT `+removedSince+`)`, v.id).Scan(&live)
	if err != nil {
		return err
	}
	if !live {
		return ErrNotFound
	}
	if err = s.authorizeVisitorTx(ctx, tx, v, userID, unlocked); err != nil {
		return err
	}
	var files []byte
	err = tx.QueryRowContext(ctx, `SELECT content, taken_at, files FROM publication_snapshots WHERE publication_id = ?`, v.id).
		Scan(&page.Content, &page.UpdatedAt, &files)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if len(files) > 0 {
		if err := json.Unmarshal(files, &page.Files); err != nil {
			return err
		}
	}
	page.indexable = v.mode == "public" && v.indexable
	page.Format = formatOf(v.kind, v.subject)
	page.Kind, page.Title = v.kind, v.title
	return nil
}

func (s *Service) indexable(ctx context.Context, token string) bool {
	return s.spaces.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
		v, err := s.findVisitorTx(ctx, tx, token)
		if err != nil || v.mode != "public" || !v.indexable || v.kind != KindDocument {
			return ErrNotFound
		}
		return s.checkShell(ctx, tx, v)
	}) == nil
}
func (s *Service) checkShell(ctx context.Context, tx *sql.Tx, v publicationVisitor) error {
	if err := s.authorizeVisitorTx(ctx, tx, v, 0, nil); err != nil {
		return err
	}
	p, err := scan(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM publications WHERE id=? AND EXISTS (SELECT 1 FROM publication_snapshots WHERE publication_id=?)`, v.id, v.id))
	if err != nil || p.Ended {
		return ErrNotFound
	}
	return nil
}

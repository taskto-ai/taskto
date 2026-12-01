package publish

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

const maxTokenLength = 64

func (s *Service) PublicRoutes(mux *http.ServeMux, web http.Handler, accounts *auth.Service) {
	mux.HandleFunc("POST /api/public/p/{token}/unlock", func(w http.ResponseWriter, r *http.Request) { s.handleUnlock(w, r, accounts) })
	mux.HandleFunc("GET /api/public/p/{token}", func(w http.ResponseWriter, r *http.Request) { s.handlePublic(w, r, accounts) })
	mux.Handle("GET "+PagePrefix+"{token}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		harden(w)
		web.ServeHTTP(w, r)
	}))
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
	user, ok, err := accounts.PublicationUser(r)
	if err != nil {
		apierr.Internal(w)
		return
	}
	var userID int64
	if ok {
		userID = user.ID
	}
	page, id, err := s.page(r.Context(), token, userID, func(id int64, hash string) bool { return s.cookieValid(r, id, hash) })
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
	if _, err := s.db.ExecContext(r.Context(), `UPDATE publications SET views = views + 1 WHERE id = ?`, id); err != nil {
		slog.Warn("publish: counting a view", "err", err)
	}
	writeJSON(w, http.StatusOK, page)
}

var errPasswordRequired = errors.New("publication: password required")

var errLoginRequired = errors.New("publication: workspace login required")

func (s *Service) Page(ctx context.Context, token string, userID int64) (page PublicPage, id int64, err error) {
	return s.page(ctx, token, userID, nil)
}

// visitor is the publication identity and policy read in the caller's snapshot.
type visitor struct {
	id, space, creator, workspace int64
	kind, subject, title, mode    string
	passwordHash                  sql.NullString
}

// authorizeVisitorTx checks a token and its visitor policy within the caller's
// snapshot. Callers must also check the resource-specific authorization and data
// in this transaction before returning anything to the visitor.
func (s *Service) authorizeVisitorTx(ctx context.Context, snap *access.Checker, tx *sql.Tx, token string, userID int64, unlocked func(int64, string) bool) (visitor, error) {
	var v visitor
	err := tx.QueryRowContext(ctx, `
 SELECT p.id, p.space_id, p.created_by, p.workspace_id, p.kind, p.subject, p.title, p.access, p.password_hash
 FROM publications p
 JOIN workspaces w ON w.id = p.workspace_id
 JOIN spaces s ON s.id = p.space_id AND s.generation = p.space_generation AND s.workspace_id = p.workspace_id AND s.archived_at IS NULL
 WHERE p.revoked_at IS NULL AND p.created_by IS NOT NULL
 AND ((p.access = 'public' AND w.public_links = 'on' AND p.token_hash = ?) OR ((p.access = 'team' OR (p.access = 'password' AND w.public_links = 'on')) AND p.token_hash = ?))`, s.hash(token), s.protectedHash(token)).Scan(&v.id, &v.space, &v.creator, &v.workspace, &v.kind, &v.subject, &v.title, &v.mode, &v.passwordHash)
	if errors.Is(err, sql.ErrNoRows) {
		return visitor{}, ErrNotFound
	}
	if err != nil {
		return visitor{}, err
	}
	if _, err = snap.CheckTx(ctx, tx, v.creator, v.space); errors.Is(err, access.ErrNotFound) {
		return visitor{}, ErrNotFound
	}
	if err != nil {
		return visitor{}, err
	}
	if v.mode == "password" && (!v.passwordHash.Valid || unlocked == nil || !unlocked(v.id, v.passwordHash.String)) {
		return visitor{}, errPasswordRequired
	}
	if v.mode == "team" {
		var member bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.workspace_id = ? AND m.user_id = ? AND u.disabled_at IS NULL)`, v.workspace, userID).Scan(&member); err != nil {
			return visitor{}, err
		}
		if !member {
			return visitor{}, errLoginRequired
		}
	}
	return v, nil
}

func (s *Service) page(ctx context.Context, token string, userID int64, unlocked func(int64, string) bool) (page PublicPage, id int64, err error) {
	err = s.spaces.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		// Check the document before the visitor policy, so a removed document never
		// reveals that its old link was protected.
		var documentID int64
		err := tx.QueryRowContext(ctx, `SELECT p.id FROM publications p JOIN publication_snapshots n ON n.publication_id = p.id
   WHERE ((p.access = 'public' AND p.token_hash = ?) OR (p.access IN ('team', 'password') AND p.token_hash = ?)) AND NOT EXISTS (SELECT 1 FROM document_removals r WHERE r.space_id = p.space_id AND r.space_generation = p.space_generation AND r.path = p.subject AND r.id > n.removal_seq)`, s.hash(token), s.protectedHash(token)).Scan(&documentID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		v, err := s.authorizeVisitorTx(ctx, snap, tx, token, userID, unlocked)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT content, taken_at FROM publication_snapshots WHERE publication_id = ?`, documentID).Scan(&page.Content, &page.UpdatedAt)
		if err != nil {
			return err
		}
		id, page.Kind, page.Title = v.id, v.kind, v.title
		return nil
	})
	if err != nil {
		return PublicPage{}, 0, err
	}
	return page, id, nil
}

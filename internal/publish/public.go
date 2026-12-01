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

func (s *Service) page(ctx context.Context, token string, userID int64, unlocked func(int64, string) bool) (page PublicPage, id int64, err error) {
	err = s.spaces.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		var space, creator, workspace int64
		var mode string
		var passwordHash sql.NullString
		err := tx.QueryRowContext(ctx, `
			SELECT p.id, p.space_id, p.created_by, p.workspace_id, p.access, p.password_hash, p.kind, p.title, n.content, n.taken_at
			FROM publications p
			JOIN publication_snapshots n ON n.publication_id = p.id
			JOIN workspaces w ON w.id = p.workspace_id
			JOIN spaces s ON s.id = p.space_id AND s.generation = p.space_generation AND s.workspace_id = p.workspace_id AND s.archived_at IS NULL
			WHERE p.revoked_at IS NULL AND p.created_by IS NOT NULL
			AND ((p.access = 'public' AND w.public_links = 'on' AND p.token_hash = ?) OR ((p.access = 'team' OR (p.access = 'password' AND w.public_links = 'on')) AND p.token_hash = ?))
			AND NOT EXISTS (SELECT 1 FROM document_removals r
				WHERE r.space_id = p.space_id AND r.space_generation = p.space_generation AND r.path = p.subject AND r.id > n.removal_seq)`, s.hash(token), s.protectedHash(token)).
			Scan(&id, &space, &creator, &workspace, &mode, &passwordHash, &page.Kind, &page.Title, &page.Content, &page.UpdatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if _, err = snap.CheckTx(ctx, tx, creator, space); errors.Is(err, access.ErrNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if mode == "password" && (!passwordHash.Valid || unlocked == nil || !unlocked(id, passwordHash.String)) {
			return errPasswordRequired
		}
		if mode == "team" {
			var member bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
				WHERE m.workspace_id = ? AND m.user_id = ? AND u.disabled_at IS NULL
			)`, workspace, userID).Scan(&member); err != nil {
				return err
			}
			if !member {
				return errLoginRequired
			}
		}
		return nil
	})
	if err != nil {
		return PublicPage{}, 0, err
	}
	return page, id, nil
}

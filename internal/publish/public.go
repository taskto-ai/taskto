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
)

const maxTokenLength = 64

func (s *Service) PublicRoutes(mux *http.ServeMux, web http.Handler) {
	mux.HandleFunc("GET /api/public/p/{token}", s.handlePublic)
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

func (s *Service) handlePublic(w http.ResponseWriter, r *http.Request) {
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
	page, id, err := s.Page(r.Context(), token)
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

func (s *Service) Page(ctx context.Context, token string) (page PublicPage, id int64, err error) {
	err = s.spaces.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		var space, creator int64
		err := tx.QueryRowContext(ctx, `
			SELECT p.id, p.space_id, p.created_by, p.kind, p.title, n.content, n.taken_at
			FROM publications p
			JOIN publication_snapshots n ON n.publication_id = p.id
			JOIN workspaces w ON w.id = p.workspace_id
			JOIN spaces s ON s.id = p.space_id AND s.generation = p.space_generation AND s.workspace_id = p.workspace_id AND s.archived_at IS NULL
			WHERE p.token_hash = ? AND p.revoked_at IS NULL AND p.created_by IS NOT NULL AND (p.access != 'public' OR w.public_links = 'on')
			AND NOT EXISTS (SELECT 1 FROM document_removals r
				WHERE r.space_id = p.space_id AND r.space_generation = p.space_generation AND r.path = p.subject AND r.id > n.removal_seq)`, s.hash(token)).
			Scan(&id, &space, &creator, &page.Kind, &page.Title, &page.Content, &page.UpdatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if _, err = snap.CheckTx(ctx, tx, creator, space); errors.Is(err, access.ErrNotFound) {
			return ErrNotFound
		}
		return err
	})
	if err != nil {
		return PublicPage{}, 0, err
	}
	return page, id, nil
}

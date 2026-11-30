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
		if addr.Is6() {
			prefix, _ := addr.Prefix(64)
			return prefix.String()
		}
		return addr.String()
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
	if ok, wait := s.reads.Take(client(r)); !ok {
		tooManyReads(w, wait)
		return
	}
	token := r.PathValue("token")
	if !validToken(token) {
		apierr.WriteError(w, ErrNotFound)
		return
	}
	if ok, wait := s.tokenReads.Take(s.hash(token)); !ok {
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
	if !validToken(token) {
		return PublicPage{}, 0, ErrNotFound
	}
	var source access.Space
	var subject string
	err = s.spaces.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		var space, generation, workspace int64
		var creator *int64
		var publicLinks, accessMode string
		row := tx.QueryRowContext(ctx, `
			SELECT p.id, p.space_id, p.space_generation, p.workspace_id, p.created_by, p.kind, p.subject, p.title, p.access, w.public_links, n.content, n.taken_at
			FROM publications p
			JOIN publication_snapshots n ON n.publication_id = p.id
			JOIN workspaces w ON w.id = p.workspace_id
			WHERE p.token_hash = ? AND p.revoked_at IS NULL`, s.hash(token))
		switch err := row.Scan(&id, &space, &generation, &workspace, &creator, &page.Kind, &subject, &page.Title, &accessMode, &publicLinks, &page.Content, &page.UpdatedAt); {
		case errors.Is(err, sql.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		}
		if creator == nil || (accessMode == AccessPublic && publicLinks != "on") {
			return ErrNotFound
		}
		sp, err := snap.CheckTx(ctx, tx, *creator, space)
		switch {
		case errors.Is(err, access.ErrNotFound):
			return ErrNotFound
		case err != nil:
			return err
		case sp.Generation != generation || sp.WorkspaceID != workspace || sp.ArchivedAt != nil:
			return ErrNotFound
		}
		source = sp
		return nil
	})
	if err != nil {
		return PublicPage{}, 0, err
	}
	there, err := s.docs.Exists(ctx, source, subject)
	if errors.Is(err, access.ErrNotFound) || (err == nil && !there) {
		return PublicPage{}, 0, ErrNotFound
	}
	if err != nil {
		return PublicPage{}, 0, err
	}
	return page, id, nil
}

package publish

import (
	"context"
	"database/sql"
	"net/http"
	"path"
	"strings"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
)

func (s *Service) Gateway(next, web http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Taskto-Publication") == "" {
			next.ServeHTTP(w, r)
			return
		}
		harden(w)
		secure := r.TLS != nil || s.accounts.ReadClientNow(r).PeerTrusted && r.Header.Get("X-Forwarded-Proto") == "https"
		if !secure || r.Header.Get("X-Taskto-Publication") != "1" || r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		host := strings.TrimSuffix(strings.ToLower(r.Host), ":443")
		if d, err := s.domain(host, 0); err != nil || d.Host != host {
			http.NotFound(w, r)
			return
		}
		asset := strings.HasPrefix(r.URL.Path, "/assets/") && path.Clean(r.URL.Path) == r.URL.Path
		if !asset && r.URL.Path != "/" && r.URL.Path != "/p/site" && r.URL.Path != "/api/public/p/site" {
			http.NotFound(w, r)
			return
		}
		api := r.URL.Path == "/api/public/p/site"
		limit, bucket := s.reads, "shell:"
		if api {
			bucket = "client:"
		} else if asset {
			limit, bucket = s.assetReads, "asset:"
		}
		if ok, wait := limit.Take(bucket + client(r)); !ok {
			tooManyReads(w, wait)
			return
		}
		page, id, wait, err := s.domainPage(r.Context(), host, api)
		if wait > 0 {
			tooManyReads(w, wait)
			return
		}
		if err != nil {
			apierr.WriteError(w, ErrNotFound)
			return
		}
		if asset {
			web.ServeHTTP(w, r)
			return
		}
		if page.indexable {
			w.Header().Del("X-Robots-Tag")
		}
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/p/site", http.StatusFound)
		case "/p/site":
			serveShell(w, r, web)
		default:
			s.servePage(w, r, page, id)
		}
	})
}

func (s *Service) domainPage(ctx context.Context, host string, content bool) (page PublicPage, id int64, wait time.Duration, err error) {
	err = s.spaces.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
		var hash string
		if err := tx.QueryRowContext(ctx, `SELECT p.token_hash FROM publication_domains d
 JOIN publications p ON p.id=d.publication_id WHERE d.host=? AND d.verified_until>? AND p.access='public' AND p.kind='document'`, host, s.now().Unix()).Scan(&hash); err != nil {
			return ErrNotFound
		}
		v, err := s.findByHash(ctx, tx, hash, "")
		if err != nil || v.mode != "public" {
			return ErrNotFound
		}
		id = v.id
		if !content {
			if err := s.checkShell(ctx, tx, v); err != nil {
				return err
			}
			page.indexable = v.indexable
			return nil
		}
		if ok, delay := s.reads.Take("token:" + hash); !ok {
			wait = delay
			return ErrNotFound
		}
		return s.documentPage(ctx, tx, v, 0, nil, &page)
	})
	return page, id, wait, err
}

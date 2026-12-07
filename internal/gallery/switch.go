package gallery

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"taskto.ai/taskto/internal/config"
)

type Triple struct {
	URL    string
	Keys   string
	Egress string
}

func TripleOf(c config.Config) Triple {
	return Triple{URL: c.AppGalleryURL, Keys: c.AppGalleryKey, Egress: c.AppGalleryEgressPolicy().String()}
}

type Verified struct {
	Sequence  int64
	SHA256    string
	ExpiresAt time.Time
}

type Floor struct {
	Sequence int64
	SHA256   string
}

func Probe(ctx context.Context, opts Options) (Verified, error) {
	s, err := New(nil, opts)
	if err != nil {
		return Verified{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	snap, err := s.fetchCatalog(ctx)
	if err != nil {
		return Verified{}, err
	}
	if _, err := s.fetchApps(ctx, snap.cat); err != nil {
		return Verified{}, err
	}
	if _, err := s.fetchSkills(ctx, snap.cat); err != nil {
		return Verified{}, err
	}
	return Verified{Sequence: snap.cat.Sequence, SHA256: snap.hash, ExpiresAt: snap.cat.expiresAt}, nil
}

func CheckSwitchFloor(ctx context.Context, q queryer, url string, v Verified) error {
	s := &Service{base: canonicalAddress(url), floor: &Floor{}}
	_, err := s.compare(ctx, q, v.Sequence, v.SHA256)
	return err
}

func StagePending(ctx context.Context, x execer, t Triple, v Verified, at time.Time) error {
	_, err := x.ExecContext(ctx, `INSERT INTO gallery_pending (id, url, keys, egress, sequence, catalog_sha256, expires_at, staged_at) VALUES (1, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET url = excluded.url, keys = excluded.keys, egress = excluded.egress, sequence = excluded.sequence,
		catalog_sha256 = excluded.catalog_sha256, expires_at = excluded.expires_at, staged_at = excluded.staged_at`,
		t.URL, t.Keys, t.Egress, v.Sequence, v.SHA256, v.ExpiresAt.UTC().Format(timeLayout), at.UTC().Format(timeLayout))
	return err
}

func (s *Service) Activate(ctx context.Context, running Triple) error {
	var staged Triple
	var floor Floor
	var expires string
	err := s.db.QueryRowContext(ctx, `SELECT url, keys, egress, sequence, catalog_sha256, expires_at FROM gallery_pending WHERE id = 1`).
		Scan(&staged.URL, &staged.Keys, &staged.Egress, &floor.Sequence, &floor.SHA256, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	until, err := time.Parse(timeLayout, expires)
	switch {
	case err != nil || !s.now().Before(until):
		slog.Warn("app gallery: the catalog checked when the gallery was changed expired before the restart, so the stored gallery's rollback floor still applies")
	case staged != running:
		slog.Warn("app gallery: the gallery was changed again or is set by the host, so the catalog checked at the earlier change is dropped")
	default:
		s.floor, s.activated = &floor, &staged
		return nil
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM gallery_pending`)
	return err
}

func (s *Service) consumeActivated(ctx context.Context, x execer) error {
	if s.floor == nil || s.activated == nil {
		return nil
	}
	_, err := x.ExecContext(ctx, `DELETE FROM gallery_pending WHERE url = ? AND keys = ? AND egress = ? AND sequence = ? AND catalog_sha256 = ?`,
		s.activated.URL, s.activated.Keys, s.activated.Egress, s.floor.Sequence, s.floor.SHA256)
	return err
}

func lowerHost(host string) string {
	name, zone, scoped := strings.Cut(host, "%")
	if !scoped {
		return strings.ToLower(host)
	}
	return strings.ToLower(name) + "%" + zone
}

func canonicalAddress(address string) string {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Host == "" {
		return strings.TrimRight(address, "/")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = lowerHost(u.Host)
	cleaned := u.JoinPath()
	return strings.TrimRight(cleaned.String(), "/")
}

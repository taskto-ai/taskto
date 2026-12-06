package gallery

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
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
	s := &Service{base: strings.TrimRight(url, "/"), floor: &Floor{}}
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
		s.floor = &floor
		return nil
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM gallery_pending`)
	return err
}

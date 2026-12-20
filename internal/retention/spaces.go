package retention

import (
	"context"
	"fmt"
	"strings"
	"time"
)

type SpaceWindow struct {
	Space      int64
	Generation int64
	Keep       time.Duration
	ChangedAt  time.Time
	Version    int64
	Finished   int64
	Held       bool
}

func (w SpaceWindow) Pending() bool { return w.Version > w.Finished }

func (w SpaceWindow) Cutoff(now time.Time) time.Time {
	at := now
	if w.Pending() && w.ChangedAt.Before(now) {
		at = w.ChangedAt
	}
	return at.Add(-w.Keep)
}

func SpaceWindows(ctx context.Context, q Querier) ([]SpaceWindow, error) {
	rows, err := q.QueryContext(ctx, `SELECT r.space_id, r.space_generation, r.keep_days, r.updated_at, r.version, COALESCE(p.finished_version, 0),
			`+spaceHeldHead+`r.space_id`+spaceHeldTail+`r.space_generation)
		FROM space_retention r
		JOIN spaces s ON s.id = r.space_id AND s.generation = r.space_generation AND s.kind = 'shared'
		LEFT JOIN space_retention_passes p ON p.space_id = r.space_id AND p.space_generation = r.space_generation
		WHERE r.keep_days IS NOT NULL
		ORDER BY r.space_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SpaceWindow
	for rows.Next() {
		var w SpaceWindow
		var days int64
		var changed string
		if err := rows.Scan(&w.Space, &w.Generation, &days, &changed, &w.Version, &w.Finished, &w.Held); err != nil {
			return nil, err
		}
		w.Keep = time.Duration(days) * 24 * time.Hour
		if w.ChangedAt, err = time.Parse(StampFormat, changed); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

type spaceCutoff struct {
	Space      int64
	Generation int64
	Cutoff     string
}

type Cutoffs struct {
	server  *time.Time
	spaces  []spaceCutoff
	windows []SpaceWindow
}

func Resolve(server Decision, windows []SpaceWindow, now time.Time) Cutoffs {
	var c Cutoffs
	if !server.Off() {
		at := server.Cutoff(now)
		c.server = &at
	}
	for _, w := range windows {
		if !server.Off() && w.Keep >= server.Keep {
			continue
		}
		cut := w.Cutoff(now)
		if c.server != nil && c.server.After(cut) {
			cut = *c.server
		}
		c.spaces = append(c.spaces, spaceCutoff{Space: w.Space, Generation: w.Generation, Cutoff: Stamp(cut)})
		c.windows = append(c.windows, w)
	}
	return c
}

func (c Cutoffs) ForSpace(space, generation int64) (time.Time, bool) {
	for _, w := range c.spaces {
		if w.Space == space && w.Generation == generation {
			at, err := time.Parse(StampFormat, w.Cutoff)
			return at, err == nil
		}
	}
	if c.server == nil {
		return time.Time{}, false
	}
	return *c.server, true
}

func (c Cutoffs) None() bool { return c.server == nil && len(c.spaces) == 0 }

const DeletedBeforeSQL = `r.deleted_at < ? AND r.deleted_at < ` + spaceCutoffSQL

const spaceCutoffSQL = `COALESCE((SELECT json_extract(w.value, '$.cutoff') FROM json_each(?) w
	WHERE json_extract(w.value, '$.space') = c.space_id AND json_extract(w.value, '$.generation') = c.space_generation), ?)`

func (c Cutoffs) Args() []any {
	var list strings.Builder
	list.WriteByte('[')
	for i, w := range c.spaces {
		if i > 0 {
			list.WriteByte(',')
		}
		fmt.Fprintf(&list, `{"space":%d,"generation":%d,"cutoff":%q}`, w.Space, w.Generation, w.Cutoff)
	}
	list.WriteByte(']')
	if c.server == nil {
		return []any{list.String(), nil}
	}
	return []any{list.String(), Stamp(*c.server)}
}

func (c Cutoffs) Latest() string {
	var latest string
	if c.server != nil {
		latest = Stamp(*c.server)
	}
	for _, w := range c.spaces {
		if w.Cutoff > latest {
			latest = w.Cutoff
		}
	}
	return latest
}

func (c Cutoffs) QueryArgs(extra ...any) []any {
	args := append([]any{c.Latest()}, c.Args()...)
	return append(args, extra...)
}

func (c Cutoffs) End(ctx context.Context, q Querier, now time.Time) error {
	for _, w := range c.windows {
		if !w.Pending() || w.Held || now.Before(w.ChangedAt) {
			continue
		}
		res, err := q.ExecContext(ctx, `UPDATE space_retention_passes SET finished_version = ?
			WHERE space_id = ? AND space_generation = ? AND finished_version < ?`, w.Version, w.Space, w.Generation, w.Version)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		if _, err := q.ExecContext(ctx, `INSERT INTO space_retention_passes (space_id, space_generation, finished_version)
			SELECT ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM space_retention_passes WHERE space_id = ?)`, w.Space, w.Generation, w.Version, w.Space); err != nil {
			return err
		}
	}
	return nil
}

package clifiles

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

type copyRow struct {
	id         int64
	space      int64
	generation int64
	folder     string
	ready      bool
	node       int64
}

type fileRow struct {
	path    string
	version string
	sha256  string
	size    int64
	mtime   int64
}

const timeFormat = "2006-01-02T15:04:05.000Z"

func (s *Service) stamp() string { return s.o.Now().UTC().Format(timeFormat) }

func (s *Service) rows(ctx context.Context, conversation int64) ([]*copyRow, error) {
	rs, err := s.o.DB.QueryContext(ctx, `SELECT id, space_id, generation, folder, ready, coalesce(node_id, 0) FROM cli_file_copies
		WHERE conversation_id = ? ORDER BY id`, conversation)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []*copyRow
	for rs.Next() {
		r := &copyRow{}
		if err := rs.Scan(&r.id, &r.space, &r.generation, &r.folder, &r.ready, &r.node); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rs.Err()
}

func (s *Service) manifest(ctx context.Context, copyID int64) (map[string]fileRow, error) {
	rs, err := s.o.DB.QueryContext(ctx, `SELECT path, version, sha256, size, mtime FROM cli_file_manifest WHERE copy_id = ?`, copyID)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[string]fileRow{}
	for rs.Next() {
		var f fileRow
		if err := rs.Scan(&f.path, &f.version, &f.sha256, &f.size, &f.mtime); err != nil {
			return nil, err
		}
		out[f.path] = f
	}
	return out, rs.Err()
}

func (s *Service) inTx(ctx context.Context, fn func(tx *sql.Tx) error) (err error) {
	tx, err := s.o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type change struct {
	copyID  int64
	upserts []fileRow
	deletes []string
}

func (s *Service) store(ctx context.Context, base map[int64]string, changes []change, gone []int64, ready bool) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if err := deleteCopiesTx(ctx, tx, gone); err != nil {
			return err
		}
		del, err := tx.PrepareContext(ctx, `DELETE FROM cli_file_manifest WHERE copy_id = ? AND path = ?`)
		if err != nil {
			return err
		}
		defer del.Close()
		put, err := tx.PrepareContext(ctx, `INSERT INTO cli_file_manifest (copy_id, path, version, sha256, size, mtime) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (copy_id, path) DO UPDATE SET version = excluded.version, sha256 = excluded.sha256, size = excluded.size, mtime = excluded.mtime`)
		if err != nil {
			return err
		}
		defer put.Close()
		for _, c := range changes {
			for _, p := range c.deletes {
				if _, err := del.ExecContext(ctx, c.copyID, p); err != nil {
					return err
				}
			}
			for _, f := range c.upserts {
				if _, err := put.ExecContext(ctx, c.copyID, f.path, f.version, f.sha256, f.size, f.mtime); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE cli_file_copies SET base_commit = coalesce(nullif(?, ''), base_commit), ready = ready OR ?, last_used = iif(?, ?, last_used) WHERE id = ?`,
				base[c.copyID], ready, ready, s.stamp(), c.copyID); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) deleteCopies(ctx context.Context, ids ...int64) error {
	if len(ids) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *sql.Tx) error { return deleteCopiesTx(ctx, tx, ids) })
}

func deleteCopiesTx(ctx context.Context, tx *sql.Tx, ids []int64) error {
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM cli_file_copies WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) turnOf(ctx context.Context, conversation int64) (Turn, bool, error) {
	t := Turn{Conversation: conversation}
	err := s.o.DB.QueryRowContext(ctx, `SELECT owner_id, workspace_id FROM conversations WHERE id = ?`, conversation).Scan(&t.User, &t.Workspace)
	if errors.Is(err, sql.ErrNoRows) {
		return Turn{}, false, nil
	}
	return t, err == nil, err
}

func joinPath(folder, rel string) string { return folder + "/" + rel }

func splitFolder(p string) (string, string, bool) {
	folder, rel, ok := strings.Cut(p, "/")
	return folder, rel, ok && folder != "" && rel != ""
}

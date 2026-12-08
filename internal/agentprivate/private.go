package agentprivate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/knowledge"
)

const MaxMarks = 500

type Mark struct {
	Path      string `json:"path"`
	Folder    bool   `json:"folder"`
	CreatedAt string `json:"created_at"`
}

type MarkList struct {
	Paths []Mark `json:"paths" apitypes:"nonnull"`
}

type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type Marks struct{ paths map[string]struct{} }

func Load(ctx context.Context, q Querier, sp access.Space) (Marks, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT path FROM agent_private_paths WHERE space_id = ? AND (? = 0 OR generation = ?)`,
		sp.ID, sp.Generation, sp.Generation)
	if err != nil {
		return Marks{}, err
	}
	defer rows.Close()
	m := Marks{paths: map[string]struct{}{}}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return Marks{}, err
		}
		m.paths[p] = struct{}{}
	}
	return m, rows.Err()
}

func (m Marks) Hidden(path string) bool {
	for len(m.paths) > 0 {
		if _, ok := m.paths[path]; ok {
			return true
		}
		i := strings.LastIndexByte(path, '/')
		if i < 0 {
			return false
		}
		path = path[:i]
	}
	return false
}

func Hidden(ctx context.Context, q Querier, sp access.Space, path string) (bool, error) {
	m, err := Load(ctx, q, sp)
	return m.Hidden(path), err
}

func NotFound(path string) error {
	return fmt.Errorf("%w: %s", knowledge.ErrNotFound, path)
}

const hookTimeout = 10 * time.Second

type Service struct {
	db     *sql.DB
	spaces *access.Checker
}

func New(db *sql.DB, spaces *access.Checker) *Service {
	return &Service{db: db, spaces: spaces}
}

const underSQL = `space_id = ? AND (? = 0 OR generation = ?) AND (path = ? OR substr(path, 1, length(?) + 1) = ? || '/')`

func (s *Service) CopyUnder(sp access.Space, from, to string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()
	into, err := Hidden(ctx, s.db, sp, to)
	if err != nil {
		return false, err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO agent_private_paths (space_id, generation, path, is_folder, set_by, created_at)
		SELECT space_id, generation, ? || substr(path, length(?) + 1), is_folder, set_by, created_at
		FROM agent_private_paths WHERE `+underSQL, to, from, sp.ID, sp.Generation, sp.Generation, from, from, from)
	return into, err
}

func (s *Service) DropUnder(sp access.Space, from string, keep *knowledge.Mark) {
	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM agent_private_paths WHERE `+underSQL,
		sp.ID, sp.Generation, sp.Generation, from, from, from); err != nil {
		slog.Warn("agentprivate: dropping the marks of a path that is gone; they are kept", "space", sp.ID, "err", err)
		return
	}
	if keep == nil {
		return
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO agent_private_paths (space_id, generation, path, is_folder)
		SELECT id, generation, ?, ? FROM spaces WHERE id = ? AND (? = 0 OR generation = ?)`,
		from, keep.Folder, sp.ID, sp.Generation, sp.Generation); err != nil {
		slog.Warn("agentprivate: hiding the old name of a file moved into a private folder", "space", sp.ID, "err", err)
	}
}

func (m Marks) Context(ctx context.Context) context.Context {
	if len(m.paths) == 0 {
		return ctx
	}
	return knowledge.WithHidden(ctx, m.Hidden)
}

func (s *Service) List(ctx context.Context, sp access.Space, user int64) (MarkList, error) {
	list := MarkList{Paths: []Mark{}}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return list, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := s.member(ctx, tx, sp, user); err != nil {
		return list, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT path, is_folder, created_at FROM agent_private_paths
		WHERE space_id = ? AND generation = ? ORDER BY path`, sp.ID, sp.Generation)
	if err != nil {
		return list, err
	}
	defer rows.Close()
	for rows.Next() {
		var m Mark
		if err := rows.Scan(&m.Path, &m.Folder, &m.CreatedAt); err != nil {
			return list, err
		}
		list.Paths = append(list.Paths, m)
	}
	return list, rows.Err()
}

func (s *Service) member(ctx context.Context, tx *sql.Tx, sp access.Space, user int64) (access.Space, error) {
	cur, err := s.spaces.CheckTx(ctx, tx, user, sp.ID)
	switch {
	case err != nil:
		return access.Space{}, err
	case cur.WorkspaceID != sp.WorkspaceID || cur.Generation != sp.Generation, !cur.Access.Allows(access.Read):
		return access.Space{}, access.ErrNotFound
	}
	return cur, nil
}

func (s *Service) Set(ctx context.Context, sp access.Space, user int64, path string, folder bool) (Mark, bool, error) {
	if err := knowledge.CheckPath(path); err != nil {
		return Mark{}, false, err
	}
	var mark Mark
	var created bool
	err := s.write(ctx, sp, user, func(tx *sql.Tx, cur access.Space) error {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO agent_private_paths (space_id, generation, path, is_folder, set_by)
			SELECT ?, ?, ?, ?, ? WHERE (SELECT count(*) FROM agent_private_paths WHERE space_id = ? AND generation = ?) < ?
			ON CONFLICT (space_id, generation, path) DO NOTHING`,
			cur.ID, cur.Generation, path, folder, user, cur.ID, cur.Generation, MaxMarks)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT path, is_folder, created_at FROM agent_private_paths
			WHERE space_id = ? AND generation = ? AND path = ?`, cur.ID, cur.Generation, path).
			Scan(&mark.Path, &mark.Folder, &mark.CreatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return apierr.New(http.StatusConflict, apierr.CodeAgentPrivateLimit, "too many private paths in this space",
				apierr.Params{"max": MaxMarks})
		}
		if err != nil {
			return err
		}
		created = n > 0
		if !created || cur.Kind != access.Shared {
			return nil
		}
		return record(ctx, tx, cur, user, audit.AgentPrivateSet, mark.Folder)
	})
	return mark, created, err
}

func (s *Service) Clear(ctx context.Context, sp access.Space, user int64, path string) error {
	return s.write(ctx, sp, user, func(tx *sql.Tx, cur access.Space) error {
		var folder bool
		err := tx.QueryRowContext(ctx, `DELETE FROM agent_private_paths
			WHERE space_id = ? AND generation = ? AND path = ? RETURNING is_folder`, cur.ID, cur.Generation, path).Scan(&folder)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if cur.Kind != access.Shared {
			return nil
		}
		return record(ctx, tx, cur, user, audit.AgentPrivateCleared, folder)
	})
}

func record(ctx context.Context, tx *sql.Tx, sp access.Space, user int64, action string, folder bool) error {
	return audit.Record(ctx, tx, audit.Event{
		Workspace: sp.WorkspaceID, Actor: user, Action: action, TargetType: audit.TargetSpace, Target: sp.ID,
		Details: audit.Details{"space_id": sp.ID, "folder": folder},
	})
}

func (s *Service) write(ctx context.Context, sp access.Space, user int64, fn func(tx *sql.Tx, cur access.Space) error) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			if rbErr := tx.Rollback(); !errors.Is(rbErr, sql.ErrTxDone) {
				err = errors.Join(err, rbErr)
			}
		}
	}()
	cur, err := s.member(ctx, tx, sp, user)
	if err != nil {
		return err
	}
	if err = fn(tx, cur); err != nil {
		return err
	}
	return tx.Commit()
}

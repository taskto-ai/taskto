package doccomments

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/mention"
	"taskto.ai/taskto/internal/notifications"
)

type Comment struct {
	ID         int64  `json:"id"`
	AuthorID   *int64 `json:"author_id"`
	AuthorName string `json:"author_name"`
	Body       string `json:"body"`
	CreatedAt  string `json:"created_at"`
}
type Thread struct {
	ID        int64     `json:"id"`
	AuthorID  *int64    `json:"author_id"`
	Resolved  bool      `json:"resolved"`
	CreatedAt string    `json:"created_at"`
	Comments  []Comment `json:"comments" apitypes:"nonnull"`
}
type List struct {
	Threads []Thread `json:"threads" apitypes:"nonnull"`
}
type Created struct {
	ID int64 `json:"id"`
}
type CreateRequest struct {
	Body string `json:"body"`
}
type ResolveRequest struct {
	Resolved *bool `json:"resolved"`
}

type Service struct {
	db     *sql.DB
	spaces *access.Checker
	docs   *knowledge.Store
}

func New(db *sql.DB, spaces *access.Checker, docs *knowledge.Store) *Service {
	return &Service{db, spaces, docs}
}

const boundary = `COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'document_removals'), 0)`
const alive = `NOT EXISTS (SELECT 1 FROM document_removals r WHERE r.space_id = t.space_id AND r.space_generation = t.space_generation AND r.path = t.path AND r.id > t.removal_seq)`

func (s *Service) document(ctx context.Context, sp access.Space, path string) (int64, error) {
	if sp.Kind != access.Shared || !knowledge.IsMarkdown(path) || len(path) > 1024 {
		return 0, knowledge.ErrNotFound
	}
	var seq int64
	if err := s.db.QueryRowContext(ctx, `SELECT `+boundary).Scan(&seq); err != nil {
		return 0, err
	}
	_, err := s.docs.ReadText(ctx, sp, path, "", 1<<20)
	return seq, err
}
func (s *Service) check(ctx context.Context, tx *sql.Tx, actor int64, sp access.Space, mutate bool) (access.Space, error) {
	cur, err := s.spaces.CheckTx(ctx, tx, actor, sp.ID)
	if err != nil {
		return cur, err
	}
	if cur.WorkspaceID != sp.WorkspaceID || cur.Generation != sp.Generation || cur.Kind != access.Shared || !cur.Access.Allows(access.Read) {
		return cur, access.ErrNotFound
	}
	if mutate && cur.ArchivedAt != nil {
		return cur, knowledge.ErrReadOnly
	}
	return cur, nil
}
func (s *Service) transact(ctx context.Context, actor int64, sp access.Space, path string, mutate bool, fn func(*sql.Tx, access.Space, int64) error) error {
	seq, err := s.document(ctx, sp, path)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !mutate})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	cur, err := s.check(ctx, tx, actor, sp, mutate)
	if err != nil {
		return err
	}
	var removed bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM document_removals WHERE space_id = ? AND space_generation = ? AND path = ? AND id > ?)`, sp.ID, sp.Generation, path, seq).Scan(&removed)
	if err != nil {
		return err
	}
	if removed {
		return knowledge.ErrNotFound
	}
	if err = fn(tx, cur, seq); err != nil {
		return err
	}
	return tx.Commit()
}
func validBody(body string) bool {
	return utf8.ValidString(body) && len(body) <= 16384 && strings.TrimSpace(body) != ""
}
func (s *Service) List(ctx context.Context, actor int64, sp access.Space, path string) (List, error) {
	out := List{Threads: []Thread{}}
	err := s.transact(ctx, actor, sp, path, false, func(tx *sql.Tx, _ access.Space, _ int64) error {
		rows, err := tx.QueryContext(ctx, `SELECT t.id, t.author_id, t.resolved, t.created_at FROM document_threads t WHERE t.workspace_id = ? AND t.space_id = ? AND t.space_generation = ? AND t.path = ? AND `+alive+` ORDER BY t.id`, sp.WorkspaceID, sp.ID, sp.Generation, path)
		if err != nil {
			return err
		}
		for rows.Next() {
			var t Thread
			if err := rows.Scan(&t.ID, &t.AuthorID, &t.Resolved, &t.CreatedAt); err != nil {
				rows.Close()
				return err
			}
			t.Comments = []Comment{}
			out.Threads = append(out.Threads, t)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for i := range out.Threads {
			rows, err := tx.QueryContext(ctx, `SELECT c.id, c.author_id, COALESCE(u.name, ''), c.body, c.created_at FROM document_comments c LEFT JOIN users u ON u.id = c.author_id WHERE c.thread_id = ? ORDER BY c.id`, out.Threads[i].ID)
			if err != nil {
				return err
			}
			for rows.Next() {
				var c Comment
				if err := rows.Scan(&c.ID, &c.AuthorID, &c.AuthorName, &c.Body, &c.CreatedAt); err != nil {
					rows.Close()
					return err
				}
				out.Threads[i].Comments = append(out.Threads[i].Comments, c)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}
func find(ctx context.Context, tx *sql.Tx, sp access.Space, path string, id int64) (*int64, error) {
	var author *int64
	err := tx.QueryRowContext(ctx, `SELECT t.author_id FROM document_threads t WHERE t.id = ? AND t.workspace_id = ? AND t.space_id = ? AND t.space_generation = ? AND t.path = ? AND `+alive, id, sp.WorkspaceID, sp.ID, sp.Generation, path).Scan(&author)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, knowledge.ErrNotFound
	}
	return author, err
}
func (s *Service) Create(ctx context.Context, actor int64, sp access.Space, path, body string) (int64, error) {
	if !validBody(body) {
		return 0, knowledge.ErrInvalid
	}
	var id int64
	err := s.transact(ctx, actor, sp, path, true, func(tx *sql.Tx, _ access.Space, seq int64) error {
		err := tx.QueryRowContext(ctx, `INSERT INTO document_threads(workspace_id, space_id, space_generation, path, removal_seq, author_id) VALUES (?, ?, ?, ?, ?, ?) RETURNING id`, sp.WorkspaceID, sp.ID, sp.Generation, path, seq, actor).Scan(&id)
		if err != nil {
			return err
		}
		return addComment(ctx, tx, sp, id, actor, body)
	})
	return id, err
}
func (s *Service) Reply(ctx context.Context, actor int64, sp access.Space, path string, id int64, body string) error {
	if !validBody(body) {
		return knowledge.ErrInvalid
	}
	return s.transact(ctx, actor, sp, path, true, func(tx *sql.Tx, _ access.Space, _ int64) error {
		if _, err := find(ctx, tx, sp, path, id); err != nil {
			return err
		}
		return addComment(ctx, tx, sp, id, actor, body)
	})
}

func addComment(ctx context.Context, tx *sql.Tx, sp access.Space, thread, actor int64, body string) error {
	var comment int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO document_comments(thread_id, author_id, body) VALUES (?, ?, ?) RETURNING id`, thread, actor, body).Scan(&comment); err != nil {
		return err
	}
	seen := map[int64]bool{actor: true}
	for _, user := range mention.Parse(body) {
		if seen[user] {
			continue
		}
		seen[user] = true
		ok, err := access.CanReadIn(ctx, tx, user, sp.ID)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err := notifications.Add(ctx, tx, notifications.Notice{UserID: user, WorkspaceID: sp.WorkspaceID, Kind: notifications.KindDocumentMention, Ref: notifications.Ref{Space: sp.ID, Thread: thread, Comment: comment, User: actor}, DedupeKey: fmt.Sprintf("document-comment:%d", comment)}); err != nil {
			return err
		}
	}
	return nil
}
func (s *Service) Resolve(ctx context.Context, actor int64, sp access.Space, path string, id int64, resolved bool) error {
	return s.transact(ctx, actor, sp, path, true, func(tx *sql.Tx, cur access.Space, _ int64) error {
		author, err := find(ctx, tx, sp, path, id)
		if err != nil {
			return err
		}
		if (author == nil || *author != actor) && !cur.Access.Allows(access.Write) {
			return knowledge.ErrReadOnly
		}
		_, err = tx.ExecContext(ctx, `UPDATE document_threads SET resolved = ? WHERE id = ?`, resolved, id)
		return err
	})
}

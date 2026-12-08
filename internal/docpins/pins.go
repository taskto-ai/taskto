package docpins

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/knowledge"
)

type List struct {
	Docs []knowledge.Entry `json:"docs" apitypes:"nonnull"`
}
type Service struct {
	db     *sql.DB
	spaces *access.Checker
	docs   *knowledge.Store
}

func New(db *sql.DB, spaces *access.Checker, docs *knowledge.Store) *Service {
	return &Service{db, spaces, docs}
}

func lastRemoval(ctx context.Context, q access.Querier, sp access.Space, path string) (int64, error) {
	var seq int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM document_removals
		WHERE space_id = ? AND space_generation = ? AND path = ?`, sp.ID, sp.Generation, path).Scan(&seq)
	return seq, err
}

func documentIdentity(sp access.Space, path string, seq int64) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%d:%d:%d:%s", sp.ID, sp.Generation, seq, path)))
}

func (s *Service) Identity(ctx context.Context, sp access.Space, path string) (string, error) {
	seq, err := lastRemoval(ctx, s.db, sp, path)
	return documentIdentity(sp, path, seq), err
}

func (s *Service) check(ctx context.Context, tx *sql.Tx, actor int64, sp access.Space, write bool) error {
	cur, err := s.spaces.CheckTx(ctx, tx, actor, sp.ID)
	if err != nil {
		return err
	}
	if cur.WorkspaceID != sp.WorkspaceID || cur.Generation != sp.Generation || cur.Kind != access.Shared || !cur.Access.Allows(access.Read) {
		return access.ErrNotFound
	}
	if write && (!cur.Access.Allows(access.Write) || cur.ArchivedAt != nil) {
		return knowledge.ErrReadOnly
	}
	return nil
}
func (s *Service) Routes(mux *http.ServeMux) {
	const route = "/api/workspaces/{workspace}/spaces/{space}/document-pins"
	mux.Handle("GET "+route, s.spaces.RequireSpace(access.Read, http.HandlerFunc(s.list)))
	mux.Handle("PUT "+route, s.spaces.RequireSpace(access.Write, http.HandlerFunc(s.change)))
	mux.Handle("DELETE "+route, s.spaces.RequireSpace(access.Write, http.HandlerFunc(s.change)))
}
func args(r *http.Request) (int64, access.Space) {
	u, _ := auth.UserFrom(r.Context())
	sp, _ := access.SpaceFrom(r.Context())
	return u.ID, sp
}
func respond(w http.ResponseWriter, r *http.Request, v any, err error) {
	if err != nil {
		knowledge.Fail(w, r, err)
		return
	}
	if v == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}
func (s *Service) change(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	actor, sp := args(r)
	path := r.URL.Query().Get("path")
	if sp.Kind != access.Shared || len(path) > 1024 || path == "" {
		respond(w, r, nil, knowledge.ErrNotFound)
		return
	}
	identity := r.URL.Query().Get("identity")
	if len(identity) != sha256.Size*2 {
		respond(w, r, nil, knowledge.ErrInvalid)
		return
	}
	seq, err := lastRemoval(ctx, s.db, sp, path)
	if err != nil {
		respond(w, r, nil, err)
		return
	}
	_, err = s.docs.CurrentEntry(ctx, sp, path)
	if err != nil {
		respond(w, r, nil, err)
		return
	}
	if identity != documentIdentity(sp, path, seq) {
		respond(w, r, nil, knowledge.ErrConflict)
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		respond(w, r, nil, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err = s.check(ctx, tx, actor, sp, true); err != nil {
		respond(w, r, nil, err)
		return
	}
	current, err := lastRemoval(ctx, tx, sp, path)
	if err == nil && current != seq {
		err = knowledge.ErrConflict
	}
	if err != nil {
		respond(w, r, nil, err)
		return
	}
	if r.Method == http.MethodPut {
		_, err = tx.ExecContext(ctx, `INSERT INTO document_pins(workspace_id,space_id,space_generation,path,removal_seq) VALUES(?,?,?,?,?) ON CONFLICT(space_id,space_generation,path) DO UPDATE SET removal_seq=excluded.removal_seq`, sp.WorkspaceID, sp.ID, sp.Generation, path, seq)
	} else {
		_, err = tx.ExecContext(ctx, `DELETE FROM document_pins WHERE workspace_id=? AND space_id=? AND space_generation=? AND path=?`, sp.WorkspaceID, sp.ID, sp.Generation, path)
	}
	if err == nil {
		err = tx.Commit()
	}
	respond(w, r, nil, err)
}
func (s *Service) list(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	actor, sp := args(r)
	if sp.Kind != access.Shared {
		respond(w, r, nil, access.ErrNotFound)
		return
	}
	rows, err := s.db.QueryContext(ctx, `SELECT path,removal_seq FROM document_pins WHERE workspace_id=? AND space_id=? AND space_generation=? ORDER BY path`, sp.WorkspaceID, sp.ID, sp.Generation)
	if err != nil {
		respond(w, r, nil, err)
		return
	}
	type pin struct {
		path string
		seq  int64
	}
	pins := []pin{}
	for rows.Next() {
		var p pin
		if err = rows.Scan(&p.path, &p.seq); err != nil {
			break
		}
		pins = append(pins, p)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		respond(w, r, nil, err)
		return
	}
	type found struct {
		entry knowledge.Entry
		seq   int64
	}
	foundDocs := []found{}
	for _, p := range pins {
		d, e := s.docs.CurrentEntry(ctx, sp, p.path)
		if errors.Is(e, knowledge.ErrNotFound) {
			continue
		}
		if e != nil {
			respond(w, r, nil, e)
			return
		}
		foundDocs = append(foundDocs, found{d, p.seq})
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		respond(w, r, nil, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err = s.check(ctx, tx, actor, sp, false); err != nil {
		respond(w, r, nil, err)
		return
	}
	out := List{Docs: []knowledge.Entry{}}
	for _, d := range foundDocs {
		var alive bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM document_pins p WHERE p.workspace_id=? AND p.space_id=? AND p.space_generation=? AND p.path=? AND p.removal_seq=? AND NOT EXISTS (SELECT 1 FROM document_removals r WHERE r.space_id=p.space_id AND r.space_generation=p.space_generation AND r.path=p.path AND r.id>p.removal_seq))`, sp.WorkspaceID, sp.ID, sp.Generation, d.entry.Path, d.seq).Scan(&alive)
		if err != nil {
			break
		}
		if alive {
			out.Docs = append(out.Docs, d.entry)
		}
	}
	if err == nil {
		err = tx.Commit()
	}
	respond(w, r, out, err)
}

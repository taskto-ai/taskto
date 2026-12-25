package whiteboard

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-git/go-git/v5/plumbing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/live"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/ratelimit"
	"taskto.ai/taskto/internal/whiteboard/scene"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

const (
	Kind          = "whiteboard"
	EventOps      = "ops"
	EventReplaced = "replaced"
	EventReload   = "reload"
	FlushEvery    = 2 * time.Minute
	SnapshotNote  = "Whiteboard edited"
	rateBatches   = 120
	rateWindow    = 10 * time.Second
	rateBytes     = 16 << 10
)

var errGone = apierr.New(http.StatusNotFound, apierr.CodeDocNotFound, "that whiteboard doesn't exist, or no longer does")

type Options struct {
	Now         func() time.Time
	After       func(d time.Duration, f func()) (stop func())
	BeforeApply func(path string)
	AfterRead   func(path string)

	AfterSnapshotPut func(path string)
	AfterImageWrite  func(id string)

	DataDir   string
	Quota     *quota.Service
	ImageWait time.Duration
}

type Snapshot struct {
	Version   int                        `json:"version"`
	Elements  []json.RawMessage          `json:"elements" apitypes:"json,nonnull"`
	AppState  map[string]json.RawMessage `json:"appState" apitypes:"json,nonnull"`
	Seq       int64                      `json:"seq"`
	Discarded int64                      `json:"discarded"`
}

type batch struct {
	Version int        `json:"v"`
	Ops     []scene.Op `json:"ops"`
}

type Service struct {
	db      *sql.DB
	kb      *knowledge.Store
	hub     *live.Hub
	checker *access.Checker
	limit   *ratelimit.Limiter
	cursors *ratelimit.Limiter
	opts    Options

	uploads    *ratelimit.Limiter
	decoding   chan struct{}
	imageLocks [64]sync.Mutex

	loadMu    sync.Mutex
	mu        sync.Mutex
	open      map[key]*board
	uploading map[int64]int
	lines     map[int64]*line
}

type key struct {
	space, generation int64
	path              string
}

type board struct {
	svc  *Service
	id   int64
	key  key
	sp   access.Space
	mu   sync.Mutex
	gone atomic.Bool

	writing   atomic.Pointer[string]
	state     scene.Scene
	old       *shapes.Board
	seq       int64
	committed int64
	discarded int64
	version   string
	saved     string
	editor    int64
	stop      func()
}

func New(db *sql.DB, kb *knowledge.Store, hub *live.Hub, checker *access.Checker, opts Options) *Service {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.After == nil {
		opts.After = func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		}
	}
	if opts.ImageWait == 0 {
		opts.ImageWait = imageWait
	}
	s := &Service{db: db, kb: kb, hub: hub, checker: checker, opts: opts, open: map[key]*board{},
		limit: ratelimit.New(rateBatches, rateWindow, opts.Now), cursors: ratelimit.New(cursorRate, cursorWindow, opts.Now),
		uploads: ratelimit.New(imageRate, imageWindow, opts.Now), decoding: make(chan struct{}, 1), uploading: map[int64]int{}, lines: map[int64]*line{}}
	kb.OnCommit(s.committed)
	kb.SetWhiteboards(s)
	return s
}

func (b *board) topic() live.Topic {
	return live.Topic{Kind: Kind, SpaceID: b.key.space, Generation: b.key.generation, ResourceID: b.id}
}

func (s *Service) board(ctx context.Context, sp access.Space, path string) (*board, error) {
	k := key{sp.ID, sp.Generation, path}
	if b := s.cached(k); b != nil {
		return b, nil
	}
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	for {
		if b := s.cached(k); b != nil {
			return b, nil
		}
		b, err := s.load(ctx, sp, k)
		if err != nil {
			return nil, err
		}
		cur, err := s.kb.Read(ctx, sp, path, "")
		if err == nil && cur.Version == b.version {
			return b, nil
		}
		b.evict()
		if err != nil {
			return nil, err
		}
	}
}

func (s *Service) load(ctx context.Context, sp access.Space, k key) (*board, error) {
	doc, err := s.kb.Read(ctx, sp, k.path, "")
	if err != nil {
		return nil, err
	}
	if s.opts.AfterRead != nil {
		s.opts.AfterRead(k.path)
	}
	b := &board{svc: s, key: k, sp: sp, version: doc.Version}
	if err := b.read(doc.Content); err != nil {
		return nil, err
	}
	if err := s.settleImages(ctx, sp, k.path, b.state.Images()); err != nil {
		slog.Warn("whiteboard: finding the images of a board", "path", k.path, "err", err)
	}
	if err := b.restore(ctx); err != nil {
		return nil, err
	}
	if err := b.convert(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.open[k] = b
	s.mu.Unlock()
	b.mu.Lock()
	if b.seq > b.committed && b.stop == nil {
		b.stop = s.schedule(b)
	}
	b.mu.Unlock()
	return b, nil
}

func (b *board) read(content []byte) error {
	if scene.FileVersion(content) == scene.Version {
		state, err := scene.Parse(content)
		b.state = state
		return err
	}
	old, err := shapes.Parse(content)
	b.old = &old
	return err
}

func (b *board) convert() error {
	if b.old == nil {
		return nil
	}
	state, err := scene.FromShapes(*b.old)
	if err != nil {
		return err
	}
	b.state, b.old = state, nil
	return nil
}

func (b *board) replayBatch(raw []byte) error {
	if len(raw) > 0 && raw[0] == '[' {
		var ops []shapes.Op
		if err := json.Unmarshal(raw, &ops); err != nil {
			return err
		}
		if b.old == nil {
			return errors.New("a batch of the first format follows one of the second")
		}
		next, err := shapes.Apply(*b.old, ops)
		if err != nil {
			return err
		}
		b.old = &next
		return nil
	}
	var logged batch
	if err := json.Unmarshal(raw, &logged); err != nil {
		return err
	}
	if logged.Version != scene.Version {
		return fmt.Errorf("a batch of version %d", logged.Version)
	}
	if err := b.convert(); err != nil {
		return err
	}
	next, _, err := scene.Apply(b.state, logged.Ops)
	if err != nil {
		return err
	}
	b.state = next
	return nil
}

func (s *Service) cached(k key) *board {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open[k]
}

func (b *board) restore(ctx context.Context) error {
	tx, err := b.svc.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var version, pendingVersion string
	var pendingSeq int64
	var editor sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT id, version, seq, committed_seq, discarded, editor_id, pending_version, pending_seq
		FROM whiteboards WHERE space_id = ? AND generation = ? AND path = ?`, b.key.space, b.key.generation, b.key.path).
		Scan(&b.id, &version, &b.seq, &b.committed, &b.discarded, &editor, &pendingVersion, &pendingSeq)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		err = tx.QueryRowContext(ctx, `INSERT INTO whiteboards (space_id, generation, path, version)
			SELECT id, generation, ?, ? FROM spaces WHERE id = ? AND generation = ?
			RETURNING id`, b.key.path, b.version, b.key.space, b.key.generation).Scan(&b.id)
		if errors.Is(err, sql.ErrNoRows) {
			err = access.ErrNotFound
		}
	case err == nil && version != b.version && pendingVersion == b.version && pendingSeq <= b.seq:
		if _, err = tx.ExecContext(ctx, `UPDATE whiteboards SET version = ?, committed_seq = ?, pending_version = '', pending_seq = 0
			WHERE id = ? AND version = ?`, b.version, pendingSeq, b.id, version); err == nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM whiteboard_ops WHERE board_id = ? AND seq <= ?`, b.id, pendingSeq)
		}
		if err == nil {
			b.editor = editor.Int64
			b.committed = pendingSeq
			err = b.replay(ctx, tx)
		}
	case err == nil && version != b.version:
		b.id, b.seq, b.discarded, err = resetIn(ctx, tx, b.key, b.version)
		b.committed = b.seq
	case err == nil:
		b.editor = editor.Int64
		if pendingVersion != "" {
			_, err = tx.ExecContext(ctx, `UPDATE whiteboards SET pending_version = '', pending_seq = 0 WHERE id = ?`, b.id)
		}
		if err == nil {
			err = b.replay(ctx, tx)
		}
	}
	if err == nil {
		err = tx.Commit()
	}
	return err
}

func resetIn(ctx context.Context, tx *sql.Tx, k key, version string) (id, seq, dropped int64, err error) {
	err = tx.QueryRowContext(ctx, `UPDATE whiteboards SET version = ?, seq = seq + 1, committed_seq = seq + 1,
		discarded = CASE WHEN seq > committed_seq THEN seq - committed_seq ELSE discarded END,
		pending_version = '', pending_seq = 0
		WHERE space_id = ? AND generation = ? AND path = ? RETURNING id, seq, discarded`,
		version, k.space, k.generation, k.path).Scan(&id, &seq, &dropped)
	if err == nil {
		_, err = tx.ExecContext(ctx, `DELETE FROM whiteboard_ops WHERE board_id = ?`, id)
	}
	return
}

func (s *Service) committed(sp access.Space, changes []knowledge.Change) {
	for _, c := range changes {
		if !shapes.IsPath(c.Path) {
			continue
		}
		k := key{sp.ID, sp.Generation, c.Path}
		if b := s.cached(k); b != nil {
			if own := b.writing.Load(); own != nil && *own == c.Version {
				continue
			}
			b.evict()
		}
		if err := s.replace(k, c.Version); err != nil {
			slog.Error("whiteboard: its document was changed by someone else and the board could not be reset", "path", c.Path, "err", err)
		}
	}
}

func (s *Service) replace(k key, version string) error {
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	id, seq, dropped, err := resetIn(ctx, tx, k, version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	slog.Warn("whiteboard: its document was changed by someone else; their version wins", "path", k.path, "discarded", dropped)
	payload, _ := json.Marshal(map[string]int64{"seq": seq, "discarded": dropped})
	_, err = s.hub.Publish(live.Topic{Kind: Kind, SpaceID: k.space, Generation: k.generation, ResourceID: id}, EventReplaced, payload)
	return err
}

func (b *board) replay(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT seq, ops FROM whiteboard_ops WHERE board_id = ? AND seq > ? ORDER BY seq`, b.id, b.committed)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var seq int64
		var raw string
		if err := rows.Scan(&seq, &raw); err != nil {
			return err
		}
		if err := b.replayBatch([]byte(raw)); err != nil {
			return fmt.Errorf("whiteboard %d: the log at %d doesn't apply: %w", b.id, seq, err)
		}
	}
	return rows.Err()
}

func (s *Service) Snapshot(ctx context.Context, sp access.Space, path string) (Snapshot, error) {
	for {
		b, err := s.board(ctx, sp, path)
		if err != nil {
			return Snapshot{}, err
		}
		b.mu.Lock()
		snap, dead := b.snapshot(), b.gone.Load()
		b.mu.Unlock()
		if !dead {
			return snap, nil
		}
	}
}

func (b *board) snapshot() Snapshot {
	view := b.state.View
	if view == nil {
		view = map[string]json.RawMessage{}
	}
	return Snapshot{Version: scene.Version, Elements: b.state.Raw(), AppState: view, Seq: b.seq, Discarded: b.discarded}
}

var errRetired = errors.New("whiteboard: the board was put away while the request waited")

func (s *Service) admit(user int64, size int) error {
	for range 1 + size/rateBytes {
		if ok, _ := s.limit.Take(fmt.Sprint(user)); !ok {
			return apierr.New(http.StatusTooManyRequests, apierr.CodeWhiteboardRateLimited, "too many changes at once: slow down")
		}
	}
	return nil
}

func (s *Service) Apply(ctx context.Context, user int64, sp access.Space, path string, ops []scene.Op) (int64, error) {
	size, err := scene.Marshal(ops)
	if err != nil {
		return 0, err
	}
	if err := s.admit(user, len(size)); err != nil {
		return 0, err
	}
	for {
		b, err := s.board(ctx, sp, path)
		if err != nil {
			return 0, err
		}
		if seq, err := b.apply(ctx, user, ops); !errors.Is(err, errRetired) {
			return seq, err
		}
	}
}

func (b *board) apply(ctx context.Context, user int64, sent []scene.Op) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.gone.Load() {
		return 0, errRetired
	}
	next, ops, err := scene.Apply(b.state, sent)
	if err != nil {
		return 0, err
	}
	raw, err := scene.Marshal(batch{Version: scene.Version, Ops: ops})
	if err != nil {
		return 0, err
	}
	seq := b.seq + 1
	event := EventOps
	payload, err := scene.Marshal(map[string]any{"seq": seq, "ops": ops})
	if err == nil && len(payload) > live.MaxEventBytes {
		event = EventReload
		payload, err = scene.Marshal(map[string]int64{"seq": seq})
	}
	if err != nil {
		return 0, err
	}
	if b.svc.opts.BeforeApply != nil {
		b.svc.opts.BeforeApply(b.key.path)
	}
	tx, err := b.svc.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	now, err := b.svc.checker.CheckTx(ctx, tx, user, b.key.space)
	switch {
	case err != nil:
		return 0, err
	case now.Generation != b.key.generation:
		return 0, access.ErrNotFound
	case !now.Access.Allows(access.Write):
		return 0, apierr.New(http.StatusForbidden, apierr.CodeSpaceReadOnly, knowledge.ErrReadOnly.Error())
	}
	if err := b.admitImages(ctx, tx, next); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE whiteboards SET seq = ?, editor_id = ?, discarded = 0 WHERE id = ? AND seq = ?`, seq, user, b.id, b.seq)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return 0, errRetired
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO whiteboard_ops (board_id, seq, ops) VALUES (?, ?, ?)`, b.id, seq, string(raw)); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	b.state, b.seq, b.editor, b.discarded = next, seq, user, 0
	if _, err := b.svc.hub.Publish(b.topic(), event, payload); err != nil {
		slog.Error("whiteboard: announcing a change", "board", b.id, "err", err)
	}
	if b.stop == nil {
		b.stop = b.svc.schedule(b)
	}
	return seq, nil
}

func (s *Service) schedule(b *board) func() {
	return s.opts.After(FlushEvery, func() { s.flush(context.Background(), b) })
}

func (s *Service) flush(ctx context.Context, b *board) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stop != nil {
		b.stop()
		b.stop = nil
	}
	if b.gone.Load() || b.seq == b.committed {
		return
	}
	if err := b.save(ctx); err != nil {
		slog.Warn("whiteboard: saving a snapshot; it is tried again", "board", b.id, "err", err)
		b.stop = s.schedule(b)
	}
}

func (b *board) save(ctx context.Context) error {
	by := knowledge.Author{Name: "Whiteboard", Email: "whiteboard@localhost"}
	err := b.svc.db.QueryRowContext(ctx, `SELECT name, email FROM users WHERE id = ?`, b.editor).Scan(&by.Name, &by.Email)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	content, err := scene.Encode(b.state)
	if err != nil {
		return err
	}
	want := plumbing.ComputeHash(plumbing.BlobObject, content).String()
	b.writing.Store(&want)
	defer b.writing.Store(nil)
	if err := b.intend(ctx, want); err != nil {
		return err
	}
	sp := b.sp
	sp.Access = access.Write
	res, err := b.svc.kb.Put(ctx, sp, b.key.path, content, b.version, by, SnapshotNote)
	if errors.Is(err, knowledge.ErrConflict) || errors.Is(err, access.ErrNotFound) {
		b.evict()
		return nil
	}
	if err != nil {
		return err
	}
	if b.svc.opts.AfterSnapshotPut != nil {
		b.svc.opts.AfterSnapshotPut(b.key.path)
	}
	b.saved = res.Doc.Version
	if err := b.finish(ctx, res.Doc.Version); err != nil {
		return err
	}
	b.evict()
	return nil
}

type unsettled struct {
	pending string
	kept    string
}

func (b *board) intend(ctx context.Context, version string) error {
	var before *unsettled
	for {
		pending, err := b.intendIn(ctx, version, before)
		if err != nil || pending == "" {
			return err
		}
		doc, err := b.svc.kb.Read(ctx, b.sp, b.key.path, "")
		if err != nil {
			return err
		}
		before = &unsettled{pending: pending, kept: doc.Version}
	}
}

func (b *board) intendIn(ctx context.Context, version string, before *unsettled) (unread string, err error) {
	tx, err := b.svc.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE whiteboards SET pending_version = ?, pending_seq = ?
		WHERE id = ? AND version = ? AND seq = ? AND pending_version = ''`, version, b.seq, b.id, b.version, b.seq)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return "", tx.Commit()
	}
	var rowVersion, pending string
	var rowSeq, pendingSeq int64
	err = tx.QueryRowContext(ctx, `SELECT version, seq, pending_version, pending_seq FROM whiteboards WHERE id = ?`, b.id).
		Scan(&rowVersion, &rowSeq, &pending, &pendingSeq)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (rowVersion != b.version || rowSeq != b.seq)) {
		b.evict()
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if before == nil || before.pending != pending {
		return pending, nil
	}
	stopped, err := b.reconcile(ctx, tx, *before, pendingSeq)
	if err != nil || stopped {
		return "", err
	}
	res, err = tx.ExecContext(ctx, `UPDATE whiteboards SET pending_version = ?, pending_seq = ?
		WHERE id = ? AND version = ? AND seq = ?`, version, b.seq, b.id, b.version, b.seq)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		b.evict()
		return "", nil
	}
	return "", tx.Commit()
}

func (b *board) reconcile(ctx context.Context, tx *sql.Tx, before unsettled, pendingSeq int64) (stopped bool, err error) {
	switch before.kept {
	case before.pending:
		res, err := tx.ExecContext(ctx, `UPDATE whiteboards SET version = ?, committed_seq = ?, pending_version = '', pending_seq = 0
			WHERE id = ? AND version = ? AND seq = ?`, before.pending, pendingSeq, b.id, b.version, b.seq)
		if err != nil {
			return false, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			b.evict()
			return true, nil
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM whiteboard_ops WHERE board_id = ? AND seq <= ?`, b.id, pendingSeq); err != nil {
			return false, err
		}
		b.version, b.committed = before.pending, pendingSeq
		return false, nil
	case b.version:
		return false, nil
	default:
		b.evict()
		return true, nil
	}
}

func (b *board) finish(ctx context.Context, version string) error {
	tx, err := b.svc.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE whiteboards SET version = ?, committed_seq = ?, pending_version = '', pending_seq = 0
		WHERE id = ? AND version = ? AND seq = ?`, version, b.seq, b.id, b.version, b.seq)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM whiteboard_ops WHERE board_id = ? AND seq <= ?`, b.id, b.seq); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *board) evict() {
	b.gone.Store(true)
	b.svc.mu.Lock()
	if b.svc.open[b.key] == b {
		delete(b.svc.open, b.key)
	}
	b.svc.mu.Unlock()
}

func (s *Service) Close(ctx context.Context) {
	s.mu.Lock()
	boards := make([]*board, 0, len(s.open))
	for _, b := range s.open {
		boards = append(boards, b)
	}
	s.mu.Unlock()
	for _, b := range boards {
		s.flush(ctx, b)
	}
}

func (s *Service) Recover(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT w.space_id, s.workspace_id, w.generation, w.path
		FROM whiteboards w JOIN spaces s ON s.id = w.space_id AND s.generation = w.generation
		WHERE w.seq > w.committed_seq AND s.archived_at IS NULL ORDER BY w.id`)
	if err != nil {
		slog.Error("whiteboard: finding boards with unsaved changes at start", "err", err)
		return err
	}
	type unsaved struct {
		sp   access.Space
		path string
	}
	var due []unsaved
	for rows.Next() {
		var u unsaved
		if err := rows.Scan(&u.sp.ID, &u.sp.WorkspaceID, &u.sp.Generation, &u.path); err != nil {
			_ = rows.Close()
			slog.Error("whiteboard: finding boards with unsaved changes at start", "err", err)
			return err
		}
		u.sp.Access = access.Read
		due = append(due, u)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		slog.Error("whiteboard: finding boards with unsaved changes at start", "err", err)
		return err
	}
	for _, u := range due {
		b, err := s.board(ctx, u.sp, u.path)
		if err != nil {
			slog.Warn("whiteboard: recovering a board that still has a log", "path", u.path, "err", err)
			continue
		}
		s.flush(ctx, b)
	}
	return nil
}

func (s *Service) stillThere(ctx context.Context, b *board) error {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM whiteboards WHERE id = ? AND space_id = ? AND generation = ? AND version <> ''`,
		b.id, b.key.space, b.key.generation).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return errGone
	}
	return err
}

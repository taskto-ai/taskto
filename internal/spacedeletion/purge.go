package spacedeletion

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/legalholds"
	"taskto.ai/taskto/internal/schedule"
)

const Kind schedule.Kind = "space.purge"

const (
	BlockedLegalHold        = "legal_hold"
	BlockedNoBackupSchedule = "no_backup_schedule"
	BlockedBackupPending    = "backup_pending"
	BlockedBackupUnreadable = "backup_unreadable"
	BlockedFilesNotRemoved  = "files_not_removed"
)

const (
	checkEvery   = 15 * time.Minute
	moreInterval = 5 * time.Second
	defaultBatch = 500
	defaultSlice = 30 * time.Second
	stampFormat  = "2006-01-02T15:04:05.000Z"
)

type Outcome int

const (
	OutcomeEnded Outcome = iota
	OutcomeNotDue
	OutcomeBlocked
	OutcomeMore
	OutcomePurged
	outcomeProceed
)

var (
	errHeld       = errors.New("a legal hold covers the space")
	errNotPurging = errors.New("the deletion is no longer purging")
)

type Knowledge interface {
	StashSpace(sp access.Space) error
	UnstashSpace(sp access.Space) error
	DropStashedSpace(sp access.Space) error
	ForgetSpace(sp access.Space)
}

type WorkingFolders interface {
	ReleaseSpace(ctx context.Context, space, generation int64) error
}

type PurgeOptions struct {
	DB             *sql.DB
	DataDir        string
	Scheduler      *schedule.Service
	Knowledge      Knowledge
	WorkingFolders WorkingFolders
	Clock          func() time.Time
	Batch          int
	Slice          time.Duration
}

type Purger struct {
	o       PurgeOptions
	unarmed sync.Map
}

func (p *Purger) SetWorkingFolders(w WorkingFolders) { p.o.WorkingFolders = w }

func NewPurger(o PurgeOptions) *Purger {
	if o.Clock == nil {
		o.Clock = time.Now
	}
	if o.Batch <= 0 {
		o.Batch = defaultBatch
	}
	if o.Slice <= 0 {
		o.Slice = defaultSlice
	}
	return &Purger{o: o}
}

func (p *Purger) Attach() error {
	return p.o.Scheduler.RegisterServer(Kind, p.handle)
}

type payload struct {
	Deletion int64 `json:"deletion"`
}

func jobKey(id int64) string { return "purge:" + strconv.FormatInt(id, 10) }

func (p *Purger) handle(ctx context.Context, j schedule.Job) error {
	var in payload
	if err := json.Unmarshal(j.Payload, &in); err != nil || in.Deletion <= 0 {
		return schedule.Permanent(errors.New("the job names no deletion"))
	}
	out, err := p.Purge(ctx, in.Deletion)
	if err != nil {
		return err
	}
	switch out {
	case OutcomeEnded, OutcomePurged:
		return p.write(ctx, func(tx *sql.Tx) error {
			_, err := p.o.Scheduler.Cancel(ctx, tx, j.UserID, Kind, j.DedupeKey)
			return err
		})
	case OutcomeMore:
		return p.write(ctx, func(tx *sql.Tx) error {
			if err := p.o.Scheduler.Claim(ctx, tx, j); err != nil {
				return err
			}
			j.RunAt = p.o.Clock().Add(moreInterval)
			_, err := p.o.Scheduler.Reschedule(ctx, tx, j)
			return err
		})
	}
	return nil
}

func (p *Purger) Reconcile(ctx context.Context) error {
	rows, err := p.o.DB.QueryContext(ctx, `
		SELECT d.id, d.workspace_id, d.purge_after,
			coalesce(
				(SELECT m.user_id FROM memberships m WHERE m.workspace_id = d.workspace_id AND m.user_id = d.requested_by AND m.role = 'admin'),
				(SELECT min(m.user_id) FROM memberships m WHERE m.workspace_id = d.workspace_id AND m.role = 'admin'), 0)
		FROM space_deletions d
		WHERE d.state IN (?, ?) AND NOT EXISTS (SELECT 1 FROM scheduled_jobs j
			WHERE j.kind = ? AND j.dedupe_key = 'purge:' || d.id AND j.state IN ('pending', 'running'))`,
		StateRequested, StatePurging, string(Kind))
	if err != nil {
		return err
	}
	type todo struct {
		id, workspace, owner int64
		at                   string
	}
	var found []todo
	for rows.Next() {
		var t todo
		if err := rows.Scan(&t.id, &t.workspace, &t.at, &t.owner); err != nil {
			_ = rows.Close()
			return err
		}
		found = append(found, t)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var errs []error
	for _, t := range found {
		if t.owner == 0 {
			if _, seen := p.unarmed.LoadOrStore(t.id, struct{}{}); !seen {
				slog.Warn("space deletion: its workspace has no admin to arm the purge for; it waits", "deletion", t.id)
			}
			continue
		}
		p.unarmed.Delete(t.id)
		due, err := time.Parse(stampFormat, t.at)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		body, err := json.Marshal(payload{Deletion: t.id})
		if err != nil {
			return err
		}
		err = p.write(ctx, func(tx *sql.Tx) error {
			_, err := p.o.Scheduler.Reschedule(ctx, tx, schedule.Job{
				Kind: Kind, UserID: t.owner, WorkspaceID: t.workspace, DedupeKey: jobKey(t.id), Payload: body, RunAt: due, Every: checkEvery,
			})
			return err
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("arming the purge of deletion %d: %w", t.id, err))
		}
	}
	return errors.Join(errs...)
}

func (p *Purger) Maintain(ctx context.Context, interval time.Duration) {
	pass := func() {
		if err := p.Reconcile(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("space deletion: arming a purge failed; it is tried again", "err", err)
		}
	}
	pass()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pass()
		}
	}
}

type purgeRow struct {
	id          int64
	workspace   int64
	space       int64
	generation  int64
	state       string
	requestedAt string
	purgeAfter  string
}

func (t purgeRow) asSpace() access.Space {
	return access.Space{ID: t.space, WorkspaceID: t.workspace, Generation: t.generation, Access: access.Write}
}

func (p *Purger) load(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, id int64) (purgeRow, bool, error) {
	var t purgeRow
	err := q.QueryRowContext(ctx, `SELECT id, workspace_id, space_id, space_generation, state, requested_at, purge_after
		FROM space_deletions WHERE id = ?`, id).
		Scan(&t.id, &t.workspace, &t.space, &t.generation, &t.state, &t.requestedAt, &t.purgeAfter)
	if errors.Is(err, sql.ErrNoRows) {
		return purgeRow{}, false, nil
	}
	return t, err == nil, err
}

func (t purgeRow) pending() bool { return t.state == StateRequested || t.state == StatePurging }

func (p *Purger) backupBlock(requestedAt string) string {
	return BackupGate(p.o.DataDir, requestedAt)
}

func BackupGate(dataDir, requestedAt string) string {
	st, ok, err := backup.ReadStatus(dataDir)
	switch {
	case err != nil:
		return BlockedBackupUnreadable
	case !ok:
		return BlockedNoBackupSchedule
	}
	requested, err := time.Parse(stampFormat, requestedAt)
	if err != nil {
		return BlockedBackupUnreadable
	}
	if !st.CoversSince(requested) {
		return BlockedBackupPending
	}
	return ""
}

func (p *Purger) Purge(ctx context.Context, id int64) (Outcome, error) {
	t, out, err := p.claim(ctx, id)
	if out == OutcomeBlocked && t.state == StatePurging {
		p.unstash(t)
	}
	if err != nil || out != outcomeProceed {
		return out, err
	}
	deadline := time.Now().Add(p.o.Slice)
	for _, b := range batches {
		for {
			if err := ctx.Err(); err != nil {
				return OutcomeMore, err
			}
			n, err := p.batch(ctx, t, b)
			if errors.Is(err, errNotPurging) {
				return OutcomeEnded, nil
			}
			if errors.Is(err, errHeld) {
				return p.heldOutcome(ctx, t)
			}
			if err != nil {
				return OutcomeMore, fmt.Errorf("removing %s of space %d: %w", b.table, t.space, err)
			}
			if n < int64(p.o.Batch) {
				break
			}
			if time.Now().After(deadline) {
				return OutcomeMore, nil
			}
		}
	}
	if p.o.WorkingFolders != nil {
		if err := p.o.WorkingFolders.ReleaseSpace(ctx, t.space, t.generation); err != nil {
			slog.Warn("space deletion: the working folders of conversations were not released; it is tried again", "deletion", t.id, "err", err)
			return p.filesBlocked(ctx, t, err)
		}
	}
	if err := p.guard(ctx, t); errors.Is(err, errHeld) {
		return p.heldOutcome(ctx, t)
	} else if err != nil {
		return OutcomeMore, err
	}
	if err := p.o.Knowledge.StashSpace(t.asSpace()); err != nil {
		slog.Warn("space deletion: the space's files were not set aside; it is tried again", "deletion", t.id, "err", err)
		return p.filesBlocked(ctx, t, err)
	}
	if err := p.finish(ctx, t); err != nil {
		p.unstash(t)
		switch {
		case errors.Is(err, errNotPurging):
			return OutcomeEnded, nil
		case errors.Is(err, errHeld):
			return p.heldOutcome(ctx, t)
		}
		return OutcomeMore, err
	}
	if err := p.o.Knowledge.DropStashedSpace(t.asSpace()); err != nil {
		slog.Warn("space deletion: the space's files were not removed; it is tried again", "deletion", t.id, "err", err)
		return p.filesBlocked(ctx, t, err)
	}
	if err := p.markPurged(ctx, t); errors.Is(err, errNotPurging) {
		return OutcomeEnded, nil
	} else if err != nil {
		return OutcomeMore, err
	}
	p.o.Knowledge.ForgetSpace(t.asSpace())
	slog.Info("space deletion: purged a shared space", "deletion", t.id, "space", t.space)
	return OutcomePurged, nil
}

func (p *Purger) heldOutcome(ctx context.Context, t purgeRow) (Outcome, error) {
	p.unstash(t)
	return OutcomeBlocked, p.block(ctx, t.id, BlockedLegalHold)
}

func (p *Purger) filesBlocked(ctx context.Context, t purgeRow, cause error) (Outcome, error) {
	if berr := p.block(ctx, t.id, BlockedFilesNotRemoved); berr != nil {
		return OutcomeMore, errors.Join(cause, berr)
	}
	return OutcomeBlocked, cause
}

func (p *Purger) unstash(t purgeRow) {
	if err := p.o.Knowledge.UnstashSpace(t.asSpace()); err != nil {
		slog.Warn("space deletion: the space's files were not brought back; it is tried again", "deletion", t.id, "err", err)
	}
}

func (p *Purger) claim(ctx context.Context, id int64) (purgeRow, Outcome, error) {
	pre, found, err := p.load(ctx, p.o.DB, id)
	if err != nil {
		return purgeRow{}, OutcomeEnded, err
	}
	if !found || !pre.pending() {
		return purgeRow{}, OutcomeEnded, nil
	}
	blocked := ""
	if pre.state == StateRequested {
		blocked = p.backupBlock(pre.requestedAt)
	}
	var t purgeRow
	out := outcomeProceed
	err = p.write(ctx, func(tx *sql.Tx) error {
		out = outcomeProceed
		cur, ok, err := p.load(ctx, tx, id)
		if err != nil {
			return err
		}
		t = cur
		if !ok || !t.pending() {
			out = OutcomeEnded
			return nil
		}
		now := p.o.Clock().UTC()
		due, err := time.Parse(stampFormat, t.purgeAfter)
		if err != nil {
			return err
		}
		if now.Before(due) {
			out = OutcomeNotDue
			return nil
		}
		held, err := legalholds.SpaceHeld(ctx, tx, t.workspace, t.space, t.generation)
		if err != nil {
			return err
		}
		if held {
			out = OutcomeBlocked
			return p.setBlocked(ctx, tx, t.id, BlockedLegalHold)
		}
		if t.state == StateRequested {
			if blocked != "" {
				out = OutcomeBlocked
				return p.setBlocked(ctx, tx, t.id, blocked)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE space_deletions SET state = ?, purge_started_at = ?, purge_blocked = NULL, purge_checked_at = ?
				WHERE id = ? AND state = ?`, StatePurging, stamp(now), stamp(now), t.id, StateRequested); err != nil {
				return err
			}
			return nil
		}
		return p.setBlocked(ctx, tx, t.id, "")
	})
	return t, out, err
}

func stamp(t time.Time) string { return t.UTC().Format(stampFormat) }

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (p *Purger) setBlocked(ctx context.Context, x execer, id int64, reason string) error {
	var value any
	if reason != "" {
		value = reason
	}
	_, err := x.ExecContext(ctx, `UPDATE space_deletions SET purge_blocked = ?, purge_checked_at = ? WHERE id = ? AND state IN (?, ?)`,
		value, stamp(p.o.Clock()), id, StateRequested, StatePurging)
	return err
}

func (p *Purger) block(ctx context.Context, id int64, reason string) error {
	return p.write(ctx, func(tx *sql.Tx) error { return p.setBlocked(ctx, tx, id, reason) })
}

func (p *Purger) held(ctx context.Context, tx *sql.Tx, t purgeRow) error {
	held, err := legalholds.SpaceHeld(ctx, tx, t.workspace, t.space, t.generation)
	if err != nil {
		return err
	}
	if held {
		return errHeld
	}
	return nil
}

func (p *Purger) guard(ctx context.Context, t purgeRow) error {
	return p.write(ctx, func(tx *sql.Tx) error { return p.held(ctx, tx, t) })
}

type batchStep struct {
	table string
	query string
}

var batches = []batchStep{
	{"app_attachments", `DELETE FROM app_attachments WHERE (rowid) IN (SELECT rowid FROM app_attachments WHERE space_id = ? LIMIT ?)`},
	{"search_chunks", `DELETE FROM search_chunks WHERE (rowid) IN (SELECT rowid FROM search_chunks WHERE doc_id IN (SELECT id FROM search_docs WHERE space_id = ?) LIMIT ?)`},
	{"search_docs", `DELETE FROM search_docs WHERE (rowid) IN (SELECT rowid FROM search_docs WHERE space_id = ? LIMIT ?)`},
	{"record_history", `DELETE FROM record_history WHERE (rowid) IN (SELECT rowid FROM record_history WHERE collection_id IN (SELECT id FROM record_collections WHERE space_id = ?) LIMIT ?)`},
	{"records", `DELETE FROM records WHERE (rowid) IN (SELECT rowid FROM records WHERE collection_id IN (SELECT id FROM record_collections WHERE space_id = ?) LIMIT ?)`},
	{"record_collection_history", `DELETE FROM record_collection_history WHERE (rowid) IN (SELECT rowid FROM record_collection_history WHERE collection_id IN (SELECT id FROM record_collections WHERE space_id = ?) LIMIT ?)`},
	{"cards", `DELETE FROM cards WHERE (rowid) IN (SELECT rowid FROM cards WHERE board_id IN (SELECT id FROM boards WHERE space_id = ?) LIMIT ?)`},
	{"whiteboard_ops", `DELETE FROM whiteboard_ops WHERE (board_id, seq) IN (SELECT board_id, seq FROM whiteboard_ops WHERE board_id IN (SELECT id FROM whiteboards WHERE space_id = ?) LIMIT ?)`},
	{"whiteboard_image_links", `DELETE FROM whiteboard_image_links WHERE (space_id, path, image_id) IN (SELECT space_id, path, image_id FROM whiteboard_image_links WHERE space_id = ? LIMIT ?)`},
	{"whiteboard_images", `DELETE FROM whiteboard_images WHERE (space_id, id) IN (SELECT space_id, id FROM whiteboard_images WHERE space_id = ? LIMIT ?)`},
	{"document_comments", `DELETE FROM document_comments WHERE (rowid) IN (SELECT rowid FROM document_comments WHERE thread_id IN (SELECT id FROM document_threads WHERE space_id = ?) LIMIT ?)`},
	{"app_operations", `DELETE FROM app_operations WHERE (rowid) IN (SELECT rowid FROM app_operations WHERE app_id IN (SELECT id FROM apps WHERE space_id = ?) LIMIT ?)`},
	{"app_message_receipts", `DELETE FROM app_message_receipts WHERE (rowid) IN (SELECT rowid FROM app_message_receipts WHERE app_id IN (SELECT id FROM apps WHERE space_id = ?) LIMIT ?)`},
	{"publication_snapshots", `DELETE FROM publication_snapshots WHERE (rowid) IN (SELECT rowid FROM publication_snapshots WHERE publication_id IN (SELECT id FROM publications WHERE space_id = ?) LIMIT ?)`},
}

func (p *Purger) batch(ctx context.Context, t purgeRow, b batchStep) (int64, error) {
	var n int64
	err := p.write(ctx, func(tx *sql.Tx) error {
		n = 0
		cur, found, err := p.load(ctx, tx, t.id)
		if err != nil {
			return err
		}
		if !found || cur.state != StatePurging {
			return errNotPurging
		}
		if err := p.held(ctx, tx, t); err != nil {
			return err
		}
		n, err = p.deleteBatch(ctx, tx, t.asSpace(), b)
		return err
	})
	return n, err
}

func (p *Purger) deleteBatch(ctx context.Context, tx *sql.Tx, sp access.Space, b batchStep) (int64, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM spaces WHERE id = ? AND generation = ?)`, sp.ID, sp.Generation).Scan(&exists); err != nil {
		return 0, err
	}
	if !exists {
		return 0, nil
	}
	res, err := tx.ExecContext(ctx, b.query, sp.ID, p.o.Batch)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

var counted = []struct{ name, query string }{
	{"boards", `SELECT count(*) FROM boards WHERE space_id = ?`},
	{"apps", `SELECT count(*) FROM apps WHERE space_id = ?`},
	{"collections", `SELECT count(*) FROM record_collections WHERE space_id = ?`},
	{"skills", `SELECT count(*) FROM skills WHERE space_id = ?`},
	{"pins", `SELECT count(*) FROM document_pins WHERE space_id = ?`},
	{"publications", `SELECT count(*) FROM publications WHERE space_id = ?`},
	{"whiteboards", `SELECT count(*) FROM whiteboards WHERE space_id = ?`},
	{"members", `SELECT count(*) FROM space_members WHERE space_id = ?`},
}

func (p *Purger) finish(ctx context.Context, t purgeRow) error {
	return p.write(ctx, func(tx *sql.Tx) error {
		cur, found, err := p.load(ctx, tx, t.id)
		if err != nil {
			return err
		}
		if !found || cur.state != StatePurging {
			return errNotPurging
		}
		if err := p.held(ctx, tx, t); err != nil {
			return err
		}
		return deleteSpaceRows(ctx, tx, t.asSpace(), true)
	})
}

func deleteSpaceRows(ctx context.Context, tx *sql.Tx, sp access.Space, audited bool) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM spaces WHERE id = ? AND generation = ?)`, sp.ID, sp.Generation).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return nil
	}
	if audited {
		details := audit.Details{}
		for _, c := range counted {
			var n int64
			if err := tx.QueryRowContext(ctx, c.query, sp.ID).Scan(&n); err != nil {
				return err
			}
			details[c.name] = n
		}
		if err := audit.Record(ctx, tx, audit.Event{
			Workspace: sp.WorkspaceID, Action: audit.SpaceDeleted, TargetType: audit.TargetSpace, Target: sp.ID, Details: details,
		}); err != nil {
			return err
		}
	}
	for _, q := range []string{
		`DELETE FROM assistant_batch_items WHERE space_id = ?`,
		`DELETE FROM purge_anonymized WHERE space_id = ?`,
		`DELETE FROM conversation_agents WHERE scope = 'space' AND space_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, sp.ID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM cli_file_copies WHERE space_id = ? AND generation = ?`, sp.ID, sp.Generation); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM spaces WHERE id = ? AND generation = ?`, sp.ID, sp.Generation)
	return err
}

func (p *Purger) markPurged(ctx context.Context, t purgeRow) error {
	return p.write(ctx, func(tx *sql.Tx) error {
		cur, found, err := p.load(ctx, tx, t.id)
		if err != nil {
			return err
		}
		if !found || cur.state != StatePurging {
			return errNotPurging
		}
		now := stamp(p.o.Clock())
		_, err = tx.ExecContext(ctx, `UPDATE space_deletions SET state = ?, purged_at = ?, purge_blocked = NULL, purge_checked_at = ? WHERE id = ? AND state = ?`,
			StatePurged, now, now, t.id, StatePurging)
		return err
	})
}

func (p *Purger) write(ctx context.Context, fn func(*sql.Tx) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := p.o.DB.BeginTx(context.WithoutCancel(ctx), nil)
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
	if err := fn(tx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

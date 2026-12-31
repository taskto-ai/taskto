package workspacedeletion

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/legalholds"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/spacedeletion"
	"taskto.ai/taskto/internal/unattended"
)

const Kind schedule.Kind = "workspace.purge"

const (
	BlockedLegalHold        = spacedeletion.BlockedLegalHold
	BlockedNoBackupSchedule = spacedeletion.BlockedNoBackupSchedule
	BlockedBackupPending    = spacedeletion.BlockedBackupPending
	BlockedBackupUnreadable = spacedeletion.BlockedBackupUnreadable
	BlockedFilesNotRemoved  = spacedeletion.BlockedFilesNotRemoved
	BlockedCleanupsPending  = "cleanups_pending"
	BlockedCLIWorkerAway    = "cli_worker_away"
	BlockedSetupWorkspace   = "setup_workspace"
	BlockedPurgeFailed      = "purge_failed"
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
	errHeld       = errors.New("a legal hold is in force in the workspace")
	errNotPurging = errors.New("the deletion is no longer purging")
	errSetup      = errors.New("the setup workspace is never purged")
	errSpaces     = errors.New("a space of the workspace is still there")
	errLate       = errors.New("a conversation of the workspace was made after its batch")
)

type Cleanups interface {
	RunCleanups(ctx context.Context) error
	RecordWorkspaceProviders(ctx context.Context, tx *sql.Tx, workspace int64) error
}

type PurgeOptions struct {
	DB         *sql.DB
	DataDir    string
	Scheduler  *schedule.Service
	Spaces     *spacedeletion.Purger
	Cleanups   Cleanups
	WorkerAway func(ctx context.Context) bool
	RemoveAll  func(string) error
	Clock      func() time.Time
	Batch      int
	Slice      time.Duration
}

type Purger struct {
	o       PurgeOptions
	unarmed sync.Map
}

func NewPurger(o PurgeOptions) *Purger {
	if o.Clock == nil {
		o.Clock = time.Now
	}
	if o.RemoveAll == nil {
		o.RemoveAll = os.RemoveAll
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

const operatorSQL = `SELECT m.user_id FROM memberships m
	JOIN workspaces w ON w.id = m.workspace_id AND w.is_setup = 1
	JOIN users u ON u.id = m.user_id AND u.disabled_at IS NULL
	WHERE m.role = 'admin'`

func (p *Purger) Reconcile(ctx context.Context) error {
	rows, err := p.o.DB.QueryContext(ctx, `
		SELECT d.id, d.purge_after, (SELECT id FROM workspaces WHERE is_setup = 1),
			coalesce((`+operatorSQL+` AND m.user_id = d.requested_by), (SELECT min(user_id) FROM (`+operatorSQL+`)), 0)
		FROM workspace_deletions d
		JOIN workspaces w ON w.id = d.workspace_id AND w.created_at = d.workspace_created_at AND w.is_setup = 0
		WHERE d.state IN (?, ?) AND NOT EXISTS (SELECT 1 FROM scheduled_jobs j
			WHERE j.kind = ? AND j.dedupe_key = 'purge:' || d.id AND j.state IN ('pending', 'running'))`,
		StateRequested, StatePurging, string(Kind))
	if err != nil {
		return err
	}
	type todo struct {
		id, setup, owner int64
		at               string
	}
	var found []todo
	for rows.Next() {
		var t todo
		if err := rows.Scan(&t.id, &t.at, &t.setup, &t.owner); err != nil {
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
				slog.Warn("workspace deletion: the server has no operator to arm the purge for; it waits", "deletion", t.id)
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
				Kind: Kind, UserID: t.owner, WorkspaceID: t.setup, DedupeKey: jobKey(t.id), Payload: body, RunAt: due, Every: checkEvery,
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
			slog.Warn("workspace deletion: arming a purge failed; it is tried again", "err", err)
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
	createdAt   string
	state       string
	requestedAt string
	purgeAfter  string
}

type reader interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (p *Purger) load(ctx context.Context, q reader, id int64) (purgeRow, bool, error) {
	var t purgeRow
	err := q.QueryRowContext(ctx, `SELECT id, workspace_id, workspace_created_at, state, requested_at, purge_after
		FROM workspace_deletions WHERE id = ?`, id).
		Scan(&t.id, &t.workspace, &t.createdAt, &t.state, &t.requestedAt, &t.purgeAfter)
	if errors.Is(err, sql.ErrNoRows) {
		return purgeRow{}, false, nil
	}
	return t, err == nil, err
}

func (t purgeRow) pending() bool { return t.state == StateRequested || t.state == StatePurging }

type identity int

const (
	identityGone identity = iota
	identitySetup
	identityOK
)

func (p *Purger) identity(ctx context.Context, q reader, t purgeRow) (identity, error) {
	var created string
	var setup bool
	err := q.QueryRowContext(ctx, `SELECT created_at, is_setup FROM workspaces WHERE id = ?`, t.workspace).Scan(&created, &setup)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return identityGone, nil
	case err != nil:
		return identityGone, err
	case created != t.createdAt:
		return identityGone, nil
	case setup:
		return identitySetup, nil
	}
	return identityOK, nil
}

func (p *Purger) Purge(ctx context.Context, id int64) (Outcome, error) {
	t, out, err := p.claim(ctx, id)
	if err != nil || out != outcomeProceed {
		return out, err
	}
	return p.run(ctx, t)
}

func (p *Purger) run(ctx context.Context, t purgeRow) (Outcome, error) {
	deadline := time.Now().Add(p.o.Slice)
	guard := p.guard(t)
	spaces, err := p.spaces(ctx, t.workspace)
	if err != nil {
		return p.stopped(ctx, t, err)
	}
	for _, sp := range spaces {
		done, err := p.o.Spaces.Remove(ctx, sp, guard, deadline)
		if err != nil {
			return p.stopped(ctx, t, err)
		}
		if !done {
			return OutcomeMore, nil
		}
	}
	more, err := p.batches(ctx, t, guard, deadline)
	if err != nil {
		return p.stopped(ctx, t, err)
	}
	if more {
		return OutcomeMore, nil
	}
	if waits, err := p.outsideWork(ctx, t, guard); err != nil {
		return p.stopped(ctx, t, err)
	} else if waits != "" {
		return OutcomeBlocked, p.block(ctx, t.id, waits)
	}
	if err := p.removeFiles(ctx, t, guard); err != nil {
		return p.stopped(ctx, t, err)
	}
	if err := p.finish(ctx, t); err != nil {
		return p.stopped(ctx, t, err)
	}
	p.runCleanups(ctx, t)
	slog.Info("workspace deletion: purged a workspace", "deletion", t.id, "workspace", t.workspace)
	return OutcomePurged, nil
}

func (p *Purger) stopped(ctx context.Context, t purgeRow, err error) (Outcome, error) {
	switch {
	case errors.Is(err, errNotPurging):
		return OutcomeEnded, nil
	case errors.Is(err, errHeld):
		return OutcomeBlocked, p.block(ctx, t.id, BlockedLegalHold)
	case errors.Is(err, errSpaces), errors.Is(err, errLate):
		return OutcomeMore, nil
	case errors.Is(err, errSetup):
		return OutcomeBlocked, p.block(ctx, t.id, BlockedSetupWorkspace)
	case errors.Is(err, spacedeletion.ErrFilesNotRemoved):
		slog.Warn("workspace deletion: files were not removed; it is tried again", "deletion", t.id, "err", err)
		if berr := p.block(ctx, t.id, BlockedFilesNotRemoved); berr != nil {
			return OutcomeMore, errors.Join(err, berr)
		}
		return OutcomeBlocked, err
	}
	if ctx.Err() != nil {
		return OutcomeMore, err
	}
	slog.Warn("workspace deletion: a pass failed; it is tried again", "deletion", t.id, "err", err)
	if berr := p.block(ctx, t.id, BlockedPurgeFailed); berr != nil {
		return OutcomeMore, errors.Join(err, berr)
	}
	return OutcomeMore, err
}

func (p *Purger) spaces(ctx context.Context, workspace int64) ([]access.Space, error) {
	rows, err := p.o.DB.QueryContext(ctx, `SELECT id, generation FROM spaces WHERE workspace_id = ? ORDER BY kind = 'private', id`, workspace)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []access.Space
	for rows.Next() {
		sp := access.Space{WorkspaceID: workspace, Access: access.Write}
		if err := rows.Scan(&sp.ID, &sp.Generation); err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

func (p *Purger) guard(t purgeRow) spacedeletion.Guard {
	return func(ctx context.Context, tx *sql.Tx) error { return p.check(ctx, tx, t) }
}

func (p *Purger) check(ctx context.Context, tx *sql.Tx, t purgeRow) error {
	cur, found, err := p.load(ctx, tx, t.id)
	if err != nil {
		return err
	}
	if !found || cur.state != StatePurging {
		return errNotPurging
	}
	switch who, err := p.identity(ctx, tx, t); {
	case err != nil:
		return err
	case who == identitySetup:
		return errSetup
	case who == identityGone:
		return errNotPurging
	}
	held, err := legalholds.WorkspaceHeld(ctx, tx, t.workspace)
	if err != nil {
		return err
	}
	if held {
		return errHeld
	}
	return nil
}

type batchStep struct {
	name       string
	statements []string
}

const conversationCleanups = `INSERT INTO purge_cleanups (user_id, kind, target, created_at)
	SELECT owner_id, 'agent_conversation', CAST(agent_id AS TEXT), @now FROM conversations`

func deleteWhere(table, where string) string {
	return `DELETE FROM ` + table + ` WHERE rowid IN (SELECT rowid FROM ` + table + ` WHERE ` + where + ` LIMIT @limit)`
}

func deleteByKey(table, key, where string) string {
	return `DELETE FROM ` + table + ` WHERE (` + key + `) IN (SELECT ` + key + ` FROM ` + table + ` WHERE ` + where + ` LIMIT @limit)`
}

const inWorkspaceNotifications = "notification_id IN (SELECT id FROM notifications WHERE workspace_id = @workspace)"

var batches = []batchStep{
	{"conversation_file_reads", []string{deleteByKey("conversation_file_reads", "conversation_id, ref", "conversation_id IN (SELECT id FROM conversations WHERE workspace_id = @workspace)")}},
	{"conversations", []string{
		conversationCleanups + ` WHERE id IN (SELECT id FROM conversations WHERE workspace_id = @workspace ORDER BY id LIMIT @limit)
			ON CONFLICT (kind, target) DO NOTHING`,
		`DELETE FROM conversations WHERE id IN (SELECT id FROM conversations WHERE workspace_id = @workspace ORDER BY id LIMIT @limit)`,
	}},
	{"email_deliveries", []string{deleteWhere("email_deliveries", inWorkspaceNotifications)}},
	{"push_deliveries", []string{deleteWhere("push_deliveries", inWorkspaceNotifications)}},
	{"notifications", []string{deleteWhere("notifications", "workspace_id = @workspace")}},
	{"agent_usage_daily", []string{deleteWhere("agent_usage_daily", "workspace_id = @workspace")}},
	{"agent_activity_daily", []string{deleteByKey("agent_activity_daily", "user_id, workspace_id, day, kind, name", "workspace_id = @workspace")}},
	{"routine_runs", []string{deleteWhere("routine_runs", "routine_id IN (SELECT id FROM routines WHERE workspace_id = @workspace)")}},
	{"routine_agent_calls", []string{deleteWhere("routine_agent_calls", "routine_id IN (SELECT id FROM routines WHERE workspace_id = @workspace)")}},
	{"unattended_turns", []string{deleteWhere("unattended_turns", "workspace_id = @workspace AND state = 'ended'")}},
	{"scim_users", []string{deleteWhere("scim_users", "workspace_id = @workspace")}},
	{"access_tokens", []string{deleteWhere("access_tokens", "workspace_id = @workspace")}},
	{"usage_budget_reservations", []string{deleteWhere("usage_budget_reservations", "workspace_id = @workspace")}},
	{"usage_budget_alerts", []string{deleteByKey("usage_budget_alerts", "workspace_id, user_id, month, threshold", "workspace_id = @workspace")}},
	{"usage_budgets", []string{deleteWhere("usage_budgets", "workspace_id = @workspace")}},
	{"usage_group_budgets", []string{deleteWhere("usage_group_budgets", "workspace_id = @workspace")}},
	{"memory_notes", []string{deleteWhere("memory_notes", "workspace_id = @workspace")}},
	{"integration_events", []string{deleteWhere("integration_events", "integration_id IN (SELECT id FROM integrations WHERE workspace_id = @workspace)")}},
	{"integration_messages", []string{deleteWhere("integration_messages", "integration_id IN (SELECT id FROM integrations WHERE workspace_id = @workspace)")}},
	{"audit_events", []string{deleteWhere("audit_events", "workspace_id = @workspace")}},
}

func (p *Purger) batches(ctx context.Context, t purgeRow, guard spacedeletion.Guard, deadline time.Time) (bool, error) {
	for _, b := range batches {
		for {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			var n int64
			err := p.write(ctx, func(tx *sql.Tx) error {
				if err := guard(ctx, tx); err != nil {
					return err
				}
				args := []any{sql.Named("workspace", t.workspace), sql.Named("limit", p.o.Batch), sql.Named("now", stamp(p.o.Clock()))}
				for _, q := range b.statements {
					res, err := tx.ExecContext(ctx, q, args...)
					if err != nil {
						return err
					}
					if n, err = res.RowsAffected(); err != nil {
						return err
					}
				}
				if n == 0 {
					return nil
				}
				_, err := tx.ExecContext(ctx, `UPDATE workspace_deletions
					SET purge_removed = json_set(purge_removed, '$.' || ?, coalesce(json_extract(purge_removed, '$.' || ?), 0) + ?) WHERE id = ?`,
					b.name, b.name, n, t.id)
				return err
			})
			if err != nil {
				if errors.Is(err, errNotPurging) || errors.Is(err, errHeld) || errors.Is(err, errSetup) {
					return false, err
				}
				return false, fmt.Errorf("removing %s of workspace %d: %w", b.name, t.workspace, err)
			}
			if n < int64(p.o.Batch) {
				break
			}
			if time.Now().After(deadline) {
				return true, nil
			}
		}
	}
	return false, nil
}

func (p *Purger) runCleanups(ctx context.Context, t purgeRow) {
	if p.o.Cleanups == nil {
		return
	}
	if err := p.o.Cleanups.RunCleanups(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("workspace deletion: steps outside the database are not done yet; they are tried again", "deletion", t.id, "err", err)
	}
}

func (p *Purger) outsideWork(ctx context.Context, t purgeRow, guard spacedeletion.Guard) (string, error) {
	var open, forWorker bool
	err := p.write(ctx, func(tx *sql.Tx) error {
		if err := guard(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM node_turns WHERE workspace_id = ? AND (
			(ended_at IS NOT NULL AND (stop_confirmed_at IS NOT NULL OR (end_kind = 'done' AND start_unknown = 0)))
			OR node_id IN (SELECT id FROM nodes WHERE removed_at IS NOT NULL))`, t.workspace); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM node_turns WHERE workspace_id = ?)
			OR EXISTS (SELECT 1 FROM conversation_child_aborts WHERE workspace_id = ?)
			OR EXISTS (SELECT 1 FROM unattended_turns WHERE workspace_id = ? AND state <> 'ended')`, t.workspace, t.workspace, t.workspace).Scan(&open); err != nil {
			return err
		}
		var err error
		forWorker, err = unattended.WaitsForWorker(ctx, tx, t.workspace)
		return err
	})
	switch {
	case err != nil:
		return "", err
	case forWorker && p.o.WorkerAway != nil && p.o.WorkerAway(ctx):
		return BlockedCLIWorkerAway, nil
	case open:
		return BlockedCleanupsPending, nil
	}
	return "", nil
}

func (p *Purger) removeFiles(ctx context.Context, t purgeRow, guard spacedeletion.Guard) error {
	if err := p.write(ctx, func(tx *sql.Tx) error { return guard(ctx, tx) }); err != nil {
		return err
	}
	dir := filepath.Join(p.o.DataDir, "workspaces", strconv.FormatInt(t.workspace, 10))
	if err := p.o.RemoveAll(dir); err != nil {
		return errors.Join(spacedeletion.ErrFilesNotRemoved, err)
	}
	return nil
}

func (p *Purger) claim(ctx context.Context, id int64) (purgeRow, Outcome, error) {
	pre, found, err := p.load(ctx, p.o.DB, id)
	if err != nil {
		return purgeRow{}, OutcomeEnded, err
	}
	if !found {
		return purgeRow{}, OutcomeEnded, nil
	}
	blocked := ""
	if pre.state == StateRequested {
		blocked = spacedeletion.BackupGate(p.o.DataDir, pre.requestedAt)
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
		switch who, err := p.identity(ctx, tx, t); {
		case err != nil:
			return err
		case who == identityGone:
			out = OutcomeEnded
			return nil
		case who == identitySetup:
			out = OutcomeBlocked
			return p.setBlocked(ctx, tx, t.id, BlockedSetupWorkspace)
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
		held, err := legalholds.WorkspaceHeld(ctx, tx, t.workspace)
		if err != nil {
			return err
		}
		if held {
			out = OutcomeBlocked
			return p.setBlocked(ctx, tx, t.id, BlockedLegalHold)
		}
		if t.state != StateRequested {
			return p.setBlocked(ctx, tx, t.id, "")
		}
		if blocked != "" {
			out = OutcomeBlocked
			return p.setBlocked(ctx, tx, t.id, blocked)
		}
		res, err := tx.ExecContext(ctx, `UPDATE workspace_deletions SET state = ?, purge_started_at = ?, purge_blocked = NULL, purge_checked_at = ?
			WHERE id = ? AND state = ?`, StatePurging, stamp(now), stamp(now), t.id, StateRequested)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			out = OutcomeEnded
		}
		t.state = StatePurging
		return nil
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
	_, err := x.ExecContext(ctx, `UPDATE workspace_deletions SET purge_blocked = ?, purge_checked_at = ? WHERE id = ? AND state IN (?, ?)`,
		value, stamp(p.o.Clock()), id, StateRequested, StatePurging)
	return err
}

func (p *Purger) block(ctx context.Context, id int64, reason string) error {
	return p.write(ctx, func(tx *sql.Tx) error { return p.setBlocked(ctx, tx, id, reason) })
}

var counted = []struct{ name, query string }{
	{"members", `SELECT count(*) FROM memberships WHERE workspace_id = ?`},
	{"invites", `SELECT count(*) FROM invites WHERE workspace_id = ?`},
	{"conversations", `SELECT count(*) FROM conversations WHERE workspace_id = ?`},
	{"integrations", `SELECT count(*) FROM integrations WHERE workspace_id = ?`},
	{"audit_events", `SELECT count(*) FROM audit_events WHERE workspace_id = ?`},
}

func (p *Purger) finish(ctx context.Context, t purgeRow) error {
	return p.write(ctx, func(tx *sql.Tx) error {
		if err := p.check(ctx, tx, t); err != nil {
			return err
		}
		var removedJSON string
		if err := tx.QueryRowContext(ctx, `SELECT purge_removed FROM workspace_deletions WHERE id = ?`, t.id).Scan(&removedJSON); err != nil {
			return err
		}
		var removed map[string]int64
		if err := json.Unmarshal([]byte(removedJSON), &removed); err != nil {
			return err
		}
		var remain bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM spaces WHERE workspace_id = ?)`, t.workspace).Scan(&remain); err != nil {
			return err
		}
		if remain {
			return errSpaces
		}
		var late bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE workspace_id = ?)`, t.workspace).Scan(&late); err != nil {
			return err
		}
		if late {
			return errLate
		}
		details := audit.Details{}
		for _, c := range counted {
			var n int64
			if err := tx.QueryRowContext(ctx, c.query, t.workspace).Scan(&n); err != nil {
				return err
			}
			details[c.name] = n + removed[c.name]
		}
		var setup int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM workspaces WHERE is_setup = 1`).Scan(&setup); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{
			Workspace: setup, Action: audit.WorkspacePurged, TargetType: audit.TargetWorkspace, Target: t.workspace,
			TargetCreated: t.createdAt, Details: details,
		}); err != nil {
			return err
		}
		if p.o.Cleanups != nil {
			if err := p.o.Cleanups.RecordWorkspaceProviders(ctx, tx, t.workspace); err != nil {
				return err
			}
		}
		now := stamp(p.o.Clock())
		res, err := tx.ExecContext(ctx, `UPDATE workspace_deletions SET state = ?, purged_at = ?, purge_blocked = NULL, purge_checked_at = ?
			WHERE id = ? AND state = ?`, StatePurged, now, now, t.id, StatePurging)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return errNotPurging
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM workspaces WHERE id = ? AND created_at = ? AND is_setup = 0`, t.workspace, t.createdAt)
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

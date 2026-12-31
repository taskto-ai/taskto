package routines

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/notifications"
)

func PauseRestored(ctx context.Context, tx *sql.Tx) error { return New(nil).pauseRestored(ctx, tx) }

type restoredRoutine struct {
	id, workspace, owner int64
	lastRunOpen          bool
}

type member struct{ workspace, user int64 }

func (s *Service) pauseRestored(ctx context.Context, tx *sql.Tx) error {
	if known, err := hasColumn(ctx, tx, "routines", "paused_at"); err != nil || !known {
		return err
	}
	builtIn := ``
	if coding, err := hasColumn(ctx, tx, "routine_runs", "acceptance"); err != nil {
		return err
	} else if coding {
		builtIn = ` AND routine_runs.acceptance = ''`
	}
	if err := followSentRestored(ctx, tx, builtIn); err != nil {
		return err
	}
	if err := dropUnsentRestored(ctx, tx, builtIn); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM scheduled_jobs WHERE kind = ?`, string(KindRun)); err != nil {
		return err
	}
	current, err := knowsRestorePause(ctx, tx)
	if err != nil {
		return err
	}
	active, err := activeRestored(ctx, tx, current)
	if err != nil {
		return err
	}
	told := map[member]bool{}
	paused := map[int64]int{}
	for _, r := range active {
		tell := true
		if current {
			tell, err = s.pauseOneRestored(ctx, tx, r)
		} else {
			err = s.pauseOlderRestored(ctx, tx, r.id)
		}
		if err != nil {
			return err
		}
		paused[r.workspace]++
		if tell {
			told[member{r.workspace, r.owner}] = true
		}
	}
	if err := s.tellRestored(ctx, tx, told); err != nil || !current {
		return err
	}
	return recordRestored(ctx, tx, paused)
}

func hasColumn(ctx context.Context, tx *sql.Tx, table, column string) (bool, error) {
	var has bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pragma_table_info(?) WHERE name = ?)`, table, column).Scan(&has)
	return has, err
}

func knowsRestorePause(ctx context.Context, tx *sql.Tx) (bool, error) {
	var knows bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'routines' AND instr(sql, ?) > 0)`,
		"'"+PauseRestore+"'").Scan(&knows)
	return knows, err
}

func followSentRestored(ctx context.Context, tx *sql.Tx, builtIn string) error {
	_, err := ids(ctx, tx, `UPDATE routine_runs SET state = 'running', conversation_id = c.id, submission_id = c.origin_submission
		FROM conversations c WHERE c.origin = 'routine-run:' || routine_runs.id AND c.origin_submission IS NOT NULL AND routine_runs.state = 'starting'`+builtIn+` RETURNING id`)
	return err
}

func dropUnsentRestored(ctx context.Context, tx *sql.Tx, builtIn string) error {
	unsent, err := ids(ctx, tx, `DELETE FROM routine_runs WHERE state = 'starting'`+builtIn+` RETURNING id`)
	if err != nil {
		return err
	}
	final, err := hasColumn(ctx, tx, "routines", "final_run_id")
	if err != nil {
		return err
	}
	for _, run := range unsent {
		if _, err := tx.ExecContext(ctx, `DELETE FROM scheduled_jobs WHERE kind = ? AND dedupe_key = ?`, string(KindFinish), finishKey(run)); err != nil {
			return err
		}
		if !final {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE routines SET final_run_id = NULL WHERE final_run_id = ?`, run); err != nil {
			return err
		}
	}
	return nil
}

func activeRestored(ctx context.Context, tx *sql.Tx, current bool) ([]restoredRoutine, error) {
	lastRunOpen := `0`
	if current {
		lastRunOpen = `final_run_id IS NOT NULL`
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, workspace_id, owner_id, `+lastRunOpen+` FROM routines WHERE paused_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var active []restoredRoutine
	for rows.Next() {
		var r restoredRoutine
		if err := rows.Scan(&r.id, &r.workspace, &r.owner, &r.lastRunOpen); err != nil {
			_ = rows.Close()
			return nil, err
		}
		active = append(active, r)
	}
	return active, errors.Join(rows.Err(), rows.Close())
}

func (s *Service) pauseOneRestored(ctx context.Context, tx *sql.Tx, active restoredRoutine) (tell bool, err error) {
	r, err := s.scan(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM routines WHERE routines.id = ?`, active.id))
	if err != nil {
		return false, err
	}
	reason := PauseRestore
	_, err = r.next(s.clock())
	ended := errors.Is(err, ErrEnded)
	if ended {
		reason = ""
	}
	at := s.stamp()
	_, err = tx.ExecContext(ctx, `UPDATE routines SET paused_at = ?, paused_reason = ?, final_run_id = NULL, updated_at = ?, version = version + 1 WHERE id = ?`,
		at, reason, at, active.id)
	return !ended || !active.lastRunOpen, err
}

func (s *Service) pauseOlderRestored(ctx context.Context, tx *sql.Tx, routine int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE routines SET paused_at = ?, updated_at = ? WHERE id = ?`, s.stamp(), s.stamp(), routine)
	return err
}

func (s *Service) tellRestored(ctx context.Context, tx *sql.Tx, owners map[member]bool) error {
	for m := range owners {
		if err := notifications.Add(ctx, tx, notifications.Notice{UserID: m.user, WorkspaceID: m.workspace, Kind: notifications.KindRoutineDisabled,
			Ref: notifications.Ref{Result: PauseRestore}, DedupeKey: fmt.Sprintf("restore:%d:%s", m.workspace, s.stamp())}); err != nil {
			return err
		}
	}
	return nil
}

func recordRestored(ctx context.Context, tx *sql.Tx, paused map[int64]int) error {
	workspaces := make([]int64, 0, len(paused))
	for id := range paused {
		workspaces = append(workspaces, id)
	}
	slices.Sort(workspaces)
	for _, id := range workspaces {
		if err := audit.Record(ctx, tx, audit.Event{Workspace: id, Action: audit.RoutinesPausedByRestore,
			TargetType: audit.TargetWorkspace, Target: id, Details: audit.Details{"routines": paused[id]}}); err != nil {
			return err
		}
	}
	return nil
}

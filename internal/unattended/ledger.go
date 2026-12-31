package unattended

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"taskto.ai/taskto/internal/db"
)

type State string

const (
	Claimed State = "claimed"
	Started State = "started"
	Ended   State = "ended"
)

const maxReason = 120

var ErrUsed = errors.New("this work already had its coding agent turn")

type Row struct {
	Work
	Turn       string
	Identity   string
	Submission string
	State      State
	Launches   int
	StopReason string
	CreatedAt  time.Time
}

type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

const columns = `kind, item, turn, identity, submission, user_id, workspace_id, conversation_id, cli, model, account, login, tools, files, state, launches, stop_reason, created_at, waits, after_wait, continues`

func scan(s interface{ Scan(...any) error }) (Row, error) {
	var r Row
	var at int64
	err := s.Scan(&r.Kind, &r.Item, &r.Turn, &r.Identity, &r.Submission, &r.User, &r.Workspace, &r.Conversation, &r.CLI, &r.Model, &r.Account, &r.Login, &r.Tools, &r.Files, &r.State, &r.Launches, &r.StopReason, &at, &r.Waits, &r.AfterWait, &r.Continues)
	r.CreatedAt = time.UnixMilli(at)
	return r, err
}

func found(r Row, err error) (Row, bool, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return Row{}, false, nil
	}
	return r, err == nil, err
}

func ByTurn(ctx context.Context, q Querier, turn string) (Row, bool, error) {
	return found(scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM unattended_turns WHERE turn = ?`, turn)))
}

func ByWork(ctx context.Context, q Querier, w Work) (Row, bool, error) {
	return found(scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM unattended_turns WHERE kind = ? AND item = ?`, w.Kind, w.Item)))
}

func Claim(ctx context.Context, tx *sql.Tx, w Work, identity, turn, submission string, now time.Time) (r Row, fresh bool, err error) {
	if err := endWait(ctx, tx, w, now); err != nil {
		return Row{}, false, err
	}
	r, fresh, err = insert(ctx, tx, w, identity, turn, submission, Claimed, "", now)
	if err == nil && r.Submission != submission {
		err = ErrUsed
	}
	return r, fresh, err
}

func insert(ctx context.Context, tx *sql.Tx, w Work, identity, turn, submission string, state State, reason string, now time.Time) (r Row, fresh bool, err error) {
	var ended any
	if state == Ended {
		ended = now.UnixMilli()
	}
	fresh, err = changed(tx.ExecContext(ctx, `INSERT INTO unattended_turns (`+columns+`, ended_at)
		SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, 0, ?16, ?17, ?19, ?20, ?21, ?18
		WHERE NOT EXISTS (SELECT 1 FROM unattended_turns WHERE kind = ?1 AND item = ?2 OR turn = ?3)`,
		w.Kind, w.Item, turn, identity, submission, w.User, w.Workspace, w.Conversation, w.CLI, w.Model, w.Account, w.Login, w.Tools, w.Files, string(state), short(reason), now.UnixMilli(), ended, w.Waits, w.AfterWait, w.Continues))
	if err != nil {
		return Row{}, false, err
	}
	r, ok, err := ByWork(ctx, tx, w)
	if err == nil && (!ok || r.Turn != turn) {
		err = ErrUsed
	}
	return r, fresh, err
}

func (r Row) MayHaveRun() bool { return r.Launches > 0 }

func (r Row) Unsettled() bool { return r.State == Claimed && r.Launches > 0 && r.StopReason == "" }

func Offer(ctx context.Context, sqlDB *sql.DB, turn string, launch int) (offered bool, err error) {
	err = db.Durable(ctx, sqlDB, func(ctx context.Context, conn *sql.Conn) error {
		offered, err = changed(conn.ExecContext(ctx, `UPDATE unattended_turns SET launches = ?1 WHERE turn = ?2 AND state <> 'ended' AND stop_reason = '' AND launches = ?1 - 1`, launch, turn))
		return err
	})
	return offered && err == nil, err
}

func Start(ctx context.Context, tx *sql.Tx, turn string) (bool, error) {
	return changed(tx.ExecContext(ctx, `UPDATE unattended_turns SET state = 'started' WHERE turn = ? AND state = 'claimed' AND launches > 0 AND stop_reason = ''`, turn))
}

func Stop(ctx context.Context, tx *sql.Tx, w Work, reason string) error {
	_, err := tx.ExecContext(ctx, `UPDATE unattended_turns SET stop_reason = ? WHERE kind = ? AND item = ? AND state <> 'ended' AND stop_reason = ''`, owed(reason), w.Kind, w.Item)
	return err
}

func StopUnlaunched(ctx context.Context, tx *sql.Tx, w Work, reason string) error {
	_, err := tx.ExecContext(ctx, `UPDATE unattended_turns SET stop_reason = ? WHERE kind = ? AND item = ? AND state <> 'ended' AND launches = 0 AND stop_reason = ''`, owed(reason), w.Kind, w.Item)
	return err
}

func StopItems(ctx context.Context, tx *sql.Tx, w Work, reason string) error {
	_, err := tx.ExecContext(ctx, `UPDATE unattended_turns SET stop_reason = ?1 WHERE kind = ?2 AND (item = ?3 OR item >= ?3 || ':' AND item < ?3 || ';') AND state <> 'ended' AND stop_reason = ''`, owed(reason), w.Kind, w.Item)
	return err
}

func StopTurn(ctx context.Context, tx *sql.Tx, turn, reason string) error {
	_, err := tx.ExecContext(ctx, `UPDATE unattended_turns SET stop_reason = ? WHERE turn = ? AND state <> 'ended' AND stop_reason = ''`, owed(reason), turn)
	return err
}

func Finish(ctx context.Context, tx *sql.Tx, kind Kind, turn string, o Outcome, now time.Time) (bool, error) {
	r, ok, err := ByTurn(ctx, tx, turn)
	if err != nil || !ok || r.State == Ended {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE unattended_turns SET state = 'ended', ended_at = ? WHERE turn = ?`, now.UnixMilli(), turn); err != nil {
		return false, err
	}
	return true, record(ctx, tx, kind, r, o)
}

func Refused(ctx context.Context, tx *sql.Tx, kind Kind, w Work, identity, turn, reason, status string, now time.Time) error {
	r, fresh, err := insert(ctx, tx, w, identity, turn, "", Ended, owed(reason), now)
	if err != nil || !fresh {
		return err
	}
	return record(ctx, tx, kind, r, Outcome{Known: true, Status: status})
}

func record(ctx context.Context, tx *sql.Tx, kind Kind, r Row, o Outcome) error {
	if kind == nil {
		return nil
	}
	ran := r.MayHaveRun()
	if o.Known {
		ran = o.Launched
	}
	return kind.Ended(ctx, tx, r.Work, End{Turn: r.Turn, MayHaveRun: ran, Confirmed: o.Known, Reason: r.StopReason, Status: o.Status})
}

func StopFilesOf(ctx context.Context, tx *sql.Tx, workspace, space int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE unattended_turns SET stop_reason = ?1 WHERE workspace_id = ?2 AND files = 1 AND state <> 'ended' AND stop_reason = ''
		AND user_id IN (SELECT user_id FROM space_members WHERE space_id = ?3 UNION SELECT owner_id FROM spaces WHERE id = ?3)`, ReasonSpaceLost, workspace, space)
	return err
}

func OpenIn(ctx context.Context, tx *sql.Tx, workspace int64) ([]Row, error) {
	return list(tx.QueryContext(ctx, `SELECT `+columns+` FROM unattended_turns WHERE workspace_id = ? AND state <> 'ended' AND stop_reason = ''`, workspace))
}

func MayRun(ctx context.Context, q Querier) ([]Row, error) {
	return list(q.QueryContext(ctx, `SELECT `+columns+` FROM unattended_turns WHERE state <> 'ended' AND launches > 0`))
}

func StopEarly(ctx context.Context, tx *sql.Tx, conversation int64, turn string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO unattended_early_stops (turn, conversation_id, stopped_at)
		SELECT ?, id, ? FROM conversations WHERE id = ? ON CONFLICT (turn) DO NOTHING`, turn, now.UnixMilli(), conversation)
	return err
}

func TakeEarlyStop(ctx context.Context, e Execer, turn string) (bool, error) {
	return changed(e.ExecContext(ctx, `DELETE FROM unattended_early_stops WHERE turn = ?`, turn))
}

func Restored(ctx context.Context, tx *sql.Tx) error {
	var waits bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pragma_table_info('unattended_turns') WHERE name = 'waits')`).Scan(&waits); err != nil {
		return err
	}
	if waits {
		if _, err := tx.ExecContext(ctx, `UPDATE unattended_turns SET stop_reason = ? WHERE state <> 'ended' AND stop_reason = '' AND waits = 1`, ReasonUnknown); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE unattended_turns SET launches = max(launches, 1), stop_reason = ? WHERE state <> 'ended' AND stop_reason = ''`, ReasonUnknown)
	return err
}

func Open(ctx context.Context, q Querier, limit int) ([]Row, error) {
	return list(q.QueryContext(ctx, `SELECT `+columns+` FROM unattended_turns WHERE state <> 'ended' ORDER BY tried_at, id LIMIT ?`, limit))
}

func list(rows *sql.Rows, err error) ([]Row, error) {
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Row
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func Tried(ctx context.Context, db *sql.DB, turns []string, now time.Time) error {
	if len(turns) == 0 {
		return nil
	}
	names, err := json.Marshal(turns)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE unattended_turns SET tried_at = ? WHERE state <> 'ended' AND turn IN (SELECT value FROM json_each(?))`, now.UnixMilli(), string(names))
	return err
}

func Sweep(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `DELETE FROM unattended_turns WHERE id IN (SELECT id FROM unattended_turns t WHERE state = 'ended'
		AND NOT EXISTS (SELECT 1 FROM conversations c WHERE c.id = t.conversation_id) LIMIT 500)`)
	return err
}

func changed(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func owed(reason string) string {
	if reason == "" {
		return ReasonNotAllowed
	}
	return short(reason)
}

func short(reason string) string {
	if len(reason) > maxReason {
		return reason[:maxReason]
	}
	return reason
}

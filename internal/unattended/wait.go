package unattended

import (
	"context"
	"database/sql"
	"time"
)

const waitTurn = "wait-"

func WaitTurn(kind, item string) string { return waitTurn + kind + "-" + item }

func WaitsSQL(conversation string) string {
	return `EXISTS (SELECT 1 FROM unattended_turns WHERE conversation_id = ` + conversation + ` AND waits = 1 AND state <> 'ended' AND stop_reason = '')`
}

func Wait(ctx context.Context, tx *sql.Tx, w Work, identity string, now time.Time) error {
	w.Waits, w.AfterWait, w.Continues = true, "", false
	_, _, err := insert(ctx, tx, w, identity, WaitTurn(w.Kind, w.Item), "", Claimed, "", now)
	return err
}

func WaitAgain(ctx context.Context, tx *sql.Tx, w Work, identity string, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM unattended_turns WHERE kind = ? AND item = ? AND waits = 1 AND state = 'ended'`, w.Kind, w.Item); err != nil {
		return err
	}
	return Wait(ctx, tx, w, identity, now)
}

func endWait(ctx context.Context, tx *sql.Tx, w Work, now time.Time) error {
	if w.AfterWait == "" {
		return nil
	}
	if _, known, err := ByWork(ctx, tx, w); err != nil || known {
		return err
	}
	wait, known, err := ByTurn(ctx, tx, w.AfterWait)
	switch {
	case err != nil:
		return err
	case known && wait.StopReason != "":
		return Refuse(wait.StopReason, "the wait before this turn was ended")
	case !known || !wait.Waits || wait.State == Ended || wait.Kind != w.Kind || wait.Conversation != w.Conversation || wait.Login != w.Login || wait.Account != w.Account:
		return Refuse(ReasonNotAllowed, "the wait before this turn is over")
	}
	_, err = tx.ExecContext(ctx, `UPDATE unattended_turns SET state = 'ended', ended_at = ? WHERE turn = ?`, now.UnixMilli(), wait.Turn)
	return err
}

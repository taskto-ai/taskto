package cliaccounts

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

func RoutineLimit(ctx context.Context, tx *sql.Tx, user int64, selection, model string, now time.Time) (bool, time.Time, error) {
	handle, _, _ := strings.Cut(selection, ".")
	a, ok := parseHandle(handle)
	if !ok {
		return false, time.Time{}, nil
	}
	r, err := scanRow(tx.QueryRowContext(ctx, `SELECT `+rowColumns+` FROM cli_accounts
		WHERE user_id = ? AND cli = ? AND slot = ? AND node_id IS NULL AND shared_account_id IS NULL`, user, a.cli, a.number()))
	if errors.Is(err, sql.ErrNoRows) || err == nil && r.selection() != selection {
		return false, time.Time{}, nil
	}
	if err != nil {
		return false, time.Time{}, err
	}
	limited, until := choice{row: r}.waitReset(a.cli, model, now)
	return limited, until, nil
}

package backup

import (
	"context"
	"database/sql"
	"fmt"

	"taskto.ai/taskto/internal/audit"
)

type credentialTable struct {
	name, query, clear, action string
	details                    func(provider string) audit.Details
}

var credentialTables = []credentialTable{
	{
		name:   "scim_tokens",
		query:  `SELECT workspace_id, '' FROM scim_tokens ORDER BY workspace_id`,
		clear:  `DELETE FROM scim_tokens`,
		action: audit.SCIMTokenRevoked,
		details: func(string) audit.Details {
			return nil
		},
	},
	{
		name:   "directory_connections",
		query:  `SELECT workspace_id, provider FROM directory_connections ORDER BY workspace_id`,
		clear:  `DELETE FROM directory_connections`,
		action: audit.DirectoryDisconnected,
		details: func(provider string) audit.Details {
			return audit.Details{"provider": provider}
		},
	},
}

func revokeCredentials(ctx context.Context, p string) error {
	sqlDB, err := open(p)
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, table := range credentialTables {
		if err := revokeTable(ctx, tx, table); err != nil {
			return fmt.Errorf("%s: %w", table.name, err)
		}
	}
	return tx.Commit()
}

func revokeTable(ctx context.Context, tx *sql.Tx, table credentialTable) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table.name).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	type held struct {
		workspace int64
		provider  string
	}
	rows, err := tx.QueryContext(ctx, table.query)
	if err != nil {
		return err
	}
	var all []held
	for rows.Next() {
		var h held
		if err := rows.Scan(&h.workspace, &h.provider); err != nil {
			_ = rows.Close()
			return err
		}
		all = append(all, h)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, table.clear); err != nil {
		return err
	}
	for _, h := range all {
		event := audit.Event{Workspace: h.workspace, Action: table.action, TargetType: audit.TargetWorkspace, Target: h.workspace, Details: table.details(h.provider)}
		if err := audit.Record(ctx, tx, event); err != nil {
			return err
		}
	}
	return nil
}

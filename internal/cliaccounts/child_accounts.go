package cliaccounts

import (
	"context"
	"database/sql"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

func (s *Service) ChildAccounts(ctx context.Context, tx *sql.Tx, workspace, user int64) ([]conversations.ChildAccount, error) {
	out := []conversations.ChildAccount{}
	if s.WorkerKind() != "container" {
		return out, nil
	}
	rows, err := personalRows(ctx, tx, user)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		login, ok, err := RoutineLogin(ctx, tx, workspace, user, cliProviderPrefix+string(r.ref.cli), "default", r.selection())
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, conversations.ChildAccount{
				Account: r.selection(), CLI: string(r.ref.cli), Label: r.label, Number: r.ref.number(),
				Login: login, Models: Models[r.ref.cli],
			})
		}
	}
	return out, nil
}

func (s *Service) RoutineAccounts(ctx context.Context, tx *sql.Tx, workspace, user int64) (bool, []conversations.ChildAccount, error) {
	mode, err := modeIn(ctx, tx, workspace, user)
	if err != nil || !mode.usesOwn() {
		return false, nil, err
	}
	accounts, err := s.ChildAccounts(ctx, tx, workspace, user)
	return true, accounts, err
}

func ModelsOf(cli string) []string { return Models[cliworker.CLI(cli)] }

func personalRows(ctx context.Context, tx *sql.Tx, user int64) ([]row, error) {
	found, err := tx.QueryContext(ctx, `SELECT `+rowColumns+` FROM cli_accounts WHERE user_id = ? AND cli IN (?, ?) AND slot IS NOT NULL ORDER BY cli, slot`,
		user, string(cliworker.Claude), string(cliworker.Codex))
	if err != nil {
		return nil, err
	}
	defer func() { _ = found.Close() }()
	var rows []row
	for found.Next() {
		r, err := scanRow(found)
		if err != nil {
			return nil, err
		}
		rows = append(rows, r)
	}
	return rows, found.Err()
}

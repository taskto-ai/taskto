package providers

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
)

func FundedBy(ctx context.Context, q RowQuerier, provider string) (Scope, error) {
	m := accountProviderRe.FindStringSubmatch(provider)
	if m == nil {
		return "", nil
	}
	if m[1] == "u" {
		return ScopeUser, nil
	}
	owner, ok := ownerOf(m[2])
	if !ok {
		return "", nil
	}
	var keyed bool
	err := q.QueryRowContext(ctx, `SELECT api_key IS NOT NULL AND length(api_key) > 0 FROM provider_accounts WHERE workspace_id = ? AND name = ?`, owner, m[3]).Scan(&keyed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !keyed {
		return "", nil
	}
	return ScopeWorkspace, nil
}

func ownerOf(digits string) (int64, bool) {
	owner, err := strconv.ParseInt(digits, 10, 64)
	return owner, err == nil
}

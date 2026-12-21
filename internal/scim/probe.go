package scim

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/serverkey"
)

func SealedProbe(ctx context.Context, sqlDB *sql.DB, key *serverkey.Key) (serverkey.Probe, error) {
	var workspace int64
	var sealed []byte
	err := sqlDB.QueryRowContext(ctx, `SELECT workspace_id, sealed FROM scim_tokens ORDER BY workspace_id LIMIT 1`).Scan(&workspace, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return serverkey.Probe{}, nil
	}
	if err != nil {
		return serverkey.Probe{}, err
	}
	return key.Try(sealed, sealAD(workspace)), nil
}

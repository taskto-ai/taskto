package providers

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/serverkey"
)

func SealedProbe(ctx context.Context, sqlDB *sql.DB, key *serverkey.Key) (serverkey.Probe, error) {
	var id int64
	var sealed []byte
	err := sqlDB.QueryRowContext(ctx, `SELECT id, api_key FROM provider_accounts WHERE api_key IS NOT NULL ORDER BY id LIMIT 1`).Scan(&id, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return serverkey.Probe{}, nil
	}
	if err != nil {
		return serverkey.Probe{}, err
	}
	return key.Try(sealed, keyAD(id)), nil
}

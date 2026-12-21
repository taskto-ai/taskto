package auth

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/serverkey"
)

func SSOSealedProbe(ctx context.Context, sqlDB *sql.DB, key *serverkey.Key) (serverkey.Probe, error) {
	var id, issuer, clientID string
	var sealed []byte
	err := sqlDB.QueryRowContext(ctx, `SELECT id, issuer, client_id, client_secret FROM sso_providers ORDER BY id LIMIT 1`).Scan(&id, &issuer, &clientID, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return serverkey.Probe{}, nil
	}
	if err != nil {
		return serverkey.Probe{}, err
	}
	return key.Try(sealed, ssoSealAD(id, issuer, clientID)), nil
}

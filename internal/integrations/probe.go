package integrations

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/serverkey"
)

func SealedProbe(ctx context.Context, sqlDB *sql.DB, key *serverkey.Key) (serverkey.Probe, error) {
	var ref sealRef
	var name string
	var sealed []byte
	err := sqlDB.QueryRowContext(ctx, `SELECT i.id, i.workspace_id, i.public_id, s.name, s.sealed
		FROM integration_secrets s JOIN integrations i ON i.id = s.integration_id
		ORDER BY i.id, s.name LIMIT 1`).Scan(&ref.id, &ref.workspace, &ref.publicID, &name, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return serverkey.Probe{}, nil
	}
	if err != nil {
		return serverkey.Probe{}, err
	}
	return key.Try(sealed, ref.ad(name)), nil
}

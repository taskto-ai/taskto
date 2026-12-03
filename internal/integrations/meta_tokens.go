package integrations

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
)

const secretAccessToken = "access_token"

func checkMetaDraftTokens(settings, secrets map[string]string) error {
	instagram, given := secrets[secretInstagramAccessToken]
	if !given {
		return nil
	}
	if !metaInstagramTokenApplies(settings) || instagram == secrets[secretAccessToken] {
		return invalidSecret(secretInstagramAccessToken)
	}
	return nil
}

func (s *Store) checkMetaTokens(ctx context.Context, tx *sql.Tx, workspace int64, old record, settings, secrets map[string]string) error {
	instagram, instagramGiven := secrets[secretInstagramAccessToken]
	access, accessGiven := secrets[secretAccessToken]
	if instagramGiven && (!metaInstagramTokenApplies(settings) || instagram == access) {
		return invalidSecret(secretInstagramAccessToken)
	}
	ref := old.sealRef(workspace)
	if accessGiven {
		if err := s.refuseStoredValue(ctx, tx, ref, secretInstagramAccessToken, access, secretAccessToken, !instagramGiven); err != nil {
			return err
		}
	}
	if instagramGiven && old.Settings["whatsapp_phone_number_id"] != "" {
		return s.refuseStoredValue(ctx, tx, ref, secretAccessToken, instagram, secretInstagramAccessToken, !accessGiven)
	}
	return nil
}

func (s *Store) refuseStoredValue(ctx context.Context, tx *sql.Tx, ref sealRef, stored, incoming, incomingName string, remains bool) error {
	var sealed []byte
	err := tx.QueryRowContext(ctx, `SELECT sealed FROM integration_secrets WHERE integration_id = ? AND name = ?`, ref.id, stored).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	plain, err := s.key.Open(sealed, ref.ad(stored))
	if err != nil {
		if remains {
			return apierr.New(http.StatusConflict, apierr.CodeIntegrationSecretUnreadable,
				"the stored "+stored+" can't be read: send both tokens to replace them", apierr.Params{"secret": stored})
		}
		return nil
	}
	if subtle.ConstantTimeCompare(plain, []byte(incoming)) == 1 {
		return invalidSecret(incomingName)
	}
	return nil
}

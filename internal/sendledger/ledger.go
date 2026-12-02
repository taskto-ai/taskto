package sendledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type SendState string

const (
	SendReserved SendState = "reserved"
	SendInFlight SendState = "sending"
	SendSent     SendState = "sent"
	SendUnknown  SendState = "unknown"
	SendFailed   SendState = "failed"
)

type SendReservation struct {
	ID                int64
	State             SendState
	ProviderMessageID string
}

type SendLedger struct {
	db *sql.DB
}

func NewSendLedger(db *sql.DB) *SendLedger { return &SendLedger{db: db} }

func (l *SendLedger) Reserve(ctx context.Context, integrationID, appID, recordID, effectID int64) (SendReservation, error) {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return SendReservation{}, err
	}
	defer func() { _ = tx.Rollback() }()
	out, err := l.ReserveTx(ctx, tx, integrationID, appID, recordID, effectID)
	if err != nil {
		return SendReservation{}, err
	}
	if err := tx.Commit(); err != nil {
		return SendReservation{}, err
	}
	return out, nil
}

func (l *SendLedger) ReserveTx(ctx context.Context, tx *sql.Tx, integrationID, appID, recordID, effectID int64) (SendReservation, error) {
	var reservationID int64
	err := tx.QueryRowContext(ctx, `INSERT INTO integration_sends (integration_id, app_id, record_id, effect_id, state)
		SELECT i.id, e.app_id, e.record_id, e.id, 'sending' FROM app_effects e
		JOIN apps a ON a.id = e.app_id JOIN spaces s ON s.id = a.space_id
		JOIN integrations i ON i.id = ? AND i.workspace_id = s.workspace_id
		WHERE e.id = ? AND e.app_id = ? AND e.record_id = ?
		ON CONFLICT (effect_id) DO NOTHING RETURNING id`, integrationID, effectID, appID, recordID).Scan(&reservationID)
	if err == nil {
		return SendReservation{ID: reservationID, State: SendReserved}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return SendReservation{}, err
	}
	out, err := l.LookupTx(ctx, tx, integrationID, appID, recordID, effectID)
	if errors.Is(err, sql.ErrNoRows) {
		return SendReservation{}, fmt.Errorf("send effect not found")
	}
	return out, err
}

func (l *SendLedger) LookupTx(ctx context.Context, tx *sql.Tx, integrationID, appID, recordID, effectID int64) (SendReservation, error) {
	var out SendReservation
	var storedIntegration sql.NullInt64
	var storedApp, storedRecord int64
	err := tx.QueryRowContext(ctx, `SELECT state, coalesce(provider_message_id, ''), integration_id, app_id, record_id
		FROM integration_sends WHERE effect_id = ?`, effectID).Scan(&out.State, &out.ProviderMessageID, &storedIntegration, &storedApp, &storedRecord)
	if err != nil {
		return SendReservation{}, err
	}
	if !storedIntegration.Valid || storedIntegration.Int64 != integrationID || storedApp != appID || storedRecord != recordID {
		return SendReservation{}, fmt.Errorf("send effect identity mismatch")
	}
	return out, nil
}

func (l *SendLedger) Release(ctx context.Context, reservationID int64) error {
	res, err := l.db.ExecContext(ctx, `DELETE FROM integration_sends WHERE id = ? AND state = 'sending'`, reservationID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("send is not in flight")
	}
	return nil
}

func (l *SendLedger) Finish(ctx context.Context, reservationID int64, state SendState, providerMessageID string) error {
	if state != SendSent && state != SendUnknown && state != SendFailed {
		return fmt.Errorf("invalid send outcome")
	}
	if state != SendSent && providerMessageID != "" {
		return fmt.Errorf("unexpected provider message ID")
	}
	res, err := l.db.ExecContext(ctx, `UPDATE integration_sends SET state = ?, provider_message_id = nullif(?, ''),
		ended_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ? AND state = 'sending'`, state, providerMessageID, reservationID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("send is not in flight")
	}
	return nil
}

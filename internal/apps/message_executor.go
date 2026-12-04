package apps

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/msgsend"
	"taskto.ai/taskto/internal/sendledger"
)

func (s *Service) executeMessage(ctx context.Context, e effectRow, sender msgsend.Sender) (msgsend.Sent, error) {
	if e.payload.Message == nil {
		return msgsend.Sent{}, refuse(apierr.CodeIntegrationUnavailable)
	}
	ledger := sendledger.NewSendLedger(s.db)
	pin := e.payload.Message
	var req msgsend.Request
	var reservation sendledger.SendReservation
	err := s.write(ctx, func(tx *sql.Tx) error {
		existing, err := ledger.LookupTx(ctx, tx, pin.IntegrationID, e.appID, e.recordID, e.id)
		newAttempt := errors.Is(err, sql.ErrNoRows)
		if err != nil && !newAttempt {
			return err
		}
		if !newAttempt {
			reservation = existing
			return nil
		}
		req, _, err = s.messageSnapshotOn(ctx, s.access.On(tx), e, pin.Grant, true)
		if err != nil {
			return err
		}
		if sender == nil {
			return refuse(apierr.CodeIntegrationUnavailable)
		}
		reservation, err = ledger.ReserveTx(ctx, tx, req.IntegrationID, req.AppID, req.RecordID, req.EffectID)
		return err
	})
	if err != nil {
		return msgsend.Sent{}, err
	}
	switch reservation.State {
	case sendledger.SendSent:
		return msgsend.Sent{ProviderID: reservation.ProviderMessageID}, nil
	case sendledger.SendFailed:
		return msgsend.Sent{}, refuse(apierr.CodeIntegrationMessageRefused)
	case sendledger.SendInFlight, sendledger.SendUnknown:
		return msgsend.Sent{}, refuse(apierr.CodeIntegrationOutcomeUnknown)
	case sendledger.SendReserved:
	default:
		return msgsend.Sent{}, refuse(apierr.CodeIntegrationOutcomeUnknown)
	}
	req, err = s.messageSnapshot(ctx, e, pin.Grant)
	if err != nil {
		if releaseErr := releaseReservation(context.WithoutCancel(ctx), ledger, reservation.ID); releaseErr != nil {
			return msgsend.Sent{}, releaseErr
		}
		return msgsend.Sent{}, err
	}
	sent, sendErr := sender.SendMessage(ctx, req)
	var failure *msgsend.Error
	errors.As(sendErr, &failure)
	if failure != nil && failure.Unsent {
		if releaseErr := releaseReservation(context.WithoutCancel(ctx), ledger, reservation.ID); releaseErr != nil {
			return msgsend.Sent{}, releaseErr
		}
		return msgsend.Sent{}, &effectError{code: failure.Code, params: failure.Params}
	}
	state := sendledger.SendSent
	if sendErr != nil {
		state = sendledger.SendUnknown
		if failure != nil && failure.Definite {
			state = sendledger.SendFailed
		}
	}
	providerID := sent.ProviderID
	if state != sendledger.SendSent {
		providerID = ""
	}
	if err := ledger.Finish(context.WithoutCancel(ctx), reservation.ID, state, providerID); err != nil {
		return msgsend.Sent{}, err
	}
	if sendErr != nil {
		if state == sendledger.SendUnknown {
			return msgsend.Sent{}, refuse(apierr.CodeIntegrationOutcomeUnknown)
		}
		if failure != nil {
			return msgsend.Sent{}, &effectError{code: failure.Code, params: failure.Params}
		}
		return msgsend.Sent{}, refuse(apierr.CodeIntegrationMessageRefused)
	}
	return sent, nil
}

const (
	releaseAttempts = 3
	releaseBackoff  = 100 * time.Millisecond
)

func releaseReservation(ctx context.Context, ledger *sendledger.SendLedger, reservationID int64) error {
	var err error
	for attempt := 0; attempt < releaseAttempts; attempt++ {
		if attempt > 0 {
			time.Sleep(releaseBackoff)
		}
		if err = ledger.Release(ctx, reservationID); err == nil {
			return nil
		}
	}
	return err
}

type messageCompletionError struct{ error }

func (e *messageCompletionError) Unwrap() error { return e.error }

func (s *Service) sendMessage(ctx context.Context, e effectRow) (map[string]any, error) {
	if e.agent {
		if err := s.recordedMessageOutcome(ctx, e); err != nil {
			return nil, err
		}
	} else if _, err := s.executeMessage(ctx, e, s.platform.Messages); err != nil {
		return nil, err
	}
	if err := s.completeMessage(ctx, e); err != nil {
		return nil, &messageCompletionError{err}
	}
	return map[string]any{"space_id": e.payload.SpaceID}, nil
}

func (s *Service) recordedMessageOutcome(ctx context.Context, e effectRow) error {
	if e.payload.Message == nil {
		return refuse(apierr.CodeAppActionNeedsPerson)
	}
	var state sendledger.SendState
	err := s.db.QueryRowContext(ctx, `SELECT state FROM integration_sends WHERE effect_id = ? AND integration_id = ? AND app_id = ? AND record_id = ?`,
		e.id, e.payload.Message.IntegrationID, e.appID, e.recordID).Scan(&state)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return refuse(apierr.CodeAppActionNeedsPerson)
	case err != nil:
		return err
	}
	switch state {
	case sendledger.SendSent:
		return nil
	case sendledger.SendFailed:
		return refuse(apierr.CodeIntegrationMessageRefused)
	case sendledger.SendInFlight, sendledger.SendUnknown:
		return refuse(apierr.CodeIntegrationOutcomeUnknown)
	}
	return refuse(apierr.CodeAppActionNeedsPerson)
}

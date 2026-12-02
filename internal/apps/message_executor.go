package apps

import (
	"context"
	"database/sql"
	"errors"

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
		req, err = s.messageSnapshotOn(ctx, s.access.On(tx), e, pin.Grant, true)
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
		if releaseErr := ledger.Release(context.WithoutCancel(ctx), reservation.ID); releaseErr != nil {
			return msgsend.Sent{}, releaseErr
		}
		if off, disabledErr := s.access.Disabled(ctx, e.userID); disabledErr == nil && off {
			return msgsend.Sent{}, errHeld
		}
		return msgsend.Sent{}, err
	}
	sent, sendErr := sender.SendMessage(ctx, req)
	state := sendledger.SendSent
	if sendErr != nil {
		state = sendledger.SendUnknown
		var failure *msgsend.Error
		if errors.As(sendErr, &failure) && failure.Definite {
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
		var failure *msgsend.Error
		if errors.As(sendErr, &failure) {
			return msgsend.Sent{}, &effectError{code: failure.Code, params: failure.Params}
		}
		return msgsend.Sent{}, refuse(apierr.CodeIntegrationMessageRefused)
	}
	return sent, nil
}

type messageCompletionError struct{ error }

func (e *messageCompletionError) Unwrap() error { return e.error }

func (s *Service) sendMessage(ctx context.Context, e effectRow) (map[string]any, error) {
	if _, err := s.executeMessage(ctx, e, s.platform.Messages); err != nil {
		return nil, err
	}
	if err := s.completeMessage(ctx, e); err != nil {
		return nil, &messageCompletionError{err}
	}
	return map[string]any{"space_id": e.payload.SpaceID}, nil
}

package apps

import (
	"context"
	"errors"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/msgsend"
	"taskto.ai/taskto/internal/sendledger"
)

// executeMessage is the inactive outbox boundary. Activation must provide a sender and
// define an idempotent, authorized sent-at write before wiring this into the worker.
func (s *Service) executeMessage(ctx context.Context, e effectRow, sender msgsend.Sender) (msgsend.Sent, error) {
	if sender == nil || e.payload.Message == nil {
		return msgsend.Sent{}, refuse(apierr.CodeIntegrationUnavailable)
	}
	req, err := s.messageSnapshot(ctx, e, e.payload.Message.Grant)
	if err != nil {
		return msgsend.Sent{}, err
	}
	ledger := sendledger.NewSendLedger(s.db)
	reservation, err := ledger.Reserve(ctx, req.IntegrationID, req.AppID, req.RecordID, req.EffectID)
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
	sent, sendErr := sender.SendMessage(ctx, req)
	state := sendledger.SendSent
	if sendErr != nil {
		state = sendledger.SendUnknown
		var failure *msgsend.Error
		if errors.As(sendErr, &failure) && failure.Definite {
			state = sendledger.SendFailed
		}
	}
	// A cancelled request must not prevent recording a known outcome.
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

// Package msgsend defines the boundary between app reply effects and send providers.
package msgsend

import (
	"context"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

// Sender must use EffectID to prevent an uncertain delivery from being repeated,
// including when an outbox entry is manually retried.
type Sender interface {
	SendMessage(context.Context, Request) (Sent, error)
}

type Request struct {
	WorkspaceID, IntegrationID, SpaceID, AppID, RecordID, EffectID int64
	Slot, Channel, To, Text                                        string
}

type Sent struct{ ProviderID string }

type Error struct {
	Code      apierr.Code
	Params    apierr.Params
	Transient bool
	Wait      time.Duration
}

func (e *Error) Error() string { return string(e.Code) }

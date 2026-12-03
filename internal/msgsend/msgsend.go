package msgsend

import (
	"context"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

type Sender interface {
	SendMessage(context.Context, Request) (Sent, error)
}

type Request struct {
	WorkspaceID, IntegrationID, SpaceID, AppID, RecordID, EffectID int64
	Slot, Channel, To, Text                                        string
	ApprovedChannels                                               []string
}

type Sent struct{ ProviderID string }

type Error struct {
	Code      apierr.Code
	Params    apierr.Params
	Definite  bool
	Unsent    bool
	Transient bool
	Wait      time.Duration
}

func (e *Error) Error() string { return string(e.Code) }

package main

import (
	"context"
	"errors"
	"fmt"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/nodes"
)

type wakeSender struct{ conversations *conversations.Service }

func (w wakeSender) SendForOwner(ctx context.Context, owner, workspace, conversation int64, content, requestID string, guard func(context.Context) error) error {
	err := w.conversations.SendForOwner(ctx, owner, workspace, conversation, content, requestID, guard)
	var refused *conversations.SendFailure
	if errors.As(err, &refused) {
		return fmt.Errorf("%w: %s", nodes.ErrWakeRefused, refused.Code)
	}
	return err
}

package main

import (
	"context"
	"errors"
	"fmt"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/nodes"
)

type wakeSender struct{ conversations *conversations.Service }

func (w wakeSender) SendForOwner(ctx context.Context, owner, workspace, conversation int64, content, requestID string, guard func(context.Context, nodes.WakeTarget) error) error {
	return w.send(ctx, owner, workspace, conversation, content, requestID, guard, w.conversations.SendForOwner)
}

func (w wakeSender) SendPlainForOwner(ctx context.Context, owner, workspace, conversation int64, content, requestID string, guard func(context.Context, nodes.WakeTarget) error) error {
	return w.send(ctx, owner, workspace, conversation, content, requestID, guard, w.conversations.SendPlainForOwner)
}

type sendFunc func(ctx context.Context, owner, workspace, conversation int64, content, requestID string, guard func(context.Context, conversations.SendTarget) error) error

func (w wakeSender) send(ctx context.Context, owner, workspace, conversation int64, content, requestID string, guard func(context.Context, nodes.WakeTarget) error, send sendFunc) error {
	var asked func(context.Context, conversations.SendTarget) error
	if guard != nil {
		asked = func(ctx context.Context, target conversations.SendTarget) error {
			return guard(ctx, nodes.WakeTarget{Provider: target.Provider, Account: target.Account})
		}
	}
	err := send(ctx, owner, workspace, conversation, content, requestID, asked)
	var refused *conversations.SendFailure
	if errors.As(err, &refused) {
		return fmt.Errorf("%w: %s", nodes.ErrWakeRefused, refused.Code)
	}
	return err
}

func (w wakeSender) OfflineMessage(ctx context.Context, owner, workspace, conversation, entry int64) (string, error) {
	text, err := w.conversations.OfflineMessage(ctx, owner, workspace, conversation, entry)
	switch {
	case errors.Is(err, conversations.ErrNotFound):
		return "", nodes.ErrWaitNotFound
	case errors.Is(err, conversations.ErrNotOfflineFailure):
		return "", nodes.ErrWaitInvalid
	}
	return text, err
}

package conversations

import (
	"errors"
	"fmt"
	"net/http"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
)

var errBrokenHistory = fmt.Errorf("%w: its entries can't be read", ErrNoTranscript)

var errSlowHistory = fmt.Errorf("%w: reading it takes too long", ErrNoTranscript)

type UnreadableHistory struct {
	Conversation int64
	cause        error
}

func (e *UnreadableHistory) Error() string {
	return fmt.Sprintf("conversation %d: %v", e.Conversation, e.cause)
}

func (e *UnreadableHistory) Unwrap() error { return e.cause }

func (e *UnreadableHistory) certain() bool {
	return errors.Is(e.cause, errBrokenHistory) || gone(e.cause)
}

func historyReadError(id int64, err error) error {
	wrapped := fmt.Errorf("%w: %w", ErrNoTranscript, err)
	var status *agentrt.StatusError
	if !errors.As(err, &status) {
		return wrapped
	}
	switch status.Code {
	case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return wrapped
	}
	return &UnreadableHistory{id, wrapped}
}

func unreadableRefusal(err error) *apierr.Error {
	var broken *UnreadableHistory
	if !errors.As(err, &broken) || gone(err) {
		return nil
	}
	return apierr.New(http.StatusConflict, apierr.CodeConversationUnreadable, "the history of this conversation, or of one its text came from, can't be read")
}

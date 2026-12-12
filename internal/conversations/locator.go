package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
)

type ReplyLocator struct {
	Status string `json:"status"`
	Entry  *int64 `json:"entry,omitempty"`
	Index  *int   `json:"index,omitempty"`
}

func (s *Service) submissionReply(ctx context.Context, c Conversation, submission int64) (ReplyLocator, error) {
	if s.agent == nil {
		return ReplyLocator{}, ErrNoTranscript
	}
	rt, err := s.exportRuntime(ctx)
	if err != nil {
		return ReplyLocator{}, err
	}
	callCtx, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	state, err := rt.SubmissionStatus(callCtx, submission)
	if err != nil {
		var status *agentrt.StatusError
		if errors.As(err, &status) && status.Code == http.StatusNotFound {
			return ReplyLocator{}, errNotFound
		}
		return ReplyLocator{}, fmt.Errorf("%w: %w", ErrNoTranscript, err)
	}
	if err := s.stillSame(ctx, c); err != nil {
		return ReplyLocator{}, err
	}
	if state.ConversationID != c.agentID {
		return ReplyLocator{}, errNotFound
	}
	switch state.Status {
	case "queued", "placed":
		return ReplyLocator{Status: "pending"}, nil
	case "unanswered":
		return ReplyLocator{Status: "no_reply"}, nil
	case "done":
	default:
		return ReplyLocator{}, fmt.Errorf("%w: invalid submission status", ErrNoTranscript)
	}
	if state.Answer <= 0 || state.Answer == math.MaxInt64 {
		return ReplyLocator{}, fmt.Errorf("%w: missing answer", ErrNoTranscript)
	}
	raw, err := rt.Entries(callCtx, c.agentID, state.Answer+1, 1)
	if err != nil {
		return ReplyLocator{}, fmt.Errorf("%w: %w", ErrNoTranscript, err)
	}
	if err := s.stillSame(ctx, c); err != nil {
		return ReplyLocator{}, err
	}
	var page replyPage
	if err := json.Unmarshal(raw, &page); err != nil {
		return ReplyLocator{}, fmt.Errorf("%w: %w", ErrNoTranscript, err)
	}
	if len(page.Entries) != 1 || page.Entries[0].ID != state.Answer {
		return ReplyLocator{}, fmt.Errorf("%w: missing answer entry", ErrNoTranscript)
	}
	for i := len(page.Entries[0].Model) - 1; i >= 0; i-- {
		m := page.Entries[0].Model[i]
		if m.Role == "assistant" {
			if strings.TrimSpace(textOf(m.Content)) != "" {
				return ReplyLocator{Status: "ready", Entry: &state.Answer, Index: &i}, nil
			}
			break
		}
	}
	return ReplyLocator{Status: "no_reply"}, nil
}

func (s *Service) handleSubmissionReply(w http.ResponseWriter, r *http.Request) {
	c, ok := s.conversationInPath(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("submission"), 10, 64)
	if err != nil || id <= 0 {
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
		return
	}
	reply, err := s.submissionReply(r.Context(), c, id)
	if errors.Is(err, errNotFound) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
		return
	}
	if err != nil {
		conversationError(w, r, c, err)
		return
	}
	writeJSON(w, http.StatusOK, reply)
}

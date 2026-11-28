package conversations

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/agentrt"
)

func continuedBy(state agentrt.ModelState, model agentrt.ModelRef, afterEntry int64) (int64, bool) {
	c := state.Continued
	if c == nil || c.AfterEntry != afterEntry || c.SubmissionID == 0 || state.ModelRef != model {
		return 0, false
	}
	return c.SubmissionID, true
}

func (s *Service) continuedNow(ctx context.Context, rt Runtime, p Principal, model agentrt.ModelRef, afterEntry int64) (int64, bool) {
	ctx, cancel := context.WithTimeout(ctx, s.putBackLimit)
	defer cancel()
	state, err := rt.Model(ctx, p.AgentConversation)
	if err != nil {
		return 0, false
	}
	return continuedBy(state, model, afterEntry)
}

func (s *Service) reconcileContinue(ctx context.Context, rt Runtime, p Principal, model agentrt.ModelRef, afterEntry int64) (int64, agentrt.ModelRef, bool) {
	if sub, ok := s.continuedNow(context.WithoutCancel(ctx), rt, p, model, afterEntry); ok {
		return sub, model, true
	}
	go s.watchLateContinue(rt, p, model, afterEntry)
	return 0, agentrt.ModelRef{}, false
}

func (s *Service) watchLateContinue(rt Runtime, p Principal, model agentrt.ModelRef, afterEntry int64) {
	ticker := time.NewTicker(s.reconcileEvery)
	defer ticker.Stop()
	end := time.NewTimer(s.reconcileFor)
	defer end.Stop()
	for {
		select {
		case <-s.closing.Done():
			return
		case <-end.C:
			return
		case <-ticker.C:
		}
		if sub, ok := s.continuedNow(s.closing, rt, p, model, afterEntry); ok {
			slog.Info("conversations: a continue was admitted after its request was answered as failed", "conversation", p.Conversation)
			if err := s.touch(s.closing, p.Conversation, p.AgentConversation); err != nil && s.closing.Err() == nil {
				slog.Warn("conversations: marking a conversation updated", "conversation", p.Conversation, "err", err)
			}
			s.markWhenSettled(rt, p, model.Provider, sub)
			return
		}
	}
}

func hasNoModel(err error) bool {
	var se *agentrt.StatusError
	return errors.As(err, &se) && se.Code == http.StatusConflict && se.Reason == "no_model"
}

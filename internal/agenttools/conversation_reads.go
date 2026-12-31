package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"unicode/utf8"

	"taskto.ai/taskto/internal/conversations"
)

func (s *Service) listConversations(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	return s.listConversationsIn(ctx, c, args, false)
}

func (s *Service) listSharedConversations(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	return s.listConversationsIn(ctx, c, args, true)
}

func (s *Service) listConversationsIn(ctx context.Context, c *call, args json.RawMessage, shared bool) (any, error) {
	var a struct {
		Limit json.RawMessage `json:"limit"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	limit, err := searchLimit(a.Limit)
	if err != nil {
		return nil, err
	}
	svc := s.conversations.Load()
	if svc == nil {
		return nil, errInvalid("conversations are unavailable")
	}
	get := svc.RecentForToken
	if shared {
		get = svc.RecentShared
	}
	recent, err := get(ctx, c.Workspace, c.User, limit)
	if err != nil {
		return nil, err
	}
	hits := make([]conversationHit, 0, len(recent))
	for _, conv := range recent {
		hits = append(hits, conversationHit{ConversationID: conv.ID, Title: conv.Title, UpdatedAt: conv.UpdatedAt})
	}
	return map[string]any{"conversations": hits}, nil
}

func (s *Service) readConversation(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	return s.readConversationIn(ctx, c, args, false)
}

func (s *Service) readSharedConversation(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	return s.readConversationIn(ctx, c, args, true)
}

func (s *Service) readConversationIn(ctx context.Context, c *call, args json.RawMessage, shared bool) (any, error) {
	var a struct {
		ID     int64 `json:"conversation_id"`
		Offset int   `json:"offset"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.ID <= 0 || a.Offset < 0 {
		return nil, errInvalid("a positive conversation_id and a nonnegative offset are required")
	}
	svc := s.conversations.Load()
	if svc == nil {
		return nil, errInvalid("conversations are unavailable")
	}
	get := svc.OwnTranscript
	if shared {
		get = svc.SharedTranscript
	}
	text, err := get(ctx, c.Workspace, c.User, a.ID)
	switch {
	case errors.Is(err, conversations.ErrGone):
		return nil, errNotFound
	case errors.Is(err, conversations.ErrNoTranscript), errors.Is(err, conversations.ErrRuntimeDown):
		return nil, &Refusal{Status: http.StatusServiceUnavailable, Message: "the conversation's history is unavailable"}
	case err != nil:
		return nil, err
	}
	if a.Offset > len(text) || (a.Offset < len(text) && !utf8.RuneStart(text[a.Offset])) {
		return nil, errInvalid("use 0 or the next_offset from an earlier read")
	}
	_, reply, err := fitting(min(readChunk, len(text)-a.Offset), func(n int) any {
		part, more := cut(text[a.Offset:], n)
		result := map[string]any{"conversation_id": a.ID, "content": part, "offset": a.Offset}
		if more {
			result["next_offset"] = a.Offset + len(part)
		}
		return result
	})
	return reply, err
}

package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

var ErrNotFound = errNotFound

var ErrNoReply = errors.New("that message is not an agent reply with text")

func (s *Service) ReplyText(ctx context.Context, workspace, user, conversation, entry int64, index int) (string, error) {
	c, err := s.reach(ctx, workspace, user, conversation)
	if err != nil {
		return "", err
	}
	if s.agent == nil {
		return "", fmt.Errorf("%w: the agent runtime is off", ErrNoTranscript)
	}
	rt, err := s.exportRuntime(ctx)
	if err != nil {
		return "", err
	}
	callCtx, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	raw, err := rt.Entries(callCtx, c.agentID, entry+1, 1)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: %w", ErrNoTranscript, err)
	}
	if err := s.stillSame(ctx, c); err != nil {
		return "", err
	}
	var hold int64
	if c.Role != RoleOwner {
		if hold, err = readerHold(ctx, s.db, c.ID); err != nil {
			return "", err
		}
	}
	if hold > 0 && entry >= hold {
		return "", ErrNotFound
	}
	var page replyPage
	if err := json.Unmarshal(raw, &page); err != nil {
		return "", fmt.Errorf("%w: %w", ErrNoTranscript, err)
	}
	for _, e := range page.Entries {
		if e.ID != entry || index >= len(e.Model) || e.Model[index].Role != "assistant" {
			continue
		}
		if text := textOf(e.Model[index].Content); strings.TrimSpace(text) != "" {
			return text, nil
		}
	}
	return "", ErrNoReply
}

type replyPage struct {
	Entries []struct {
		ID    int64 `json:"id"`
		Model []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"model"`
	} `json:"entries"`
}

func textOf(content json.RawMessage) string {
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

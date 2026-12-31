package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
)

var errPublicSource = apierr.New(http.StatusNotFound, apierr.CodeConversationNotFound, "conversation not found")

func (s *Service) PublicSource(ctx context.Context, workspace, owner, id int64) (Principal, error) {
	c, err := s.reach(ctx, workspace, owner, id)
	if errors.Is(err, errNotFound) || err == nil && c.Role != RoleOwner {
		return Principal{}, errPublicSource
	}
	return Principal{Conversation: id, Workspace: workspace, User: owner, AgentConversation: c.agentID}, err
}

func (p Principal) source() Conversation {
	return Conversation{ID: p.Conversation, WorkspaceID: p.Workspace, Owner: Person{ID: p.User}, viewer: p.User, agentID: p.AgentConversation}
}

func (p Principal) CheckSource(ctx context.Context, tx *sql.Tx) error {
	err := stillReaches(ctx, tx, p.source(), p.User)
	if errors.Is(err, errNotFound) {
		return errPublicSource
	}
	return err
}

func (p Principal) CheckPublishable(ctx context.Context, tx *sql.Tx) error {
	held, err := holdsOwnerOnly(ctx, tx, p.Conversation)
	if err != nil {
		return err
	}
	if held {
		return apierr.New(http.StatusConflict, apierr.CodeConversationPrivateAttachments, errCopyPrivate.Error())
	}
	return nil
}

func (s *Service) PublicText(ctx context.Context, p Principal) ([]agentrt.Message, error) {
	unavailable := apierr.New(http.StatusServiceUnavailable, apierr.CodeAgentNotReady, "conversation unavailable")
	refuse := func(err error) ([]agentrt.Message, error) {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "conversations: a conversation's text can't be read for now", "conversation", p.Conversation, "err", err)
		}
		return nil, unavailable
	}
	if s.agent == nil {
		return refuse(ErrRuntimeOff)
	}
	rt, err := s.exportRuntime(ctx)
	if err != nil {
		return refuse(err)
	}
	held, err := s.heldUnderGate(ctx, rt, p.source())
	if err == nil && held {
		err = errCopyPrivate
	}
	var history []agentrt.Message
	if err == nil {
		history, err = s.textHistory(ctx, rt, p.source(), func(raw json.RawMessage) (agentrt.Message, error) {
			return publicMessage(raw, p.User)
		})
	}
	switch {
	case errors.Is(err, errNotFound):
		return nil, errPublicSource
	case errors.Is(err, errCopyPrivate):
		return nil, apierr.New(http.StatusConflict, apierr.CodeConversationPrivateAttachments, err.Error())
	case errors.Is(err, errClassifyBusy):
		return nil, apierr.New(http.StatusConflict, apierr.CodeConversationBusy, "the conversation is in use: try again in a moment")
	case errors.Is(err, errCopyLarge):
		return nil, apierr.New(http.StatusRequestEntityTooLarge, apierr.CodeConversationPreviewLarge, err.Error())
	case gone(err):
		return nil, apierr.New(http.StatusGone, apierr.CodeConversationLost, "the agent runtime no longer has this conversation's content")
	case unreadableRefusal(err) != nil:
		slog.ErrorContext(ctx, "conversations: a conversation's history can't be read", "conversation", p.Conversation, "err", err)
		return nil, unreadableRefusal(err)
	case err != nil:
		return refuse(err)
	}
	include := false
	messages := history[:0]
	for _, m := range history {
		if m.Role != "assistant" {
			include = m.Role == "user"
		}
		if include {
			messages = append(messages, m)
		}
	}
	if len(messages) == 0 {
		return nil, apierr.New(http.StatusConflict, apierr.CodeConversationPreviewEmpty, "no publishable messages")
	}
	return messages, nil
}

func publicMessage(raw json.RawMessage, owner int64) (agentrt.Message, error) {
	var entry struct {
		Kind  string          `json:"kind"`
		Data  json.RawMessage `json:"data"`
		Model []struct {
			Role     string          `json:"role"`
			ToolName string          `json:"toolName"`
			IsError  bool            `json:"isError"`
			Content  json.RawMessage `json:"content"`
			Stop     string          `json:"stopReason"`
		} `json:"model"`
	}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return agentrt.Message{}, err
	}
	for _, m := range entry.Model {
		if privateToolResult(m.Role, m.ToolName, m.IsError) {
			return agentrt.Message{}, errCopyPrivate
		}
	}
	boundary := agentrt.Message{Role: "excluded"}
	switch entry.Kind {
	case "taskto.input":
		var data struct {
			V        int               `json:"v"`
			Author   int64             `json:"author"`
			Text     json.RawMessage   `json:"text"`
			Attached []json.RawMessage `json:"attached"`
			Files    []json.RawMessage `json:"files"`
			Private  bool              `json:"private"`
		}
		if err := json.Unmarshal(entry.Data, &data); err != nil {
			return agentrt.Message{}, err
		}
		if len(data.Attached) > 0 || len(data.Files) > 0 || data.Private {
			return agentrt.Message{}, errCopyPrivate
		}
		if data.V != 1 || data.Author != owner || len(entry.Model) != 1 || entry.Model[0].Role != "user" {
			return boundary, nil
		}
		var text string
		if data.Text != nil {
			if err := json.Unmarshal(data.Text, &text); err != nil {
				return agentrt.Message{}, err
			}
		} else if json.Unmarshal(entry.Model[0].Content, &text) != nil {
			var parts []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if err := json.Unmarshal(entry.Model[0].Content, &parts); err != nil {
				return agentrt.Message{}, err
			}
			if len(parts) != 1 || parts[0].Type != "text" {
				return boundary, nil
			}
			text = parts[0].Text
		}
		if strings.TrimSpace(text) == "" || strings.HasPrefix(strings.TrimSpace(text), "//") {
			return boundary, nil
		}
		return agentrt.Message{Role: "user", Text: text}, nil
	case "pi.assistant":
		if len(entry.Model) == 1 {
			m := entry.Model[0]
			if m.Role == "assistant" && m.Stop == "stop" {
				var parts []struct {
					Type string `json:"type"`
				}
				if err := json.Unmarshal(m.Content, &parts); err != nil {
					return agentrt.Message{}, err
				}
				for _, part := range parts {
					if part.Type != "text" && part.Type != "thinking" {
						return agentrt.Message{}, nil
					}
				}
				return agentrt.Message{Role: "assistant", Text: textOf(m.Content)}, nil
			}
		}
	case "pi.user", "taskto.copy":
		return boundary, nil
	default:
		for _, m := range entry.Model {
			if m.Role == "user" {
				return boundary, nil
			}
		}
	}
	return agentrt.Message{}, nil
}

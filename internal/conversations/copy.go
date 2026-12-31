package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/chatprefs"
)

const (
	maxCopyBytes    = 1 << 20
	maxCopyMessages = 4096
)

var (
	errCopyLarge   = errors.New("conversation text exceeds the copy limit")
	errCopyPrivate = errors.New("conversation has private attachments")
)

func copyMessage(raw json.RawMessage) (agentrt.Message, error) {
	var entry struct {
		Kind  string          `json:"kind"`
		Data  json.RawMessage `json:"data"`
		Model []struct {
			Role       string          `json:"role"`
			ToolName   string          `json:"toolName"`
			IsError    bool            `json:"isError"`
			Content    json.RawMessage `json:"content"`
			StopReason string          `json:"stopReason"`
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
	var input struct {
		V        int               `json:"v"`
		Author   int64             `json:"author"`
		Text     *string           `json:"text"`
		Attached []json.RawMessage `json:"attached"`
		Files    []json.RawMessage `json:"files"`
		Cited    bool              `json:"cited"`
		Private  bool              `json:"private"`
	}
	if entry.Kind == "taskto.input" {
		if err := json.Unmarshal(entry.Data, &input); err != nil {
			return agentrt.Message{}, err
		}
		if len(input.Attached) != 0 || len(input.Files) != 0 || input.Cited || input.Private {
			return agentrt.Message{}, errCopyPrivate
		}
	}
	if len(entry.Model) != 1 {
		return agentrt.Message{}, nil
	}
	m := entry.Model[0]
	var text string
	switch {
	case m.Role == "user" && (entry.Kind == "taskto.copy" || entry.Kind == "taskto.input" && input.V == 1 && input.Author > 0):
		if input.Text != nil {
			text = *input.Text
		} else if json.Unmarshal(m.Content, &text) != nil {
			text = textOf(m.Content)
		}
	case m.Role == "assistant" && (entry.Kind == "pi.assistant" || entry.Kind == "taskto.copy") && (m.StopReason == "stop" || m.StopReason == "length"):
		text = textOf(m.Content)
	default:
		return agentrt.Message{}, nil
	}
	return agentrt.Message{Role: m.Role, Text: text}, nil
}

func (s *Service) textHistory(ctx context.Context, rt Runtime, c Conversation, extract func(json.RawMessage) (agentrt.Message, error)) ([]agentrt.Message, error) {
	ctx, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	var messages []agentrt.Message
	var before int64
	budget := maxCopyBytes
	for {
		entries, more, err := s.exportPageOf(ctx, rt, c, before)
		if err != nil {
			return nil, err
		}
		if err := s.stillSame(ctx, c); err != nil {
			return nil, err
		}
		for _, raw := range slices.Backward(entries) {
			id, err := entryID(raw)
			if err != nil || id <= 0 || before != 0 && id >= before {
				return nil, &UnreadableHistory{c.ID, errBrokenHistory}
			}
			before = id
			m, err := extract(raw)
			if err != nil {
				return nil, err
			}
			if m.Role != "excluded" && strings.TrimSpace(m.Text) == "" {
				continue
			}
			budget -= len(m.Text)
			if budget < 0 || len(messages) >= maxCopyMessages {
				return nil, errCopyLarge
			}
			messages = append(messages, m)
		}
		if !more {
			slices.Reverse(messages)
			return messages, nil
		}
		if len(entries) == 0 {
			return nil, &UnreadableHistory{c.ID, errBrokenHistory}
		}
	}
}

func (s *Service) recordCopy(ctx context.Context, source Conversation, agentID int64, notes []string) (int64, error) {
	noted, err := encodeNotes(notes)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := stillReaches(ctx, tx, source, source.viewer); err != nil {
		return 0, err
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO conversations (id, workspace_id, owner_id, agent_id, title, has_messages, start_notes, private_reads)
		VALUES ((SELECT id FROM next_conversation), ?, ?, ?, '', 1, ?, 0) RETURNING id`, source.WorkspaceID, source.viewer, agentID, noted).Scan(&id); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (s *Service) handleCopy(w http.ResponseWriter, r *http.Request) {
	c, ok := s.conversationInPath(w, r)
	if !ok {
		return
	}
	if c.Role != RoleViewer && c.Role != RoleParticipant {
		apierr.Write(w, http.StatusForbidden, apierr.CodeConversationCopyGuest, "only a guest can copy a shared conversation")
		return
	}
	if !apierr.ReadJSON(w, r, &struct{}{}, maxBody) {
		return
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	user, workspace := caller(r)
	prefs, _, err := chatprefs.Load(r.Context(), s.db, workspace, user)
	if err != nil {
		serverError(w, r, err)
		return
	}
	model, notes, err := s.preferredModel(r.Context(), workspace, user, prefs.Model)
	if err != nil {
		writeModelRefusal(w, r, err)
		return
	}
	held, err := s.heldUnderGate(r.Context(), rt, c)
	if err == nil && held {
		err = errCopyPrivate
	}
	var history []agentrt.Message
	if err == nil {
		history, err = s.textHistory(r.Context(), rt, c, copyMessage)
	}
	switch {
	case errors.Is(err, errNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
		return
	case errors.Is(err, errCopyPrivate):
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationPrivateAttachments, err.Error())
		return
	case errors.Is(err, errClassifyBusy):
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationBusy, "the conversation is in use: try again in a moment")
		return
	case errors.Is(err, errCopyLarge):
		apierr.Write(w, http.StatusRequestEntityTooLarge, apierr.CodeConversationCopyLarge, err.Error())
		return
	case err != nil:
		conversationError(w, r, c, err)
		return
	case len(history) == 0:
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationCopyEmpty, "no conversation text to copy")
		return
	}
	agentID, err := rt.CreateConversationCopy(r.Context(), model, history)
	if err != nil {
		agentError(w, r, err)
		return
	}
	ctx := context.WithoutCancel(r.Context())
	id, err := s.recordCopy(ctx, c, agentID, notes)
	if err != nil {
		s.purgeUnowned(ctx, rt, agentID)
		if errors.Is(err, errNotFound) {
			apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
		} else {
			serverError(w, r, err)
		}
		return
	}
	copy, err := s.reach(ctx, c.WorkspaceID, c.viewer, id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, copy)
}

func (s *Service) purgeUnowned(ctx context.Context, rt Runtime, agentID int64) {
	if p, ok := rt.(Purger); ok {
		cleanup, cancel := context.WithTimeout(ctx, s.exportTimeout)
		defer cancel()
		if purgeErr := PurgeConversation(cleanup, p, agentID); purgeErr != nil {
			slog.WarnContext(ctx, "conversations: removing an unowned conversation", "agent_conversation", agentID, "err", purgeErr)
		}
	}
}

package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

type AssistantFile struct {
	Space   int64  `json:"space_id"`
	Path    string `json:"path"`
	Version string `json:"version"`
}

var ErrAssistantFiles = errors.New("an attached file is unavailable or has changed")

var ErrAssistantCLIFiles = errors.New("a coding CLI can't open attachments: send the message without them")

const requestFiles = `coalesce(json_array_length(request,'$.attachments'),0)`

func decisionDetails(accepted bool, request int64, files int, cli, account, action string) audit.Details {
	d := audit.Details{"accepted": accepted, "request_id": request}
	if files > 0 {
		d["attachments"] = files
	}
	if cli != "" {
		d["cli"], d["account_chosen"] = cli, account != ""
	}
	if action != "" {
		d["action"] = action
	}
	return d
}

func (s *Service) assistantFiles(ctx context.Context, a auth.AssistantClient, files []AssistantFile) ([]FileRef, error) {
	if len(files) == 0 {
		return nil, nil
	}
	if len(files) > MaxFiles || !a.Token.Assistant.Attaches() || s.assistantTurns == nil {
		return nil, ErrAssistantFiles
	}
	ws := a.Token.WorkspaceID
	tools, err := s.assistantTurns(ctx, AssistantTurn{Principal: Principal{Workspace: ws, User: a.User}, Client: a})
	if err != nil {
		return nil, err
	}
	if !slices.Contains(tools.Names, "read_doc") {
		return nil, ErrAssistantFiles
	}
	refs := make([]FileRef, len(files))
	for i, f := range files {
		if f.Version == "" {
			return nil, ErrAssistantFiles
		}
		refs[i] = FileRef(f)
	}
	if !s.usable(ctx, Conversation{WorkspaceID: ws}, a.User, refs) {
		return nil, ErrAssistantFiles
	}
	if _, _, err := withFiles("", json.RawMessage("{}"), refs); err != nil {
		return nil, ErrAssistantFiles
	}
	return refs, nil
}

func (s *Service) dropUnsent(ctx context.Context, a auth.AssistantClient, id int64) {
	_, err := s.db.ExecContext(context.WithoutCancel(ctx), `DELETE FROM conversations WHERE owner_id=? AND id IN
 (SELECT conversation_id FROM assistant_starts WHERE conversation_id=? AND token_id=? AND state='starting' AND request IS NULL AND submission IS NULL)`, a.User, id, a.Token.ID)
	if err != nil {
		slog.WarnContext(ctx, "conversations: removing a conversation whose files were refused", "conversation", id, "err", err)
	}
}

func (s *Service) attachToAssistant(ctx context.Context, v AssistantTurn, model agentrt.ModelRef, files []AssistantFile, in *agentrt.Input) error {
	refs, err := s.assistantFiles(ctx, v.Client, files)
	if err != nil || len(refs) == 0 {
		return err
	}
	data, err := json.Marshal(inputData{V: 1, Author: v.Client.User, Provider: model.Provider})
	if err != nil {
		return err
	}
	if in.Content, data, err = withFiles(in.Content, data, refs); err != nil {
		return ErrAssistantFiles
	}
	in.Entry = &agentrt.InputEntry{Kind: "taskto.input", Data: data}
	in.Images = s.attachedImages(ctx, v.Principal, model, refs)
	return nil
}

func (s *Service) attachingPrincipal(ctx context.Context, conversation int64) (Principal, error) {
	p, err := PrincipalOf(ctx, s.db, conversation)
	if !errors.Is(err, ErrInactive) {
		return p, err
	}
	v, gone := s.AssistantTurn(ctx, conversation)
	if gone != nil || !v.Client.Token.Assistant.Attaches() {
		return Principal{}, ErrInactive
	}
	return v.Principal, nil
}

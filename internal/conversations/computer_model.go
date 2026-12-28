package conversations

import (
	"context"
	"net/http"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/providers"
)

type ComputerLoads interface {
	ModelChosen(ctx context.Context, conversation, user int64, provider, model string)
	AwaitModel(ctx context.Context, conversation int64)
}

func (s *Service) SetComputerLoads(l ComputerLoads) { s.loads = l }

func (s *Service) modelChosen(ctx context.Context, conversation, user int64, model agentrt.ModelRef) {
	if s.loads != nil {
		s.loads.ModelChosen(ctx, conversation, user, model.Provider, model.ModelID)
	}
}

func (s *Service) awaitModel(ctx context.Context, conversation int64) {
	if s.loads != nil {
		s.loads.AwaitModel(ctx, conversation)
	}
}

func StartedByOwner(ctx context.Context, q Querier, id int64) (bool, error) {
	var mine bool
	err := q.QueryRowContext(ctx, `SELECT coalesce(origin_kind, 'routine') = 'routine' FROM conversations WHERE id = ?`, id).Scan(&mine)
	return mine, err
}

func onOwnersLogin(provider string) bool {
	return isCLIProvider(provider) || providers.IsComputer(provider)
}

func forModel(ctx context.Context, provider string) context.Context {
	if providers.IsComputer(provider) {
		return access.ForComputerTurn(ctx)
	}
	return ctx
}

func (s *Service) mayHoldKeptText(ctx context.Context, c Conversation) (bool, error) {
	var may bool
	err := s.db.QueryRowContext(ctx, `SELECT c.has_messages = 1 AND EXISTS (SELECT 1 FROM spaces sp WHERE sp.workspace_id = c.workspace_id AND sp.offline_downloads = 0)
		FROM conversations c WHERE c.id = ?`, c.ID).Scan(&may)
	return may, err
}

func (s *Service) refuseComputerMove(w http.ResponseWriter, r *http.Request, c Conversation, from, to string, accepted bool) bool {
	if !providers.IsComputer(to) {
		return false
	}
	mine, err := StartedByOwner(r.Context(), s.db, c.ID)
	if err != nil {
		serverError(w, r, err)
		return true
	}
	if !mine {
		apierr.Write(w, http.StatusConflict, apierr.CodeComputerModelNotHere, "a model on a computer answers only the chats its owner starts and the owner's routines")
		return true
	}
	if from == to || accepted {
		return false
	}
	warn, err := s.mayHoldKeptText(r.Context(), c)
	if err != nil {
		serverError(w, r, err)
		return true
	}
	if warn {
		apierr.Write(w, http.StatusConflict, apierr.CodeComputerModelKeptText,
			"this chat may hold text of a space kept off devices, and its whole content goes to the computer: send accept_computer to go on")
	}
	return warn
}

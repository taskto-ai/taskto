package agenttools

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/memory"
	"taskto.ai/taskto/internal/providers"
)

const MemoryPath = "/memory"

type memoryProposal struct {
	Proposal          int64 `json:"proposal"`
	NeedsConfirmation bool  `json:"needs_confirmation"`
}

type memoryText struct {
	Text string `json:"text"`
}

func onServerModel(provider string) bool {
	return provider != "" && !providers.IsComputer(provider) && !strings.HasPrefix(provider, providers.CLIProviderPrefix)
}

func memoryChat(p conversations.Principal) memory.Chat {
	return memory.Chat{Person: memory.Person{Workspace: p.Workspace, User: p.User}, Conversation: p.Conversation}
}

func (s *Service) proposeMemory(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	if !c.Chat || c.Token != "" || c.OnComputer || c.ComputerModel || c.CLI || c.CLITurn || c.Assistant != nil || c.Last != nil || c.Conversation <= 0 {
		return nil, memory.ErrNotHere
	}
	var a struct {
		Text string `json:"text"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	chat := memory.Chat{Person: memory.Person{Workspace: c.Workspace, User: c.User}, Conversation: c.Conversation}
	id, err := memory.New(s.o.DB).Propose(ctx, chat, a.Text)
	if err != nil {
		return nil, err
	}
	return memoryProposal{Proposal: id, NeedsConfirmation: true}, nil
}

func (s *Service) ServeMemory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.URL.Path != MemoryPath || r.URL.RawQuery != "" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	p, err := s.Authorize(r)
	if err != nil {
		s.fail(w, r, "", err)
		return
	}
	var out memoryText
	if onServerModel(r.Header.Get(ModelProviderHeader)) {
		if out.Text, err = memory.New(s.o.DB).ForTurn(r.Context(), memoryChat(p)); err != nil {
			s.fail(w, r, "", err)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(out)
}

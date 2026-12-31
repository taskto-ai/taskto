package agenttools

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/conversations"
)

const (
	assistantCLIPrefix  = "ttassistcli1."
	assistantCLIPurpose = "taskto assistant cli conversation"
	assistantCLIStop    = "/cli/stop"
)

func (s *Service) AssistantCLICapability(p conversations.Principal) string {
	body := fmt.Sprintf("%d.%d.%d.%s", p.Conversation, p.AgentConversation, p.Assistant.Token, p.Assistant.Revision)
	return assistantCLIPrefix + body + "." + base64.RawURLEncoding.EncodeToString(s.o.Key.MAC(assistantCLIPurpose, []byte(body)))
}

func (s *Service) readAssistantCLI(capability string) (conversations.Principal, bool) {
	parts := strings.Split(strings.TrimPrefix(capability, assistantCLIPrefix), ".")
	if len(parts) != 5 {
		return conversations.Principal{}, false
	}
	var ids [3]int64
	for i := range ids {
		n, err := strconv.ParseInt(parts[i], 10, 64)
		if err != nil || n <= 0 {
			return conversations.Principal{}, false
		}
		ids[i] = n
	}
	p := conversations.Principal{Conversation: ids[0], AgentConversation: ids[1], Assistant: conversations.AssistantCLITurn{Token: ids[2], Revision: parts[3]}}
	return p, hmac.Equal([]byte(capability), []byte(s.AssistantCLICapability(p)))
}

func (s *Service) AuthorizeCLI(r *http.Request) (conversations.Principal, error) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if strings.HasPrefix(token, childCLIPrefix) {
		return s.authorizeChildCLI(r, token)
	}
	if !strings.HasPrefix(token, assistantCLIPrefix) {
		return s.Authorize(r)
	}
	claimed, ok := s.readAssistantCLI(token)
	if !ok {
		return conversations.Principal{}, &Refusal{Status: http.StatusUnauthorized, Message: "no valid capability for this conversation: send it a new message"}
	}
	if r.URL.Path == assistantCLIStop {
		return s.stoppablePrincipal(r.Context(), claimed)
	}
	ended := &Refusal{Status: http.StatusForbidden, Message: "the connected assistant can no longer run a coding CLI in this conversation"}
	svc := s.conversations.Load()
	if svc == nil {
		return conversations.Principal{}, ended
	}
	p, err := svc.AssistantCLIPrincipal(r.Context(), claimed.Conversation)
	if errors.Is(err, conversations.ErrInactive) {
		return conversations.Principal{}, ended
	}
	if err != nil {
		return conversations.Principal{}, err
	}
	claimed.Workspace, claimed.User, claimed.Assistant.CLI = p.Workspace, p.User, p.Assistant.CLI
	if p != claimed {
		return conversations.Principal{}, ended
	}
	return p, nil
}

func (s *Service) stoppablePrincipal(ctx context.Context, p conversations.Principal) (conversations.Principal, error) {
	err := s.o.DB.QueryRowContext(ctx, `SELECT workspace_id, owner_id FROM conversations WHERE id = ? AND agent_id = ?`, p.Conversation, p.AgentConversation).
		Scan(&p.Workspace, &p.User)
	if errors.Is(err, sql.ErrNoRows) {
		return conversations.Principal{}, &Refusal{Status: http.StatusForbidden, Message: conversations.ErrInactive.Error()}
	}
	return p, err
}

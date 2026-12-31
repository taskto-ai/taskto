package agenttools

import (
	"crypto/hmac"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"taskto.ai/taskto/internal/conversations"
)

const (
	childCLIPrefix  = "ttchildcli1."
	childCLIPurpose = "taskto delegated cli conversation"
)

func (s *Service) ChildCLICapability(conversation, agent, round int64) string {
	body := fmt.Sprintf("%d.%d.%d", conversation, agent, round)
	return childCLIPrefix + body + "." + base64.RawURLEncoding.EncodeToString(s.o.Key.MAC(childCLIPurpose, []byte(body)))
}

func (s *Service) authorizeChildCLI(r *http.Request, capability string) (conversations.Principal, error) {
	var claimed conversations.Principal
	var round int64
	_, err := fmt.Sscanf(strings.TrimPrefix(capability, childCLIPrefix), "%d.%d.%d.", &claimed.Conversation, &claimed.AgentConversation, &round)
	if err != nil || !hmac.Equal([]byte(capability), []byte(s.ChildCLICapability(claimed.Conversation, claimed.AgentConversation, round))) {
		return conversations.Principal{}, &Refusal{Status: http.StatusUnauthorized, Message: "no valid capability for this conversation: send it a new message"}
	}
	if r.URL.Path == assistantCLIStop {
		return s.stoppablePrincipal(r.Context(), claimed)
	}
	ended := &Refusal{Status: http.StatusForbidden, Message: "this child conversation can no longer run a coding agent"}
	svc := s.conversations.Load()
	if svc == nil {
		return conversations.Principal{}, ended
	}
	p, err := svc.ChildCLIPrincipal(r.Context(), claimed.Conversation, round)
	if errors.Is(err, conversations.ErrInactive) || errors.Is(err, conversations.ErrShared) || err == nil && p.AgentConversation != claimed.AgentConversation {
		return conversations.Principal{}, ended
	}
	return p, err
}

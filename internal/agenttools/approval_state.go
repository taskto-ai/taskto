package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"taskto.ai/taskto/internal/toolapproval"
)

const approvalsPrefix = "/approvals/"

type approvalState struct {
	State string `json:"state"`
}

func approvalWord(state toolapproval.State) string {
	switch state {
	case toolapproval.Pending, toolapproval.Allowed, toolapproval.Denied, toolapproval.Expired:
		return string(state)
	}
	return "gone"
}

func (s *Service) serveApproval(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, approvalsPrefix)
	if !toolapproval.IsID(id) || s.approvals == nil {
		writeError(w, http.StatusNotFound, "no such approval")
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "an approval is read with GET")
		return
	}
	if conversation, _, ok := parseCapability(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")); ok {
		holdCtx, stop := context.WithTimeout(r.Context(), holdWait)
		release, err := s.o.Gate.Use(holdCtx, conversation)
		stop()
		if err != nil {
			writeRefusal(w, &Refusal{Status: http.StatusServiceUnavailable, Message: "the conversation is changing who can use it: try again shortly"})
			return
		}
		defer release()
	}
	p, err := s.Authorize(r)
	var refusal *Refusal
	if errors.As(err, &refusal) {
		writeRefusal(w, refusal)
		return
	}
	if err != nil {
		s.fail(w, r, "", err)
		return
	}
	state, err := s.approvals.State(r.Context(), p.Workspace, p.User, p.Conversation, id)
	if errors.Is(err, toolapproval.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such approval")
		return
	}
	if err != nil {
		s.fail(w, r, "", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(approvalState{State: approvalWord(state)})
}

package nodes

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/ratelimit"
)

const (
	toolsTurnHeader = "X-Taskto-Tools-Token"
	maxToolCalls    = 8
)

var (
	toolsReadWindow = 30 * time.Second
	toolsCallWindow = 2 * time.Minute
)

type ToolsAccess func(ctx context.Context, node int64, token string) (http.Handler, error)

func (s *Service) SetTools(access ToolsAccess) { s.tools.Store(&access) }

type ApprovalAccess func(ctx context.Context, node int64, token, approval string) (string, error)

func (s *Service) SetApprovals(access ApprovalAccess) { s.approvals.Store(&access) }

type ApprovalState struct {
	State string `json:"state"`
}

var approvalPollWindow = 15 * time.Second

func (s *Service) ServesTools() bool { return s.tools.Load() != nil }

func (s *Service) ServesApprovals() bool { return s.approvals.Load() != nil }

func toolsToken(r *http.Request) (string, bool) {
	values := r.Header.Values(toolsTurnHeader)
	if len(values) != 1 || !validRelayToken(values[0]) {
		return "", false
	}
	return values[0], true
}

func (s *Service) takeToolCall(node int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.toolCalls == nil {
		s.toolCalls = map[int64]int{}
	}
	if s.toolCalls[node] >= maxToolCalls {
		return false
	}
	s.toolCalls[node]++
	return true
}

func (s *Service) releaseToolCall(node int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.toolCalls[node]--; s.toolCalls[node] <= 0 {
		delete(s.toolCalls, node)
	}
}

func (s *Service) toolsRoute(mux *http.ServeMux) {
	limit := ratelimit.New(600, time.Minute, time.Now)
	mux.HandleFunc("POST /node/mcp/approvals/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.admit() {
			shuttingDown(w)
			return
		}
		defer s.work.Done()
		peer, ok := s.nodeRequest(w, r, limit, false)
		if !ok {
			return
		}
		node := peer.node
		token, tokenOK := toolsToken(r)
		access := s.approvals.Load()
		id := r.PathValue("id")
		if !tokenOK || access == nil || !validRelayApproval(id) {
			nodeFail(w, ErrRefused)
			return
		}
		if !s.takeToolCall(node) {
			apierr.Write(w, http.StatusTooManyRequests, apierr.CodeBadRequest, "too many requests")
			return
		}
		defer s.releaseToolCall(node)
		ctx, cancel := context.WithTimeout(r.Context(), approvalPollWindow)
		defer cancel()
		state, err := (*access)(ctx, node, token, id)
		if err != nil {
			nodeFail(w, ErrRefused)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(ApprovalState{State: state})
	})
	mux.HandleFunc("POST /node/mcp", func(w http.ResponseWriter, r *http.Request) {
		if !s.admit() {
			shuttingDown(w)
			return
		}
		defer s.work.Done()
		peer, ok := s.nodeRequest(w, r, limit, false)
		if !ok {
			return
		}
		node := peer.node
		token, tokenOK := toolsToken(r)
		access := s.tools.Load()
		if !tokenOK || access == nil {
			nodeFail(w, ErrRefused)
			return
		}
		if !s.takeToolCall(node) {
			apierr.Write(w, http.StatusTooManyRequests, apierr.CodeBadRequest, "too many requests")
			return
		}
		defer s.releaseToolCall(node)
		ctx, cancel := context.WithTimeout(r.Context(), toolsCallWindow)
		defer cancel()
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(toolsReadWindow))
		h, err := (*access)(ctx, node, token)
		if err != nil {
			nodeFail(w, ErrRefused)
			return
		}
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}

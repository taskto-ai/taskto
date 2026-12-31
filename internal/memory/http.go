package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const maxBody = 16 << 10

var errNoConversation = apierr.New(http.StatusNotFound, apierr.CodeConversationNotFound, "conversation not found")

func (s *Service) Routes(mux *http.ServeMux, a *auth.Service) {
	const base = "/api/workspaces/{workspace}/memory"
	member := func(h http.HandlerFunc) http.Handler { return a.RequireMember(h) }
	mux.Handle("GET "+base, member(s.handleGet))
	mux.Handle("PUT "+base, member(s.handleSwitch(a)))
	mux.Handle("PUT "+base+"/notes/{note}", member(s.handleEdit(a)))
	mux.Handle("DELETE "+base+"/notes/{note}", member(s.handleDelete(a)))
	mux.Handle("DELETE "+base+"/notes", member(s.handleDeleteAll(a)))
	mux.Handle("GET "+base+"/proposals/{proposal}", member(s.handleProposal))
	mux.Handle("POST "+base+"/proposals/{proposal}/approve", member(s.handleApprove(a)))
	mux.Handle("POST "+base+"/proposals/{proposal}/refuse", member(s.handleRefuse(a)))
	mux.Handle("GET /api/workspaces/{workspace}/conversations/{conversation}/memory", member(s.handleChat))
}

func personOf(r *http.Request) Person {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	return Person{Workspace: m.WorkspaceID, User: u.ID}
}

func idIn(w http.ResponseWriter, r *http.Request, name string, missing *apierr.Error) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		apierr.WriteError(w, missing)
		return 0, false
	}
	return id, true
}

func reply(w http.ResponseWriter, r *http.Request, v any, err error) {
	var known *apierr.Error
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case errors.As(err, &known):
		apierr.WriteError(w, known)
	case err != nil:
		if r.Context().Err() == nil {
			slog.ErrorContext(r.Context(), "memory: request failed", "method", r.Method, "err", err)
		}
		apierr.Internal(w)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	out, err := s.Get(r.Context(), personOf(r))
	reply(w, r, out, err)
}

type change func(ctx context.Context, tx *sql.Tx, p Person) error

func (s *Service) changeThen(a *auth.Service, w http.ResponseWriter, r *http.Request, act change, then http.HandlerFunc) {
	done, err := a.InSession(w, r, func(ctx context.Context, tx *sql.Tx, _ int64) error { return act(ctx, tx, personOf(r)) })
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	if done {
		then(w, r)
	}
}

func (s *Service) handleSwitch(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		if !apierr.ReadJSON(w, r, &req, maxBody) {
			return
		}
		if req.Enabled == nil {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "enabled is required")
			return
		}
		s.changeThen(a, w, r, func(ctx context.Context, tx *sql.Tx, p Person) error { return Switch(ctx, tx, p, *req.Enabled) }, s.handleGet)
	}
}

func (s *Service) handleEdit(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := idIn(w, r, "note", ErrNoteNotFound)
		if !ok {
			return
		}
		var req struct {
			Text    string `json:"text"`
			Version int64  `json:"version"`
		}
		if !apierr.ReadJSON(w, r, &req, maxBody) {
			return
		}
		s.changeThen(a, w, r, func(ctx context.Context, tx *sql.Tx, p Person) error {
			return Edit(ctx, tx, p, id, req.Version, req.Text)
		}, s.handleGet)
	}
}

func (s *Service) handleDelete(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := idIn(w, r, "note", ErrNoteNotFound)
		if !ok {
			return
		}
		version, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
		if err != nil || version <= 0 {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "version is required: the version of the note that was shown")
			return
		}
		s.changeThen(a, w, r, func(ctx context.Context, tx *sql.Tx, p Person) error { return Delete(ctx, tx, p, id, version) }, s.handleGet)
	}
}

func (s *Service) handleDeleteAll(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { s.changeThen(a, w, r, DeleteAll, s.handleGet) }
}

func (s *Service) handleProposal(w http.ResponseWriter, r *http.Request) {
	if id, ok := idIn(w, r, "proposal", ErrNoteNotFound); ok {
		out, err := s.Proposal(r.Context(), personOf(r), id)
		reply(w, r, out, err)
	}
}

func (s *Service) handleApprove(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := idIn(w, r, "proposal", ErrNoteNotFound)
		if !ok {
			return
		}
		var req Approval
		if !apierr.ReadJSON(w, r, &req, maxBody) {
			return
		}
		s.changeThen(a, w, r, func(ctx context.Context, tx *sql.Tx, p Person) error { return Approve(ctx, tx, p, id, req) }, s.handleProposal)
	}
}

func (s *Service) handleRefuse(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idIn(w, r, "proposal", ErrNoteNotFound); ok {
			s.changeThen(a, w, r, func(ctx context.Context, tx *sql.Tx, p Person) error { return Refuse(ctx, tx, p, id) }, s.handleProposal)
		}
	}
}

func (s *Service) handleChat(w http.ResponseWriter, r *http.Request) {
	if id, ok := idIn(w, r, "conversation", errNoConversation); ok {
		out, err := s.InChat(r.Context(), Chat{Person: personOf(r), Conversation: id})
		reply(w, r, out, err)
	}
}

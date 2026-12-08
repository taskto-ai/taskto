package agentprivate

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/knowledge"
)

const (
	route          = "/api/workspaces/{workspace}/spaces/{space}/agent-private"
	maxRequestBody = 4 << 10
)

type setRequest struct {
	Path   string `json:"path"`
	Folder bool   `json:"folder"`
}

func (s *Service) Routes(mux *http.ServeMux, spaces *access.Checker) {
	member := func(h http.HandlerFunc) http.Handler { return spaces.RequireSpace(access.Read, h) }
	mux.Handle("GET "+route, member(s.handleList))
	mux.Handle("POST "+route, member(s.handleSet))
	mux.Handle("DELETE "+route+"/{path...}", member(s.handleClear))
}

func caller(r *http.Request) (access.Space, int64, bool) {
	sp, ok := access.SpaceFrom(r.Context())
	u, _ := auth.UserFrom(r.Context())
	return sp, u.ID, ok
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	sp, user, ok := caller(r)
	if !ok {
		apierr.Internal(w)
		return
	}
	list, err := s.List(r.Context(), sp, user)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Service) handleSet(w http.ResponseWriter, r *http.Request) {
	sp, user, ok := caller(r)
	if !ok {
		apierr.Internal(w)
		return
	}
	var req setRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body: one object expected")
		return
	}
	mark, created, err := s.Set(r.Context(), sp, user, req.Path, req.Folder)
	if err != nil {
		fail(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, mark)
}

func (s *Service) handleClear(w http.ResponseWriter, r *http.Request) {
	sp, user, ok := caller(r)
	if !ok {
		apierr.Internal(w)
		return
	}
	if err := s.Clear(r.Context(), sp, user, r.PathValue("path")); err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		slog.Error("agentprivate: encode response", "err", err)
		apierr.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	knowledge.Fail(w, r, err)
}

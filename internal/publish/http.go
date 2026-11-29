package publish

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/knowledge"
)

const maxRequestBody = 4 * (MaxSubject + MaxTitle + 64)

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service, spaces *access.Checker, web http.Handler) {
	const base = "/api/workspaces/{workspace}/spaces/{space}/publications"
	read := func(h http.HandlerFunc) http.Handler { return spaces.RequireSpace(access.Read, h) }
	write := func(h http.HandlerFunc) http.Handler { return spaces.RequireSpace(access.Write, h) }
	mux.Handle("GET "+base, read(s.handleList))
	mux.Handle("POST "+base, write(s.handlePublish))
	mux.Handle("GET "+base+"/{id}", write(s.handleDetail))
	mux.Handle("POST "+base+"/{id}/update", write(s.handleUpdate))
	mux.Handle("DELETE "+base+"/{id}", write(s.handleRevoke))
	mux.Handle("GET /api/workspaces/{workspace}/publications", accounts.RequireAdmin(http.HandlerFunc(s.handleListWorkspace)))
	mux.Handle("DELETE /api/workspaces/{workspace}/publications/{id}", accounts.RequireAdmin(http.HandlerFunc(s.handleRevokeAny)))
	s.PublicRoutes(mux, web)
}

func caller(r *http.Request) int64 {
	u, _ := auth.UserFrom(r.Context())
	return u.ID
}

func spaceOf(r *http.Request) access.Space {
	sp, _ := access.SpaceFrom(r.Context())
	return sp
}

func publicationID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	list, err := s.List(r.Context(), spaceOf(r))
	reply(w, r, http.StatusOK, list, err)
}

func (s *Service) handlePublish(w http.ResponseWriter, r *http.Request) {
	var req PublishRequest
	if !readJSON(w, r, &req) {
		return
	}
	created, err := s.Publish(r.Context(), caller(r), spaceOf(r), req)
	reply(w, r, http.StatusCreated, created, err)
}

func (s *Service) handleDetail(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	got, err := s.Detail(r.Context(), caller(r), m.Role == auth.RoleAdmin, spaceOf(r), publicationID(r))
	reply(w, r, http.StatusOK, got, err)
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request) {
	done(w, r, s.Update(r.Context(), caller(r), spaceOf(r), publicationID(r)))
}

func (s *Service) handleRevoke(w http.ResponseWriter, r *http.Request) {
	done(w, r, s.Revoke(r.Context(), caller(r), spaceOf(r), publicationID(r)))
}

func (s *Service) handleListWorkspace(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	list, err := s.ListWorkspace(r.Context(), m.WorkspaceID)
	reply(w, r, http.StatusOK, list, err)
}

func (s *Service) handleRevokeAny(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	done(w, r, s.RevokeAny(r.Context(), caller(r), m.WorkspaceID, publicationID(r)))
}

func done(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func reply(w http.ResponseWriter, r *http.Request, status int, v any, err error) {
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, status, v)
}

func fail(w http.ResponseWriter, r *http.Request, err error) { knowledge.Fail(w, r, err) }

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body: one object expected")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		slog.Error("publish: encode response", "err", err)
		apierr.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

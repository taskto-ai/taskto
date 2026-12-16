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

const maxRequestBody = 96 << 10

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service, spaces *access.Checker, web http.Handler) {
	s.accounts = accounts
	const base = "/api/workspaces/{workspace}/spaces/{space}/publications"
	write := func(h http.HandlerFunc) http.Handler { return spaces.RequireSpace(access.Write, h) }
	mux.Handle("GET "+base, spaces.RequireSpace(access.Read, http.HandlerFunc(s.handleList)))
	mux.Handle("GET "+base+"/assets", write(s.handleAssets))
	mux.Handle("POST "+base, write(s.handlePublish))
	for _, method := range []string{"GET", "POST", "DELETE"} {
		mux.Handle(method+" "+base+"/{id}/domain", write(s.handleDomain))
	}
	mux.Handle("GET "+base+"/{id}", write(s.handleDetail))
	mux.Handle("PATCH "+base+"/{id}", write(s.handleAccess))
	mux.Handle("POST "+base+"/{id}/update", write(s.handleUpdate))
	mux.Handle("DELETE "+base+"/{id}", write(s.handleRevoke))
	mux.Handle("GET /api/workspaces/{workspace}/published", accounts.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, _ := auth.MembershipFrom(r.Context())
		list, err := s.Published(r.Context(), caller(r), m.WorkspaceID)
		reply(w, r, http.StatusOK, list, err)
	})))
	mux.Handle("GET /api/workspaces/{workspace}/publications", accounts.RequireAdmin(http.HandlerFunc(s.handleListWorkspace)))
	mux.Handle("DELETE /api/workspaces/{workspace}/publications/{id}", accounts.RequireAdmin(http.HandlerFunc(s.handleRevokeAny)))
	s.collectionRoutes(mux)
	s.PublicRoutes(mux, web, accounts)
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
	list, err := s.List(r.Context(), caller(r), spaceOf(r))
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
	got, err := s.Detail(r.Context(), caller(r), spaceOf(r), publicationID(r))
	reply(w, r, http.StatusOK, got, err)
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request) {
	reply(w, r, http.StatusNoContent, nil, s.Update(r.Context(), caller(r), spaceOf(r), publicationID(r)))
}

func (s *Service) handleRevoke(w http.ResponseWriter, r *http.Request) {
	reply(w, r, http.StatusNoContent, nil, s.Revoke(r.Context(), caller(r), spaceOf(r), publicationID(r)))
}

func (s *Service) handleListWorkspace(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	list, err := s.ListWorkspace(r.Context(), caller(r), m.WorkspaceID)
	reply(w, r, http.StatusOK, list, err)
}

func (s *Service) handleRevokeAny(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	reply(w, r, http.StatusNoContent, nil, s.RevokeAny(r.Context(), caller(r), m.WorkspaceID, publicationID(r)))
}

func reply(w http.ResponseWriter, r *http.Request, status int, v any, err error) {
	switch {
	case err != nil:
		knowledge.Fail(w, r, err)
	case v == nil:
		w.WriteHeader(status)
	default:
		writeJSON(w, status, v)
	}
}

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

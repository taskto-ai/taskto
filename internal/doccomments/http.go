package doccomments

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/knowledge"
)

func (s *Service) Routes(mux *http.ServeMux) {
	const base = "/api/workspaces/{workspace}/spaces/{space}/document-comments"
	mux.Handle("GET "+base, s.spaces.RequireSpace(access.Read, http.HandlerFunc(s.list)))
	mux.Handle("POST "+base, s.spaces.RequireSpace(access.Read, http.HandlerFunc(s.create)))
	mux.Handle("POST "+base+"/{thread}/replies", s.spaces.RequireSpace(access.Read, http.HandlerFunc(s.reply)))
	mux.Handle("PATCH "+base+"/{thread}", s.spaces.RequireSpace(access.Read, http.HandlerFunc(s.resolve)))
}
func args(r *http.Request) (int64, access.Space, string, int64) {
	u, _ := auth.UserFrom(r.Context())
	sp, _ := access.SpaceFrom(r.Context())
	id, _ := strconv.ParseInt(r.PathValue("thread"), 10, 64)
	return u.ID, sp, r.URL.Query().Get("path"), id
}
func read(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 20<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	return true
}
func respond(w http.ResponseWriter, r *http.Request, status int, v any, err error) {
	if err != nil {
		knowledge.Fail(w, r, err)
		return
	}
	if v == nil {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func (s *Service) list(w http.ResponseWriter, r *http.Request) {
	actor, sp, path, _ := args(r)
	v, err := s.List(r.Context(), actor, sp, path)
	respond(w, r, http.StatusOK, v, err)
}
func (s *Service) create(w http.ResponseWriter, r *http.Request) {
	var req CreateRequest
	if !read(w, r, &req) {
		return
	}
	actor, sp, path, _ := args(r)
	id, err := s.Create(r.Context(), actor, sp, path, req.Body)
	respond(w, r, http.StatusCreated, Created{ID: id}, err)
}
func (s *Service) reply(w http.ResponseWriter, r *http.Request) {
	var req CreateRequest
	if !read(w, r, &req) {
		return
	}
	actor, sp, path, id := args(r)
	respond(w, r, http.StatusNoContent, nil, s.Reply(r.Context(), actor, sp, path, id, req.Body))
}
func (s *Service) resolve(w http.ResponseWriter, r *http.Request) {
	var req ResolveRequest
	if !read(w, r, &req) {
		return
	}
	if req.Resolved == nil {
		respond(w, r, 0, nil, knowledge.ErrInvalid)
		return
	}
	actor, sp, path, id := args(r)
	respond(w, r, http.StatusNoContent, nil, s.Resolve(r.Context(), actor, sp, path, id, *req.Resolved))
}

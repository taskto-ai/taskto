package routines

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/schedule"
)

const maxRequestBody = 128 << 10

type createRequest struct {
	OnceOn   string            `json:"once_on"`
	EndDate  string            `json:"end_date"`
	Title    string            `json:"title"`
	Prompt   string            `json:"prompt"`
	Precheck string            `json:"precheck"`
	Calendar schedule.Calendar `json:"calendar"`
	Model    Model             `json:"model"`
	Notify   string            `json:"notify"`
}

type patchRequest struct {
	OnceOn   *string            `json:"once_on"`
	EndDate  *string            `json:"end_date"`
	Title    *string            `json:"title"`
	Prompt   *string            `json:"prompt"`
	Precheck *string            `json:"precheck"`
	Calendar *schedule.Calendar `json:"calendar"`
	Model    *Model             `json:"model"`
	Notify   *string            `json:"notify"`
	Paused   *bool              `json:"paused"`

	IfVersion *int64 `json:"if_version"`
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	const base = "/api/workspaces/{workspace}/routines"
	member := func(h http.HandlerFunc) http.Handler { return accounts.RequireMember(h) }
	mux.Handle("POST /api/workspaces/{workspace}/assistant-routines/{request}", member(s.routineDecision(accounts)))
	mux.Handle("GET "+base, member(s.handleList))
	mux.Handle("POST "+base, member(s.handleCreate))
	mux.Handle("GET "+base+"/coding-agents", member(s.handleCodingAgents))
	mux.Handle("GET "+base+"/{routine}", member(s.handleGet))
	mux.Handle("PATCH "+base+"/{routine}", member(s.handleUpdate))
	mux.Handle("DELETE "+base+"/{routine}", member(s.handleDelete))
	mux.Handle("GET "+base+"/{routine}/runs", member(s.handleRuns))
	mux.Handle("POST "+base+"/{routine}/accept-coding-agent", member(s.acceptCoding(accounts)))
	mux.Handle("GET "+base+"/{routine}/runs/{run}/review", member(s.handleReview))
	mux.Handle("POST "+base+"/{routine}/runs/{run}/continue", member(s.handleContinue(accounts)))
	mux.Handle("POST "+base+"/{routine}/run", member(s.handleRunNow))
	mux.Handle("POST "+base+"/{routine}/check", member(s.handleCheckNow))
	mux.Handle("GET "+base+"/{routine}/fix", member(s.handleFix))
	s.adminRoutes(mux, accounts)
}

func (s *Service) handleCheckNow(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	id, ok := routineID(r)
	if !ok {
		fail(w, r, ErrNotFound)
		return
	}
	var body struct{}
	if err := s.Owns(r.Context(), workspace, user, id); err != nil {
		fail(w, r, err)
		return
	}
	if !readJSON(w, r, &body) {
		return
	}
	check, err := s.CheckNow(r.Context(), workspace, user, id)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, check)
}

func (s *Service) handleFix(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	id, ok := routineID(r)
	if !ok {
		fail(w, r, ErrNotFound)
		return
	}
	fix, err := s.Fix(r.Context(), workspace, user, id)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, fix)
}

func (s *Service) handleRunNow(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	id, ok := routineID(r)
	if !ok {
		fail(w, r, ErrNotFound)
		return
	}
	if err := s.Owns(r.Context(), workspace, user, id); err != nil {
		fail(w, r, err)
		return
	}
	var body struct{}
	if !readJSON(w, r, &body) {
		return
	}
	run, err := s.RunNow(r.Context(), workspace, user, id)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

func caller(r *http.Request) (user, workspace int64) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	return u.ID, m.WorkspaceID
}

func routineID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("routine"), 10, 64)
	return id, err == nil && id > 0
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	list, err := s.List(r.Context(), workspace, user)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, RoutineList{Routines: list})
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	var req createRequest
	if !readJSON(w, r, &req) {
		return
	}
	created, err := s.Create(r.Context(), workspace, user, Input(req))
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	id, ok := routineID(r)
	if !ok {
		fail(w, r, ErrNotFound)
		return
	}
	got, err := s.Get(r.Context(), workspace, user, id)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, got)
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	id, ok := routineID(r)
	if !ok {
		fail(w, r, ErrNotFound)
		return
	}
	if err := s.Owns(r.Context(), workspace, user, id); err != nil {
		fail(w, r, err)
		return
	}
	var req patchRequest
	if !readJSON(w, r, &req) {
		return
	}
	updated, err := s.Update(r.Context(), workspace, user, id, Patch(req))
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	id, ok := routineID(r)
	if !ok {
		fail(w, r, ErrNotFound)
		return
	}
	if err := s.Delete(r.Context(), workspace, user, id); err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleRuns(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	id, ok := routineID(r)
	if !ok {
		fail(w, r, ErrNotFound)
		return
	}
	runs, err := s.Runs(r.Context(), workspace, user, id)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, RunList{Runs: runs})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	var raw json.RawMessage
	outer := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody))
	if err := outer.Decode(&raw); err != nil || !bytes.HasPrefix(raw, []byte("{")) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body: one object expected")
		return false
	}
	if _, err := outer.Token(); !errors.Is(err, io.EOF) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body: one object expected")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		slog.Error("routines: encode response", "err", err)
		apierr.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var api *apierr.Error
	if errors.As(err, &api) {
		apierr.WriteError(w, api)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	slog.Error("routines: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	apierr.Internal(w)
}

package desk

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

type DeskChanged struct {
	Error   string `json:"error"`
	Code    string `json:"code"`
	Current Desk   `json:"current"`
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	const base = "/api/workspaces/{workspace}/desks"
	member := func(h http.HandlerFunc) http.Handler { return accounts.RequireMember(h) }
	mux.Handle("GET "+base+"/{desk}/items", member(s.handleItems))
	mux.Handle("POST "+base+"/{desk}/items", member(s.handleItems))
	mux.Handle("GET "+base, member(s.handleList))
	mux.Handle("GET "+base+"/{desk}", member(s.handleGet))
	mux.Handle("PUT "+base+"/{desk}/layout", member(s.handleSave))
	mux.Handle("POST "+base, member(s.handleCreate))
	mux.Handle("PATCH "+base+"/{desk}", member(s.handleRename))
	mux.Handle("DELETE "+base+"/{desk}", member(s.handleDelete))
	mux.Handle("PUT "+base+"/order", member(s.handleOrder))
}

func decodeBody(w http.ResponseWriter, r *http.Request, into any, limit int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	err := dec.Decode(into)
	if err == nil {
		if _, err = dec.Token(); errors.Is(err, io.EOF) {
			return true
		}
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		apierr.Write(w, http.StatusRequestEntityTooLarge, apierr.CodeRequestTooLarge, "request is too large")
		return false
	}
	apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
	return false
}

func writeNamedError(w http.ResponseWriter, r *http.Request, err error) {
	var bad *layoutInvalid
	switch {
	case errors.As(err, &bad):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeDeskInvalid, "invalid desk layout", apierr.Params{"reason": bad.reason})
	case errors.Is(err, ErrNameInvalid):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeDeskNameInvalid, "invalid desk name", apierr.Params{"max": MaxNameRunes})
	case errors.Is(err, ErrNameTaken):
		apierr.Write(w, http.StatusConflict, apierr.CodeDeskNameTaken, "you already have a desk with that name")
	case errors.Is(err, ErrLimit):
		apierr.Write(w, http.StatusConflict, apierr.CodeDeskLimit, "too many desks", apierr.Params{"max": MaxNamedDesks})
	case errors.Is(err, ErrMain):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeDeskMain, "the main desk has no name to change and can't be deleted")
	case errors.Is(err, ErrOrder):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeDeskOrderInvalid, "that order isn't made of your own named desks")
	case errors.Is(err, ErrNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "not found")
	default:
		fail(w, r, err)
	}
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	var body NewDesk
	if !decodeBody(w, r, &body, maxRequestBytes+256) {
		return
	}
	user, workspace := deskCaller(r)
	d, err := s.Create(r.Context(), workspace, user, body.Name, body.Layout)
	if err != nil {
		writeNamedError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, d)
}

func (s *Service) handleRename(w http.ResponseWriter, r *http.Request) {
	id, ok := parseDesk(w, r)
	if !ok {
		return
	}
	var body DeskRename
	if !decodeBody(w, r, &body, 4096) {
		return
	}
	user, workspace := deskCaller(r)
	d, err := s.Rename(r.Context(), workspace, user, id, body.Version, body.Name)
	if errors.Is(err, ErrChanged) {
		writeJSON(w, http.StatusConflict, DeskChanged{Error: "desk changed", Code: string(apierr.CodeDeskChanged), Current: d})
		return
	}
	if err != nil {
		writeNamedError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := parseDesk(w, r)
	if !ok {
		return
	}
	user, workspace := deskCaller(r)
	if err := s.Delete(r.Context(), workspace, user, id); err != nil {
		writeNamedError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleOrder(w http.ResponseWriter, r *http.Request) {
	var body DeskOrder
	if !decodeBody(w, r, &body, 4096) {
		return
	}
	user, workspace := deskCaller(r)
	list, err := s.Order(r.Context(), workspace, user, body.IDs)
	if err != nil {
		writeNamedError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	user, workspace := deskCaller(r)
	list, err := s.List(r.Context(), workspace, user)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	id, ok := parseDesk(w, r)
	if !ok {
		return
	}
	user, workspace := deskCaller(r)
	d, err := s.Get(r.Context(), workspace, user, id)
	if errors.Is(err, ErrNotFound) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "not found")
		return
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Service) handleSave(w http.ResponseWriter, r *http.Request) {
	id, ok := parseDesk(w, r)
	if !ok {
		return
	}
	var body LayoutWrite
	if !decodeBody(w, r, &body, maxRequestBytes) {
		return
	}
	user, workspace := deskCaller(r)
	d, err := s.SaveLayout(r.Context(), workspace, user, id, body.Version, body.Layout)
	var bad *layoutInvalid
	switch {
	case errors.As(err, &bad):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeDeskInvalid, "invalid desk layout", apierr.Params{"reason": bad.reason})
	case errors.Is(err, ErrChanged):
		writeJSON(w, http.StatusConflict, DeskChanged{Error: "desk changed", Code: string(apierr.CodeDeskChanged), Current: d})
	case errors.Is(err, ErrNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "not found")
	case err != nil:
		fail(w, r, err)
	default:
		writeJSON(w, http.StatusOK, d)
	}
}

func parseDesk(w http.ResponseWriter, r *http.Request) (int64, bool) {
	value := r.PathValue("desk")
	if value == "main" {
		return 0, true
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 {
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "not found")
		return 0, false
	}
	return id, true
}

func deskCaller(r *http.Request) (user, workspace int64) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	return u.ID, m.WorkspaceID
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		slog.Error("desk: encode response", "err", err)
		apierr.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() == nil {
		slog.Error("desk: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	apierr.Internal(w)
}

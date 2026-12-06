package serversettings

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const (
	bodyLimit  = 512 << 10
	maxChanges = 64
)

func Routes(mux *http.ServeMux, accounts *auth.Service, s *Service) {
	const path = "/api/workspaces/{workspace}/server-settings"
	list := guarded(accounts, s.handleList)
	change := guarded(accounts, s.handleChange)
	mux.Handle("GET "+path, list)
	mux.Handle("PATCH "+path, change)
}

func guarded(accounts *auth.Service, next http.HandlerFunc) http.Handler {
	operator := accounts.RequireOperator(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		operator.ServeHTTP(w, r)
	})
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	list, err := s.Settings(r.Context())
	if err != nil {
		slog.ErrorContext(r.Context(), "server settings: reading them", "err", err)
		apierr.Internal(w)
		return
	}
	writeList(w, list)
}

func writeList(w http.ResponseWriter, list List) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(list)
}

type once[T any] struct {
	value T
	seen  bool
}

func (o *once[T]) UnmarshalJSON(data []byte) error {
	if o.seen {
		return errors.New("field given twice")
	}
	o.seen = true
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(&o.value)
}

type changeBody struct {
	Name  once[string]  `json:"name"`
	Value once[*string] `json:"value"`
}

type request struct {
	Changes once[[]changeBody] `json:"changes"`
}

func decodeChanges(w http.ResponseWriter, r *http.Request) ([]Change, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, bodyLimit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var body request
	if err := dec.Decode(&body); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		return nil, badBody(w)
	}
	bodies := body.Changes.value
	if !body.Changes.seen || len(bodies) == 0 || len(bodies) > maxChanges {
		return nil, badBody(w)
	}
	changes := make([]Change, 0, len(bodies))
	for _, b := range bodies {
		if !b.Name.seen || !b.Value.seen {
			return nil, badBody(w)
		}
		changes = append(changes, Change{Name: b.Name.value, Value: b.Value.value})
	}
	return changes, true
}

func badBody(w http.ResponseWriter) bool {
	apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "the request body isn't valid")
	return false
}

func (s *Service) handleChange(w http.ResponseWriter, r *http.Request) {
	changes, ok := decodeChanges(w, r)
	if !ok {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	list, err := s.Apply(r.Context(), u.ID, changes)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	writeList(w, list)
}

func writeFailure(w http.ResponseWriter, r *http.Request, err error) {
	var refused *Error
	switch {
	case errors.Is(err, ErrNotOperator):
		apierr.Write(w, http.StatusForbidden, apierr.CodeOperatorOnly, "only the server's operator can do this")
	case errors.As(err, &refused):
		writeRefusal(w, refused)
	default:
		slog.ErrorContext(r.Context(), "server settings: saving a change", "err", err)
		apierr.Internal(w)
	}
}

func writeRefusal(w http.ResponseWriter, e *Error) {
	params := apierr.Params{}
	if e.Setting != "" {
		params["setting"] = e.Setting
	}
	switch e.Kind {
	case KindUnknown:
		apierr.Write(w, http.StatusNotFound, apierr.CodeServerSettingUnknown, "the server has no such setting")
	case KindNotEditable:
		apierr.Write(w, http.StatusConflict, apierr.CodeServerSettingNotEditable, "the screen can't change this setting", params)
	case KindPinned:
		apierr.Write(w, http.StatusConflict, apierr.CodeServerSettingPinned, "the host sets this setting", params)
	default:
		params["reason"] = string(e.Reason)
		apierr.Write(w, http.StatusBadRequest, apierr.CodeServerSettingInvalid, "the value isn't accepted", params)
	}
}

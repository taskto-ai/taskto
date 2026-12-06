package serversettings

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/quota"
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
	mux.Handle("POST "+path+"/impact", guarded(accounts, s.handleImpact))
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

var errBadBody = errors.New("the request body isn't valid")

func exactObject(data []byte, members ...string) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errBadBody
	}
	found := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		key, isKey := tok.(string)
		if err != nil || !isKey || !slices.Contains(members, key) {
			return nil, errBadBody
		}
		if _, twice := found[key]; twice {
			return nil, errBadBody
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, errBadBody
		}
		found[key] = raw
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, errBadBody
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errBadBody
	}
	return found, nil
}

func decodeChange(data json.RawMessage) (Change, error) {
	members, err := exactObject(data, "name", "value")
	if err != nil {
		return Change{}, err
	}
	rawName, hasName := members["name"]
	rawValue, hasValue := members["value"]
	if !hasName || !hasValue || bytes.Equal(rawName, []byte("null")) {
		return Change{}, errBadBody
	}
	var c Change
	if err := json.Unmarshal(rawName, &c.Name); err != nil {
		return Change{}, errBadBody
	}
	if err := json.Unmarshal(rawValue, &c.Value); err != nil {
		return Change{}, errBadBody
	}
	return c, nil
}

func decodeChanges(w http.ResponseWriter, r *http.Request) ([]Change, bool) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bodyLimit))
	if err != nil || !utf8.Valid(data) {
		return nil, badBody(w)
	}
	top, err := exactObject(data, "changes")
	if err != nil {
		return nil, badBody(w)
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(top["changes"], &entries); err != nil || len(entries) == 0 || len(entries) > maxChanges {
		return nil, badBody(w)
	}
	changes := make([]Change, 0, len(entries))
	for _, e := range entries {
		c, err := decodeChange(e)
		if err != nil {
			return nil, badBody(w)
		}
		changes = append(changes, c)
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

func (s *Service) handleImpact(w http.ResponseWriter, r *http.Request) {
	changes, ok := decodeChanges(w, r)
	if !ok {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	impact, err := s.Impact(r.Context(), u.ID, changes)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(impact)
}

func writeFailure(w http.ResponseWriter, r *http.Request, err error) {
	var refused *Error
	unavailable, isUnavailable := quota.AsAPI(err)
	switch {
	case isUnavailable:
		apierr.WriteError(w, unavailable)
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

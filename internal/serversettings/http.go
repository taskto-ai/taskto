package serversettings

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"unicode/utf8"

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
	mux.Handle("POST "+path+"/preview/trusted-proxies", guarded(accounts, s.handlePreviewProxies))
	s.accounts = accounts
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

type request struct {
	changes        []Change
	password       string
	code           string
	confirm        string
	confirmAddress string
}

func decodeRequest(w http.ResponseWriter, r *http.Request) (request, bool) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bodyLimit))
	if err != nil || !utf8.Valid(data) {
		return request{}, badBody(w)
	}
	top, err := exactObject(data, "changes", "password", "code", "confirm", "confirm_address")
	if err != nil {
		return request{}, badBody(w)
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(top["changes"], &entries); err != nil || len(entries) == 0 || len(entries) > maxChanges {
		return request{}, badBody(w)
	}
	var req request
	for member, into := range map[string]*string{"password": &req.password, "code": &req.code, "confirm": &req.confirm, "confirm_address": &req.confirmAddress} {
		if raw, ok := top[member]; ok && json.Unmarshal(raw, into) != nil {
			return request{}, badBody(w)
		}
	}
	req.changes = make([]Change, 0, len(entries))
	for _, e := range entries {
		c, err := decodeChange(e)
		if err != nil {
			return request{}, badBody(w)
		}
		req.changes = append(req.changes, c)
	}
	return req, true
}

func badBody(w http.ResponseWriter) bool {
	apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "the request body isn't valid")
	return false
}

func (s *Service) handleChange(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeRequest(w, r)
	if !ok {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	if !s.anyGuarded(req.changes) {
		list, err := s.Apply(r.Context(), u.ID, req.changes)
		if err != nil {
			writeFailure(w, r, err)
			return
		}
		writeList(w, list)
		return
	}
	if !s.take(r.Context()) {
		return
	}
	held := true
	defer func() {
		if held {
			<-s.apply
		}
	}()
	proof := Proof{Confirm: req.confirm, ConfirmAddress: req.confirmAddress, Request: r}
	for {
		var list List
		var finish func()
		done, err := s.accounts.Reauthenticate(w, r, req.password, req.code, func(ctx context.Context, tx *sql.Tx, user int64) (err error) {
			list, finish, err = s.ApplyProven(ctx, tx, user, req.changes, proof)
			return err
		})
		var need *needsProbe
		if errors.As(err, &need) && proof.Probed == nil {
			<-s.apply
			held = false
			probed, err := s.probeGallery(r.Context(), need.cfg)
			if err != nil {
				writeFailure(w, r, err)
				return
			}
			if held = s.take(r.Context()); !held {
				return
			}
			proof.Probed = probed
			continue
		}
		switch {
		case err != nil:
			writeFailure(w, r, err)
		case done:
			finish()
			writeList(w, list)
		}
		return
	}
}

func (s *Service) take(ctx context.Context) bool {
	select {
	case s.apply <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *Service) anyGuarded(changes []Change) bool {
	for _, c := range changes {
		for _, d := range s.descs {
			if d.Name == c.Name && d.Guarded {
				return true
			}
		}
	}
	return false
}

func (s *Service) handlePreviewProxies(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
	if err != nil || !utf8.Valid(data) {
		badBody(w)
		return
	}
	top, err := exactObject(data, "value")
	var value string
	if err != nil || bytes.Equal(top["value"], []byte("null")) || json.Unmarshal(top["value"], &value) != nil {
		badBody(w)
		return
	}
	rows, err := loadRows(r.Context(), s.db)
	if err != nil {
		slog.ErrorContext(r.Context(), "server settings: previewing the proxies", "err", err)
		apierr.Internal(w)
		return
	}
	preview, err := s.PreviewProxies(r, value, s.build(rows).cfg)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(preview)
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
	case KindProof:
		apierr.Write(w, http.StatusBadRequest, apierr.CodeCurrentPasswordRequired, "the current password is required")
	case KindConfirm:
		params["reason"] = string(e.Reason)
		apierr.Write(w, http.StatusBadRequest, apierr.CodeServerSettingConfirmation, "the change needs the confirmation the screen asks for", params)
	case KindGallery:
		params["reason"] = string(e.Reason)
		apierr.Write(w, http.StatusBadRequest, apierr.CodeServerSettingGalleryUnverified, "the gallery's catalog didn't verify", params)
	default:
		params["reason"] = string(e.Reason)
		apierr.Write(w, http.StatusBadRequest, apierr.CodeServerSettingInvalid, "the value isn't accepted", params)
	}
}

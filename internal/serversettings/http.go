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
	mux.HandleFunc("GET /api/branding", s.handleBranding)
	mux.HandleFunc("GET "+brandIconPath+"{version}", s.handleBrandIcon)
	mux.Handle("PATCH "+path+"/branding", guarded(accounts, s.handleBrandingChange))
	mux.Handle("DELETE "+path+"/branding", guarded(accounts, s.handleBrandingChange))
	mux.Handle("PATCH "+path, change)
	mux.Handle("POST "+path+"/model-retry", guarded(accounts, s.handleModelRetry))
	mux.Handle("POST "+path+"/restart", guarded(accounts, s.handleRestart))
	mux.Handle("POST "+path+"/impact", guarded(accounts, s.handleImpact))
	mux.Handle("POST "+path+"/preview/trusted-proxies", guarded(accounts, s.handlePreviewProxies))
	mux.Handle("GET "+path+"/sso-providers", guarded(accounts, s.handleProviders))
	mux.Handle("PUT "+path+"/sso-providers/{id}", guarded(accounts, s.handleProviderChange(false)))
	mux.Handle("DELETE "+path+"/sso-providers/{id}", guarded(accounts, s.handleProviderChange(true)))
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
	if list.Restart, err = s.restartStatus(r.Context(), list); err != nil {
		slog.ErrorContext(r.Context(), "server settings: reading what waits for a restart", "err", err)
		apierr.Internal(w)
		return
	}
	s.addInstalls(r.Context(), list)
	s.addOtherHosts(list)
	sendList(w, list)
}

func sendList(w http.ResponseWriter, list List) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(list)
}

func (s *Service) writeList(w http.ResponseWriter, r *http.Request, list List) {
	var err error
	if list.Restart, err = s.restartStatus(r.Context(), list); err != nil {
		slog.ErrorContext(r.Context(), "server settings: reading what waits for a restart", "err", err)
	}
	s.addInstalls(r.Context(), list)
	s.addOtherHosts(list)
	sendList(w, list)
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
	var c Change
	members, err := exactObject(data, "name", "value", "expected")
	if err != nil {
		return Change{}, err
	}
	rawName, hasName := members["name"]
	rawValue, hasValue := members["value"]
	if !hasName || !hasValue || bytes.Equal(rawName, []byte("null")) {
		return Change{}, errBadBody
	}
	if rawExpected, ok := members["expected"]; ok {
		if bytes.Equal(rawExpected, []byte("null")) || json.Unmarshal(rawExpected, &c.Expected) != nil {
			return Change{}, errBadBody
		}
	}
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
	hasProof       bool
	receipts       []Receipt
	hasReceipts    bool
}

func decodeRequest(w http.ResponseWriter, r *http.Request) (request, bool) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bodyLimit))
	if err != nil || !utf8.Valid(data) {
		return request{}, badBody(w)
	}
	top, err := exactObject(data, "changes", "password", "code", "confirm", "confirm_address", "receipts")
	if err != nil {
		return request{}, badBody(w)
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(top["changes"], &entries); err != nil || len(entries) == 0 || len(entries) > maxChanges {
		return request{}, badBody(w)
	}
	var req request
	for member, into := range map[string]*string{"password": &req.password, "code": &req.code, "confirm": &req.confirm, "confirm_address": &req.confirmAddress} {
		raw, ok := top[member]
		if !ok {
			continue
		}
		req.hasProof = true
		if json.Unmarshal(raw, into) != nil {
			return request{}, badBody(w)
		}
	}
	if raw, ok := top["receipts"]; ok {
		req.hasReceipts = true
		var err error
		if req.receipts, err = decodeReceipts(raw); err != nil {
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

func decodeReceipts(raw json.RawMessage) ([]Receipt, error) {
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil || entries == nil || len(entries) > maxChanges {
		return nil, errBadBody
	}
	seen := map[string]bool{}
	out := make([]Receipt, 0, len(entries))
	for _, e := range entries {
		members, err := exactObject(e, "setting", "count", "receipt")
		if err != nil || len(members) != 3 {
			return nil, errBadBody
		}
		for _, m := range members {
			if bytes.Equal(bytes.TrimSpace(m), []byte("null")) {
				return nil, errBadBody
			}
		}
		var r Receipt
		if err := json.Unmarshal(e, &r); err != nil || r.Count < 0 || seen[r.Setting] {
			return nil, errBadBody
		}
		seen[r.Setting] = true
		out = append(out, r)
	}
	return out, nil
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
	guarded, err := s.anyGuarded(r.Context(), req.changes)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	if !guarded {
		list, err := s.ApplyReceipts(r.Context(), u.ID, req.changes, req.receipts)
		if err != nil {
			writeFailure(w, r, err)
			return
		}
		s.writeList(w, r, list)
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
	proof := Proof{Confirm: req.confirm, ConfirmAddress: req.confirmAddress, Request: r, Receipts: req.receipts, Installs: s.changedInstalls(r.Context(), req.changes)}
	for {
		var list List
		var finish func()
		done, err := s.accounts.ReauthenticateOrSignIn(w, r, req.password, req.code, func(ctx context.Context, tx *sql.Tx, user int64) (err error) {
			if proof.SignIn, err = s.accounts.SessionSignIn(ctx, tx, r, user); err != nil {
				return err
			}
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
			s.writeList(w, r, list)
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

func (s *Service) anyGuarded(ctx context.Context, changes []Change) (bool, error) {
	configured, err := s.providersConfigured(ctx, s.db)
	if err != nil {
		return false, err
	}
	for _, c := range changes {
		for _, d := range s.descs {
			if d.Name == c.Name && guardsNow(d, configured) {
				return true, nil
			}
		}
	}
	return false, nil
}

func (s *Service) handleModelRetry(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	if err != nil || !utf8.Valid(data) {
		badBody(w)
		return
	}
	fields, err := exactObject(data, "setting", "model")
	var name, model string
	if err != nil || len(fields) != 2 || json.Unmarshal(fields["setting"], &name) != nil || json.Unmarshal(fields["model"], &model) != nil || (name != "dictation_local" && name != "speech_local") || model == "" || model == "off" {
		badBody(w)
		return
	}
	if !s.take(r.Context()) {
		return
	}
	defer func() { <-s.apply }()
	list, err := s.Settings(r.Context())
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	s.mu.RLock()
	selector := s.selectors[name]
	s.mu.RUnlock()
	for _, setting := range list.Settings {
		if setting.Name != name || setting.Value != model || setting.PendingRestart || selector == nil {
			continue
		}
		for _, info := range setting.Models {
			if info.Model == model && info.State == "failed" {
				tx, err := s.db.BeginTx(r.Context(), nil)
				if err != nil {
					writeFailure(w, r, err)
					return
				}
				defer func() { _ = tx.Rollback() }()
				user, _ := auth.UserFrom(r.Context())
				if err := s.requireOperator(r.Context(), tx, user.ID); err != nil {
					writeFailure(w, r, err)
					return
				}
				var admin bool
				if err := tx.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM memberships WHERE workspace_id = ? AND user_id = ? AND role = ?)`, r.PathValue("workspace"), user.ID, auth.RoleAdmin).Scan(&admin); err != nil {
					writeFailure(w, r, err)
					return
				}
				if !admin {
					writeFailure(w, r, ErrNotOperator)
					return
				}
				selector.WarmLocal()
				if err := tx.Commit(); err != nil {
					writeFailure(w, r, err)
					return
				}
				list, err = s.Settings(r.Context())
				if err != nil {
					writeFailure(w, r, err)
					return
				}
				s.writeList(w, r, list)
				return
			}
		}
	}
	writeRefusal(w, &Error{Setting: name, Kind: KindChanged})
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
	rows, err := s.loadRows(r.Context(), s.db)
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

func (s *Service) handleImpact(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeRequest(w, r)
	if !ok {
		return
	}
	if req.hasProof || req.hasReceipts {
		badBody(w)
		return
	}
	u, _ := auth.UserFrom(r.Context())
	impact, err := s.Impact(r.Context(), u.ID, req.changes)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(impact)
}

func writeFailure(w http.ResponseWriter, r *http.Request, err error) {
	var refused *Error
	var restart *RestartRefusal
	unavailable, isUnavailable := quota.AsAPI(err)
	switch {
	case isUnavailable:
		apierr.WriteError(w, unavailable)
	case errors.Is(err, ErrNotOperator):
		apierr.Write(w, http.StatusForbidden, apierr.CodeOperatorOnly, "only the server's operator can do this")
	case errors.As(err, &restart):
		slog.WarnContext(r.Context(), "server settings: a restart was refused; the server keeps running", "reason", string(restart.Reason), "err", restart.Err)
		apierr.Write(w, http.StatusConflict, apierr.CodeServerRestartRefused, "the server can't restart now and keeps running",
			apierr.Params{"reason": string(restart.Reason)})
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
	case KindChanged:
		if e.Current != nil {
			params["current"] = *e.Current
		}
		apierr.Write(w, http.StatusConflict, apierr.CodeServerSettingChanged, "the setting changed since it was read", params)
	case KindReceipt:
		params["count"] = e.Count
		apierr.Write(w, http.StatusConflict, apierr.CodeServerSettingConfirmationRequired, "the change needs a preview that was confirmed", params)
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

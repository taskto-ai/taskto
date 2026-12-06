package serversettings

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
)

const providersSetting = "sso_providers"

type ProviderInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Issuer       string   `json:"issuer"`
	ClientID     string   `json:"client_id"`
	Scopes       []string `json:"scopes" apitypes:"nonnull"`
	TrustEmail   bool     `json:"trust_email"`
	ClientSecret string   `json:"client_secret"`
	CallbackURL  string   `json:"callback_url"`
	Active       bool     `json:"active"`
}

type ProviderList struct {
	Providers      []ProviderInfo `json:"providers" apitypes:"nonnull"`
	PinnedBy       string         `json:"pinned_by"`
	PublicURLSet   bool           `json:"public_url_set"`
	PendingRestart bool           `json:"pending_restart"`
}

func revisions(rows []auth.SSORow) map[string]string {
	out := map[string]string{}
	for _, r := range rows {
		if r.Usable() {
			out[r.ID] = r.Revision
		}
	}
	return out
}

func (s *Service) pinnedProviders() string {
	if by := s.host.PinnedBy("sso-providers"); by != "" {
		return by
	}
	if s.host.SSOProviders != "" {
		return SourceHost
	}
	return ""
}

func (s *Service) RowProviders(ctx context.Context, cfg config.Config) ([]auth.SSOProvider, error) {
	s.mu.Lock()
	s.runningSSO = map[string]string{}
	s.mu.Unlock()
	if s.pinnedProviders() != "" {
		return nil, nil
	}
	rows, err := s.sso.List(ctx, s.db)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if !r.Usable() {
			slog.WarnContext(ctx, "sso: a provider saved on the screen can't be used and is left out", "provider", r.ID)
		}
	}
	if cfg.PublicURL == "" {
		if len(rows) > 0 {
			slog.WarnContext(ctx, "sso: providers are saved on the screen but public_url isn't set, so none is used")
		}
		return nil, nil
	}
	s.mu.Lock()
	s.runningSSO, s.runningSSOURL = revisions(rows), cfg.PublicURL
	s.mu.Unlock()
	return auth.Usable(rows), nil
}

func (s *Service) Providers(ctx context.Context) (ProviderList, error) {
	rows, err := s.sso.List(ctx, s.db)
	if err != nil {
		return ProviderList{}, err
	}
	saved, err := s.loadRows(ctx, s.db)
	if err != nil {
		return ProviderList{}, err
	}
	publicURL := s.build(saved).cfg.PublicURL
	s.mu.RLock()
	running, runningURL := maps.Clone(s.runningSSO), s.runningSSOURL
	s.mu.RUnlock()
	out := ProviderList{Providers: []ProviderInfo{}, PinnedBy: s.pinnedProviders(), PublicURLSet: publicURL != ""}
	for _, r := range rows {
		info := ProviderInfo{ID: r.ID, Name: r.Name, Issuer: r.Issuer, ClientID: r.ClientID, Scopes: r.Scopes, TrustEmail: r.TrustEmail,
			ClientSecret: r.Secret, Active: out.PinnedBy == "" && r.Usable() && running[r.ID] == r.Revision}
		if info.Scopes == nil {
			info.Scopes = []string{}
		}
		if publicURL != "" {
			info.CallbackURL = publicURL + "/api/sso/" + r.ID + "/callback"
		}
		out.Providers = append(out.Providers, info)
	}
	wanted := map[string]string{}
	if publicURL != "" {
		wanted = revisions(rows)
	}
	out.PendingRestart = out.PinnedBy == "" && (!maps.Equal(wanted, running) || (len(running) > 0 && publicURL != runningURL))
	return out, nil
}

type providerChange struct {
	id     string
	remove bool
	in     auth.SSOInput
}

func (s *Service) ChangeProvider(ctx context.Context, tx *sql.Tx, actor int64, c providerChange) error {
	if err := s.requireOperator(ctx, tx, actor); err != nil {
		return err
	}
	if s.pinnedProviders() != "" {
		return &Error{Setting: providersSetting, Kind: KindPinned}
	}
	var setup int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM workspaces WHERE is_setup = 1`).Scan(&setup); err != nil {
		return err
	}
	rows, err := s.loadRows(ctx, tx)
	if err != nil {
		return err
	}
	before := s.build(rows)
	if !c.remove && before.cfg.PublicURL == "" {
		return &Error{Setting: "public_url", Kind: KindInvalid, Reason: ReasonPublicURL}
	}
	action, details := audit.SSOProviderRemoved, audit.Details{"provider": c.id}
	if c.remove {
		err = s.sso.Delete(ctx, tx, c.id)
	} else {
		var created, replaced bool
		created, replaced, err = s.sso.Put(ctx, tx, actor, c.in)
		action, details = audit.SSOProviderSaved, audit.Details{"provider": c.id, "created": created, "secret_replaced": replaced}
	}
	if err != nil {
		return providerRefusal(err)
	}
	if rows, err = s.loadRows(ctx, tx); err != nil {
		return err
	}
	if after := s.build(rows); after.invalid != nil && before.invalid == nil {
		reason := ReasonCombination
		if c.remove {
			reason = ReasonLastProvider
		}
		return &Error{Setting: providersSetting, Kind: KindInvalid, Reason: reason}
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: setup, Actor: actor, Action: action,
		TargetType: audit.TargetWorkspace, Target: setup, Details: details})
}

func providerRefusal(err error) error {
	var field *auth.SSOFieldError
	switch {
	case errors.As(err, &field):
		return &Error{Setting: providersSetting, Kind: KindInvalid, Reason: ReasonRejected}
	case errors.Is(err, auth.ErrSSOSecretRequired):
		return &Error{Setting: providersSetting, Kind: KindInvalid, Reason: ReasonSecretRequired}
	case errors.Is(err, auth.ErrSSOSecretInvalid):
		return &Error{Setting: providersSetting, Kind: KindInvalid, Reason: ReasonSecretUnusable}
	case errors.Is(err, auth.ErrSSOTooMany):
		return &Error{Setting: providersSetting, Kind: KindInvalid, Reason: ReasonTooBig}
	case errors.Is(err, auth.ErrSSONotFound):
		return &Error{Setting: providersSetting, Kind: KindUnknown}
	}
	return err
}

func (s *Service) handleProviders(w http.ResponseWriter, r *http.Request) {
	list, err := s.Providers(r.Context())
	if err != nil {
		slog.ErrorContext(r.Context(), "server settings: reading the sign-in providers", "err", err)
		apierr.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(list)
}

type providerBody struct {
	input    auth.SSOInput
	password string
	code     string
}

func decodeProviderBody(w http.ResponseWriter, r *http.Request, withProvider bool) (providerBody, bool) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil || !utf8.Valid(data) {
		return providerBody{}, badBody(w)
	}
	members := []string{"password", "code"}
	if withProvider {
		members = append(members, "name", "issuer", "client_id", "client_secret", "scopes", "trust_email")
	}
	top, err := exactObject(data, members...)
	if err != nil {
		return providerBody{}, badBody(w)
	}
	var b providerBody
	targets := map[string]any{"password": &b.password, "code": &b.code, "name": &b.input.Name, "issuer": &b.input.Issuer,
		"client_id": &b.input.ClientID, "client_secret": &b.input.ClientSecret, "scopes": &b.input.Scopes, "trust_email": &b.input.TrustEmail}
	for _, name := range members {
		raw, ok := top[name]
		if !ok || bytes.Equal(raw, []byte("null")) {
			continue
		}
		if json.Unmarshal(raw, targets[name]) != nil {
			return providerBody{}, badBody(w)
		}
	}
	return b, true
}

func (s *Service) handleProviderChange(remove bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, ok := decodeProviderBody(w, r, !remove)
		if !ok {
			return
		}
		b.input.ID = r.PathValue("id")
		select {
		case s.apply <- struct{}{}:
			defer func() { <-s.apply }()
		case <-r.Context().Done():
			return
		}
		done, err := s.accounts.Reauthenticate(w, r, b.password, b.code, func(ctx context.Context, tx *sql.Tx, user int64) error {
			return s.ChangeProvider(ctx, tx, user, providerChange{id: b.input.ID, remove: remove, in: b.input})
		})
		switch {
		case err != nil:
			writeFailure(w, r, err)
		case done:
			s.handleProviders(w, r)
		}
	}
}

func guardsNow(d Descriptor, providers bool) bool {
	return d.Guarded || (d.Name == "public_url" && providers)
}

func (s *Service) providersConfigured(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}) (bool, error) {
	if s.host.SSOProviders != "" {
		return true, nil
	}
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM sso_providers`).Scan(&n)
	return n > 0, err
}

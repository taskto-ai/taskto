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
	"slices"
	"strings"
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
	Revision     string   `json:"revision"`
}

type ProviderList struct {
	Providers      []ProviderInfo `json:"providers" apitypes:"nonnull"`
	PinnedBy       string         `json:"pinned_by"`
	PublicURLSet   bool           `json:"public_url_set"`
	PublicURL      string         `json:"public_url"`
	PendingRestart bool           `json:"pending_restart"`

	PasswordOnlyMembers int `json:"password_only_members"`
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
	return s.bootProviders(rows, cfg), nil
}

func (s *Service) bootProviders(rows []auth.SSORow, cfg config.Config) []auth.SSOProvider {
	if s.pinnedProviders() != "" || cfg.PublicURL == "" {
		return nil
	}
	return auth.Usable(rows)
}

type providerReader interface {
	auth.SSOExecer
}

func (s *Service) passwordOnlyMembers(ctx context.Context, q providerReader, issuers []string) (int, error) {
	if len(issuers) == 0 {
		return 0, nil
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(issuers)), ",")
	args := make([]any, len(issuers))
	for i, issuer := range issuers {
		args[i] = issuer
	}
	var n int
	err := q.QueryRowContext(ctx, `
		SELECT count(*) FROM users u WHERE u.disabled_at IS NULL AND u.password_hash <> '' AND NOT EXISTS (
			SELECT 1 FROM user_identities i WHERE i.user_id = u.id AND i.issuer IN (`+marks+`))`, args...).Scan(&n)
	return n, err
}

func (s *Service) Providers(ctx context.Context) (ProviderList, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ProviderList{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return s.providersIn(ctx, tx)
}

func (s *Service) providersIn(ctx context.Context, q providerReader) (ProviderList, error) {
	rows, err := s.sso.List(ctx, q)
	if err != nil {
		return ProviderList{}, err
	}
	saved, err := s.loadRows(ctx, q)
	if err != nil {
		return ProviderList{}, err
	}
	publicURL := s.build(saved).cfg.PublicURL
	s.mu.RLock()
	running, runningURL := maps.Clone(s.runningSSO), s.runningSSOURL
	s.mu.RUnlock()
	out := ProviderList{Providers: []ProviderInfo{}, PinnedBy: s.pinnedProviders(), PublicURLSet: publicURL != "", PublicURL: publicURL}
	for _, r := range rows {
		info := ProviderInfo{ID: r.ID, Name: r.Name, Issuer: r.Issuer, ClientID: r.ClientID, Scopes: r.Scopes, TrustEmail: r.TrustEmail,
			ClientSecret: r.Secret, Active: out.PinnedBy == "" && r.Usable() && running[r.ID] == r.Revision, Revision: r.Revision}
		if info.Scopes == nil {
			info.Scopes = []string{}
		}
		if publicURL != "" {
			info.CallbackURL = publicURL + "/api/sso/" + r.ID + "/callback"
		}
		out.Providers = append(out.Providers, info)
	}
	out.PendingRestart = out.PinnedBy == "" && providersWait(rows, publicURL, running, runningURL)
	if s.beforeCount != nil {
		s.beforeCount()
	}
	issuers := s.bootIssuers(rows, publicURL)
	if out.PasswordOnlyMembers, err = s.passwordOnlyMembers(ctx, q, issuers); err != nil {
		return ProviderList{}, err
	}
	return out, nil
}

func providersWait(rows []auth.SSORow, publicURL string, running map[string]string, runningURL string) bool {
	wanted := map[string]string{}
	if publicURL != "" {
		wanted = revisions(rows)
	}
	return !maps.Equal(wanted, running) || (len(running) > 0 && publicURL != runningURL)
}

func (s *Service) bootIssuers(rows []auth.SSORow, publicURL string) []string {
	if s.pinnedProviders() != "" {
		if s.accounts == nil {
			return nil
		}
		return s.accounts.RunningIssuers()
	}
	var out []string
	for _, p := range s.bootProviders(rows, config.Config{PublicURL: publicURL}) {
		out = append(out, p.Issuer)
	}
	return out
}

type providerChange struct {
	id       string
	remove   bool
	in       auth.SSOInput
	expected *string
}

func revisionOf(rows []auth.SSORow, id string) string {
	for _, r := range rows {
		if r.ID == id {
			return r.Revision
		}
	}
	return ""
}

func (s *Service) ChangeProvider(ctx context.Context, tx *sql.Tx, actor int64, c providerChange, signIn auth.SignIn) error {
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
	savedRows, err := s.sso.List(ctx, tx)
	if err != nil {
		return err
	}
	if c.expected != nil && *c.expected != revisionOf(savedRows, c.id) {
		return &Error{Setting: providersSetting, Kind: KindChanged}
	}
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
	after := s.build(rows)
	if (after.invalid != nil && before.invalid == nil) || (before.cfg.DisablePasswordLogin && !after.cfg.DisablePasswordLogin) {
		reason := ReasonCombination
		if c.remove {
			reason = ReasonLastProvider
		}
		return &Error{Setting: providersSetting, Kind: KindInvalid, Reason: reason}
	}
	passwordless, err := s.passwordless(ctx, tx, actor)
	if err != nil {
		return err
	}
	changedRows, err := s.sso.List(ctx, tx)
	if err != nil {
		return err
	}
	if (after.cfg.DisablePasswordLogin || passwordless) && !sameRoutes(s.bootProviders(savedRows, before.cfg), s.bootProviders(changedRows, after.cfg)) {
		if err := s.keepsRoute(ctx, tx, actor, signIn, after.cfg, providersSetting); err != nil {
			return err
		}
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
	revision *string
}

func decodeProviderBody(w http.ResponseWriter, r *http.Request, withProvider bool) (providerBody, bool) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil || !utf8.Valid(data) {
		return providerBody{}, badBody(w)
	}
	members := []string{"password", "code", "revision"}
	if withProvider {
		members = append(members, "name", "issuer", "client_id", "client_secret", "scopes", "trust_email")
	}
	top, err := exactObject(data, members...)
	if err != nil {
		return providerBody{}, badBody(w)
	}
	var b providerBody
	if raw, ok := top["revision"]; ok && bytes.Equal(raw, []byte("null")) {
		return providerBody{}, badBody(w)
	}
	targets := map[string]any{"revision": &b.revision, "password": &b.password, "code": &b.code, "name": &b.input.Name, "issuer": &b.input.Issuer,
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
		var list ProviderList
		done, err := s.accounts.ReauthenticateOrSignIn(w, r, b.password, b.code, func(ctx context.Context, tx *sql.Tx, user int64) error {
			signIn, err := s.accounts.SessionSignIn(ctx, tx, r, user)
			if err != nil {
				return err
			}
			if err := s.ChangeProvider(ctx, tx, user, providerChange{id: b.input.ID, remove: remove, in: b.input, expected: b.revision}, signIn); err != nil {
				return err
			}
			list, err = s.providersIn(ctx, tx)
			return err
		})
		switch {
		case err != nil:
			writeFailure(w, r, err)
		case done:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(list)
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

func (s *Service) passwordless(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, actor int64) (bool, error) {
	var hash string
	if err := q.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, actor).Scan(&hash); err != nil {
		return false, err
	}
	return hash == "", nil
}

func (s *Service) keepsRoute(ctx context.Context, tx *sql.Tx, actor int64, signIn auth.SignIn, cfg config.Config, setting string) error {
	if s.accounts == nil {
		return &Error{Setting: setting, Kind: KindInvalid, Reason: ReasonProviderSignIn}
	}
	rows, err := s.sso.List(ctx, tx)
	if err != nil {
		return err
	}
	ok, err := s.accounts.SignInSurvives(ctx, tx, actor, signIn, s.bootProviders(rows, cfg), cfg.PublicURL)
	if err != nil {
		return err
	}
	if !ok {
		return &Error{Setting: setting, Kind: KindInvalid, Reason: ReasonProviderSignIn}
	}
	return nil
}

func sameRoutes(a, b []auth.SSOProvider) bool {
	return slices.EqualFunc(a, b, func(x, y auth.SSOProvider) bool {
		xs, ys := slices.Clone(x.Scopes), slices.Clone(y.Scopes)
		slices.Sort(xs)
		slices.Sort(ys)
		return x.ID == y.ID && x.Issuer == y.Issuer && x.ClientID == y.ClientID && x.ClientSecret == y.ClientSecret &&
			x.TrustEmail == y.TrustEmail && x.Screen == y.Screen && slices.Equal(slices.Compact(xs), slices.Compact(ys))
	})
}

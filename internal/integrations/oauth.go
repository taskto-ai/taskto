package integrations

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/text/language"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

const (
	oauthCallbackPath = "/oauth/callback"
	oauthCookieName   = "taskto_oauth"
	oauthPendingTTL   = 10 * time.Minute
	oauthPendingMax   = 1024
)

var (
	errOAuthURL     = apierr.New(http.StatusConflict, apierr.CodeIntegrationOAuthNeedsPublicURL, "OAuth requires an HTTPS public server URL")
	errOAuthState   = apierr.New(http.StatusBadRequest, apierr.CodeIntegrationOAuthState, "this connection attempt expired or is invalid")
	errOAuthRefused = apierr.New(http.StatusBadGateway, apierr.CodeIntegrationOAuthRefused, "the provider did not connect this account")
)

type consentProvider interface {
	OAuthProvider
	scopes() []string
	grantedScopes(*oauth2.Token) ([]string, error)
	authOptions(settings map[string]string) []oauth2.AuthCodeOption
	account(context.Context, *Client, map[string]string, *oauth2.Token) (subject, label string, err error)
}

type ConnectStart struct {
	URL string `json:"url"`
}

type connectActor struct {
	workspace, integration, user, session int64
}

func (a connectActor) sameConnection(b connectActor) bool {
	return a.workspace == b.workspace && a.integration == b.integration && a.user == b.user
}

type pendingConnection struct {
	actor      connectActor
	verifier   string
	revision   [sha256.Size]byte
	expires    time.Time
	exchanging bool
}

type pendingConnections struct {
	mu     sync.Mutex
	states map[string]pendingConnection
}

func (p *pendingConnections) put(now time.Time, state string, entry pendingConnection) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	// A connection can have one provider exchange in progress, including across browser logins.
	for _, old := range p.states {
		if old.exchanging && old.actor.sameConnection(entry.actor) {
			return false
		}
	}
	for key, old := range p.states {
		if !old.exchanging && (!now.Before(old.expires) || old.actor.session == entry.actor.session || old.actor.sameConnection(entry.actor)) {
			delete(p.states, key)
		}
	}
	if len(p.states) >= oauthPendingMax {
		return false
	}
	if p.states == nil {
		p.states = make(map[string]pendingConnection)
	}
	p.states[state] = entry
	return true
}

func (p *pendingConnections) match(now time.Time, state string, user, session int64, consume bool) (pendingConnection, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.states[state]
	if !ok || entry.exchanging || entry.actor.user != user || entry.actor.session != session || !now.Before(entry.expires) {
		return pendingConnection{}, false
	}
	if consume {
		entry.exchanging = true
		p.states[state] = entry
	}
	return entry, true
}

func (p *pendingConnections) finish(state string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.states, state)
}

type oauthClient struct {
	provider consentProvider
	settings map[string]string
	secret   Secret
	revision [sha256.Size]byte
}

func (s *Service) connectionClient(ctx context.Context, tx *sql.Tx, actor connectActor) (oauthClient, error) {
	rec, err := s.store.get(ctx, tx, actor.workspace, actor.integration)
	if err != nil {
		return oauthClient{}, err
	}
	provider, ok := Lookup(rec.Provider).(consentProvider)
	if !ok || rec.Disabled || !oauthEndpointsOwned(provider, rec.Settings) {
		return oauthClient{}, errNotFound
	}
	readable := false
	for _, id := range rec.Spaces {
		sp, err := s.spaces.CheckTx(ctx, tx, actor.user, id)
		if errors.Is(err, access.ErrNotFound) {
			continue
		}
		if err != nil {
			return oauthClient{}, err
		}
		if sp.WorkspaceID == actor.workspace {
			readable = true
			break
		}
	}
	if !readable {
		return oauthClient{}, errNotFound
	}
	var login string
	err = tx.QueryRowContext(ctx, `SELECT token_hash FROM sessions WHERE id = ? AND user_id = ? AND expires_at > ?`,
		actor.session, actor.user, s.store.stamp(s.now())).Scan(&login)
	if errors.Is(err, sql.ErrNoRows) {
		return oauthClient{}, errOAuthState
	}
	if err != nil {
		return oauthClient{}, err
	}
	var sealed []byte
	err = tx.QueryRowContext(ctx, `SELECT sealed FROM integration_secrets WHERE integration_id = ? AND name = ?`,
		actor.integration, SecretClientSecret).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return oauthClient{}, errOAuthRefused
	}
	if err != nil {
		return oauthClient{}, err
	}
	secret, err := s.store.key.Open(sealed, rec.sealRef(actor.workspace).ad(SecretClientSecret))
	if err != nil {
		return oauthClient{}, errOAuthRefused
	}
	var existing int64
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(id),0) FROM integration_connections WHERE integration_id=? AND user_id=?", actor.integration, actor.user).Scan(&existing); err != nil {
		return oauthClient{}, err
	}
	snapshot, err := json.Marshal(struct {
		Existing                   int64
		PublicID, UpdatedAt, Login string
		Settings                   map[string]string
		Ciphertext                 []byte
	}{existing, rec.publicID, rec.UpdatedAt, login, rec.Settings, sealed})
	if err != nil {
		return oauthClient{}, err
	}
	return oauthClient{provider: provider, settings: rec.Settings, secret: Secret(secret), revision: sha256.Sum256(snapshot)}, nil
}

func (s *Service) oauthRedirect() (string, bool) {
	base, err := url.Parse(s.publicURL)
	if err != nil || base.Scheme != "https" || base.Host == "" ||
		base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return "", false
	}
	return strings.TrimRight(base.String(), "/") + oauthCallbackPath, true
}

func (c oauthClient) config(redirect string) oauth2.Config {
	return oauth2.Config{
		ClientID: c.settings[SettingClientID], ClientSecret: c.secret.Reveal(), RedirectURL: redirect,
		Scopes:   c.provider.scopes(),
		Endpoint: oauth2.Endpoint{AuthURL: c.provider.AuthURL(c.settings), TokenURL: c.provider.TokenURL(c.settings), AuthStyle: oauth2.AuthStyleInParams},
	}
}

func oauthCookie(state string) *http.Cookie {
	return &http.Cookie{ // #nosec G124 -- The HTTPS-only provider callback requires SameSite=Lax.
		Name: oauthCookieName, Value: state, MaxAge: int(oauthPendingTTL / time.Second), Path: oauthCallbackPath,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	}
}

func (s *Service) startConnection(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	w.Header().Set("Cache-Control", "no-store")
	if _, bearer := auth.BearerToken(r); bearer {
		apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "connect with a browser session")
		return
	}
	redirect, ok := s.oauthRedirect()
	if !ok {
		fail(w, r, errOAuthURL)
		return
	}
	session, ok, err := accounts.SessionID(r)
	if err != nil {
		fail(w, r, err)
		return
	}
	if !ok {
		fail(w, r, errOAuthState)
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("integration"), 10, 64)
	actor := connectActor{workspace: workspaceOf(r), integration: id, user: actorOf(r), session: session}
	var client oauthClient
	if err = s.store.read(r.Context(), func(tx *sql.Tx) error {
		client, err = s.connectionClient(r.Context(), tx, actor)
		return err
	}); err != nil {
		fail(w, r, err)
		return
	}
	state, verifier := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	now := s.now()
	if !s.oauthPending.put(now, state, pendingConnection{actor: actor, verifier: verifier, revision: client.revision, expires: now.Add(oauthPendingTTL)}) {
		apierr.Write(w, http.StatusTooManyRequests, apierr.CodeIntegrationOAuthState, "a connection attempt is already in progress or the server is busy; try again")
		return
	}
	cfg := client.config(redirect)
	opts := append(client.provider.authOptions(client.settings), oauth2.S256ChallengeOption(verifier))
	http.SetCookie(w, oauthCookie(state))
	writeJSON(w, http.StatusOK, ConnectStart{URL: cfg.AuthCodeURL(state, opts...)})
}

var oauthCrossOrigin = http.NewCrossOriginProtection()

var oauthPage = template.Must(template.New("oauth").Parse(`<!doctype html>
<html lang="{{.Lang}}"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title><main><h1>{{.Title}}</h1>
{{if .Code}}<form method="post" action="/oauth/callback">
<input type="hidden" name="code" value="{{.Code}}">
<input type="hidden" name="state" value="{{.State}}">
<button type="submit">{{.Button}}</button></form>
{{else}}<p><a href="{{.Home}}">{{.Button}}</a></p>{{end}}
</main></html>`))

func (s *Service) oauthCallback(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	finish := r.Method == http.MethodPost
	values := r.URL.Query()
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		if oauthCrossOrigin.Check(r) != nil {
			apierr.Write(w, http.StatusForbidden, apierr.CodeCrossOrigin, "cross-origin request refused")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if err := r.ParseForm(); err != nil {
			fail(w, r, errOAuthState)
			return
		}
		values = r.PostForm
	default:
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	state, code := values.Get("state"), values.Get("code")
	cookie, err := r.Cookie(oauthCookieName)
	if err != nil || state == "" || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(state)) != 1 {
		fail(w, r, errOAuthState)
		return
	}
	user, ok, err := accounts.PublicationUser(r)
	if err != nil || !ok {
		fail(w, r, errOAuthState)
		return
	}
	session, ok, err := accounts.SessionID(r)
	if err != nil || !ok {
		fail(w, r, errOAuthState)
		return
	}
	pending, ok := s.oauthPending.match(s.now(), state, user.ID, session, finish)
	if !ok {
		fail(w, r, errOAuthState)
		return
	}
	if finish {
		defer s.oauthPending.finish(state)
	}
	if code == "" || len(code) > 4096 || values.Has("error") {
		fail(w, r, errOAuthRefused)
		return
	}

	page := struct{ Lang, Title, Button, Code, State, Home string }{
		Lang: "en", Title: "Connect account", Button: "Finish connecting", Code: code, State: state,
	}
	locale, _ := accounts.UserLocale(r.Context(), user.ID)
	if _, index := language.MatchStrings(oauthLanguages, locale, r.Header.Get("Accept-Language")); index == 1 {
		page.Lang, page.Title, page.Button = "pt-BR", "Conectar conta", "Concluir conexão"
	}
	if finish {
		if err := s.exchangeConnection(r.Context(), pending, code); err != nil {
			fail(w, r, err)
			return
		}
		page.Code, page.State = "", ""
		page.Home = "/w/" + strconv.FormatInt(pending.actor.workspace, 10) + "/home"
		page.Title, page.Button = "Account connected", "Return to workspace"
		if page.Lang == "pt-BR" {
			page.Title, page.Button = "Conta conectada", "Voltar ao espaço de trabalho"
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = oauthPage.Execute(w, page)
}

var oauthLanguages = language.NewMatcher([]language.Tag{language.English, language.BrazilianPortuguese})

func (s *Service) exchangeConnection(ctx context.Context, pending pendingConnection, code string) error {
	actor := pending.actor
	var client oauthClient
	if err := s.store.read(ctx, func(tx *sql.Tx) error {
		var err error
		client, err = s.connectionClient(ctx, tx, actor)
		return err
	}); err != nil {
		return err
	}
	redirect, ok := s.oauthRedirect()
	if !ok || client.revision != pending.revision {
		return errOAuthState
	}
	cfg := client.config(redirect)
	guarded := s.Client(client.provider, client.settings, s.clientOpts...)
	if guarded.testHost != "" {
		tokenURL, _ := url.Parse(cfg.Endpoint.TokenURL)
		cfg.Endpoint.TokenURL = guarded.BaseURL(tokenURL.Hostname()) + tokenURL.EscapedPath()
	}
	hc := &http.Client{Transport: transport{guarded}}
	token, err := cfg.Exchange(context.WithValue(ctx, oauth2.HTTPClient, hc), code, oauth2.VerifierOption(pending.verifier))
	if err != nil || token.AccessToken == "" || token.RefreshToken == "" {
		return errOAuthRefused
	}
	scopes, err := client.provider.grantedScopes(token)
	if err != nil {
		return errOAuthRefused
	}
	subject, label, err := client.provider.account(ctx, guarded, client.settings, token)
	if err != nil {
		return errOAuthRefused
	}
	return s.store.write(audit.WithActor(ctx, actor.user), func(tx *sql.Tx) error {
		fresh, err := s.connectionClient(ctx, tx, actor)
		if err != nil {
			return err
		}
		if fresh.revision != pending.revision {
			return errOAuthState
		}
		if _, err := s.store.saveConnection(ctx, tx, actor.workspace, actor.integration, actor.user, newConnection{
			subject: subject, label: label, scopes: scopes, token: token,
		}); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{
			Workspace: actor.workspace, Actor: actor.user, Action: audit.IntegrationConnectionCreated, TargetType: audit.TargetIntegration, Target: actor.integration,
			Details: audit.Details{"provider": client.provider.ID(), "integration_id": actor.integration},
		})
	})
}

func (s *Service) disconnect(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := integrationID(w, r)
		if !ok {
			return
		}
		workspace := workspaceOf(r)
		done, err := a.InSession(w, r, func(ctx context.Context, tx *sql.Tx, user int64) error {
			var provider string
			err := tx.QueryRowContext(ctx, `DELETE FROM integration_connections WHERE user_id=? AND integration_id=? AND EXISTS (SELECT 1 FROM integrations WHERE id=? AND workspace_id=?) RETURNING (SELECT provider FROM integrations WHERE id=?)`, user, id, id, workspace, id).Scan(&provider)
			if errors.Is(err, sql.ErrNoRows) {
				return errConnectionNotFound
			}
			if err != nil {
				return err
			}
			return audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: user, Action: audit.IntegrationConnectionRemoved, TargetType: audit.TargetIntegration, Target: id, Details: audit.Details{"provider": provider, "integration_id": id}})
		})
		if err != nil {
			fail(w, r, err)
			return
		}
		if done {
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

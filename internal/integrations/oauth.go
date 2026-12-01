package integrations

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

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
	errOAuthURL     = apierr.New(http.StatusConflict, apierr.CodeIntegrationOAuthNeedsPublicURL, "OAuth requires a public server URL")
	errOAuthState   = apierr.New(http.StatusBadRequest, apierr.CodeIntegrationOAuthState, "this connection attempt expired or is invalid")
	errOAuthRefused = apierr.New(http.StatusBadGateway, apierr.CodeIntegrationOAuthRefused, "the provider did not connect this account")
)

type consentProvider interface {
	OAuthProvider
	scopes() []string
	authOptions(settings map[string]string) []oauth2.AuthCodeOption
	account(context.Context, *Client, map[string]string, *oauth2.Token) (subject, label string, err error)
}

type ConnectStart struct {
	URL string `json:"url"`
}

type connectActor struct {
	workspace, integration, user, session int64
}

type pendingConnection struct {
	actor    connectActor
	verifier string
	revision [sha256.Size]byte
	expires  time.Time
}

type pendingConnections struct {
	mu     sync.Mutex
	states map[string]pendingConnection
}

func (p *pendingConnections) put(now time.Time, state string, entry pendingConnection) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, old := range p.states {
		if !now.Before(old.expires) || old.actor.session == entry.actor.session {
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

func (p *pendingConnections) take(now time.Time, state string, user, session int64) (pendingConnection, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.states[state]
	if !ok || entry.actor.user != user || entry.actor.session != session {
		return pendingConnection{}, false
	}
	delete(p.states, state)
	return entry, now.Before(entry.expires)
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
		if sp.WorkspaceID == actor.workspace && sp.ArchivedAt == nil {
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
	snapshot, err := json.Marshal(struct {
		PublicID, UpdatedAt, Login string
		Settings                   map[string]string
		Ciphertext                 []byte
	}{rec.publicID, rec.UpdatedAt, login, rec.Settings, sealed})
	if err != nil {
		return oauthClient{}, err
	}
	return oauthClient{provider: provider, settings: rec.Settings, secret: Secret(secret), revision: sha256.Sum256(snapshot)}, nil
}

func (s *Service) oauthRedirect() (string, bool) {
	base, err := url.Parse(s.publicURL)
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" ||
		base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return "", false
	}
	if base.Scheme == "http" && base.Hostname() != "localhost" && !net.ParseIP(base.Hostname()).IsLoopback() {
		return "", false
	}
	return strings.TrimRight(base.String(), "/") + oauthCallbackPath, true
}

func (c oauthClient) config(redirect string) oauth2.Config {
	return oauth2.Config{
		ClientID: c.settings[SettingClientID], ClientSecret: c.secret.Reveal(), RedirectURL: redirect,
		Scopes:   c.provider.scopes(),
		Endpoint: oauth2.Endpoint{AuthURL: c.provider.AuthURL(), TokenURL: c.provider.TokenURL(), AuthStyle: oauth2.AuthStyleInParams},
	}
}

func (s *Service) oauthCookie(state string, age int) *http.Cookie {
	cookie := &http.Cookie{ // #nosec G124 -- The provider callback needs Lax. HTTP is allowed only on loopback.
		Name: oauthCookieName, Value: state, MaxAge: age, Path: oauthCallbackPath,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	}
	// oauthRedirect accepts plain HTTP only on loopback for development.
	if strings.HasPrefix(s.publicURL, "http://") {
		cookie.Secure = false
	}
	return cookie
}

func (s *Service) startConnection(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	w.Header().Set("Cache-Control", "no-store")
	if _, bearer := auth.BearerToken(r); bearer {
		writeError(w, http.StatusForbidden, apierr.CodeTokenRefused, "connect with a browser session")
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
	if !s.oauthPending.put(now, state, pendingConnection{actor, verifier, client.revision, now.Add(oauthPendingTTL)}) {
		writeError(w, http.StatusTooManyRequests, apierr.CodeIntegrationOAuthState, "too many pending connection attempts")
		return
	}
	cfg := client.config(redirect)
	opts := append(client.provider.authOptions(client.settings), oauth2.S256ChallengeOption(verifier))
	http.SetCookie(w, s.oauthCookie(state, int(oauthPendingTTL/time.Second)))
	writeJSON(w, http.StatusOK, ConnectStart{URL: cfg.AuthCodeURL(state, opts...)})
}

func (s *Service) finishConnection(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	state := r.URL.Query().Get("state")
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
	pending, ok := s.oauthPending.take(s.now(), state, user.ID, session)
	if !ok {
		fail(w, r, errOAuthState)
		return
	}
	http.SetCookie(w, s.oauthCookie("", -1))
	code := r.URL.Query().Get("code")
	if code == "" || len(code) > 4096 || r.URL.Query().Has("error") {
		fail(w, r, errOAuthRefused)
		return
	}
	if err := s.exchangeConnection(r.Context(), pending, code); err != nil {
		fail(w, r, err)
		return
	}
	actor := pending.actor
	http.Redirect(w, r, "/w/"+strconv.FormatInt(actor.workspace, 10)+"/settings/connections?connected="+strconv.FormatInt(actor.integration, 10), http.StatusSeeOther)
}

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
			subject: subject, label: label, scopes: cfg.Scopes, token: token,
		}); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{
			Actor: actor.user, Action: audit.IntegrationConnectionCreated, TargetType: audit.TargetIntegration, Target: actor.integration,
			Details: audit.Details{"provider": client.provider.ID(), "integration_id": actor.integration},
		})
	})
}

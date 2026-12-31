package integrations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/oauthbrokerclient"
)

var (
	errConnectionNotFound = apierr.New(http.StatusNotFound, apierr.CodeIntegrationConnectionNotFound, "this connection doesn't exist")
	errConnectionExpired  = apierr.New(http.StatusConflict, apierr.CodeIntegrationConnectionExpired,
		"the provider no longer accepts this connection: connect the account again")
	errConnectionRefused     = apierr.New(http.StatusBadGateway, apierr.CodeIntegrationProviderRefused, "the provider refused to renew the connection")
	errConnectionUnreachable = apierr.New(http.StatusBadGateway, apierr.CodeIntegrationProviderUnreachable, "the provider couldn't be reached")
)

const (
	connectionActive        = "active"
	connectionRefreshFailed = "refresh_failed"
	sealedTokens            = "tokens"
	tokenSkew               = 30 * time.Second
	invalidGrant            = "invalid_grant"
)

type sealedToken struct {
	Access  string `json:"access"`
	Refresh string `json:"refresh,omitempty"`
	Type    string `json:"type,omitempty"`
	Managed bool   `json:"managed,omitempty"`
	Broker  string `json:"broker,omitempty"`
}

func (r sealRef) connectionAD(user, connection int64) []byte {
	return []byte("taskto integration connection:" + strconv.FormatInt(r.workspace, 10) + ":" + r.publicID + ":" +
		strconv.FormatInt(r.id, 10) + ":" + strconv.FormatInt(user, 10) + ":" + strconv.FormatInt(connection, 10) + ":" + sealedTokens)
}

type newConnection struct {
	managed bool
	broker  string
	subject string
	label   string
	scopes  []string
	token   *oauth2.Token
}

type connection struct {
	id       int64
	ref      sealRef
	provider OAuthProvider
	settings map[string]string
	state    string
	sealed   []byte
	expires  string
	label    string
	scopes   string
}

func (s *Store) sealTokens(ref sealRef, user, connection int64, t *oauth2.Token, managed bool, broker string) ([]byte, error) {
	raw, err := json.Marshal(sealedToken{Access: t.AccessToken, Refresh: t.RefreshToken, Type: t.TokenType, Managed: managed, Broker: broker})
	if err != nil {
		return nil, err
	}
	return s.key.Seal(raw, ref.connectionAD(user, connection))
}

func (s *Store) expiryOf(t *oauth2.Token) any {
	if t.Expiry.IsZero() {
		return nil
	}
	return s.stamp(t.Expiry)
}

func (s *Store) memberCanConnect(ctx context.Context, q querier, workspace, user int64) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE m.workspace_id = ? AND m.user_id = ? AND u.disabled_at IS NULL)`, workspace, user).Scan(&ok)
	return ok, err
}

func (s *Store) saveConnection(ctx context.Context, tx *sql.Tx, workspace, integration, user int64, c newConnection) (int64, error) {
	if c.token == nil || c.token.AccessToken == "" {
		return 0, errConnectionNotFound
	}
	rec, err := s.get(ctx, tx, workspace, integration)
	if errors.Is(err, errNotFound) {
		return 0, errConnectionNotFound
	}
	if err != nil {
		return 0, err
	}
	if _, oauth := Lookup(rec.Provider).(OAuthProvider); !oauth || rec.Disabled {
		return 0, errConnectionNotFound
	}
	ok, err := s.memberCanConnect(ctx, tx, workspace, user)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, errConnectionNotFound
	}
	scopes, err := json.Marshal(append([]string{}, c.scopes...))
	if err != nil {
		return 0, err
	}
	now := s.stamp(s.now())
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO integration_connections (integration_id, user_id, subject, label, scopes, state, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'active', ?, ?)
		ON CONFLICT (integration_id, user_id) DO UPDATE SET subject = excluded.subject, label = excluded.label,
			scopes = excluded.scopes, state = 'active', updated_at = excluded.updated_at
		RETURNING id`, integration, user, c.subject, c.label, string(scopes), now, now).Scan(&id); err != nil {
		return 0, err
	}
	sealed, err := s.sealTokens(rec.sealRef(workspace), user, id, c.token, c.managed, c.broker)
	if err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO integration_connection_tokens (connection_id, sealed, expires_at) VALUES (?, ?, ?)
		ON CONFLICT (connection_id) DO UPDATE SET sealed = excluded.sealed, expires_at = excluded.expires_at`,
		id, sealed, s.expiryOf(c.token))
	return id, err
}

func (s *Store) connectionOf(ctx context.Context, q querier, workspace, integration, user int64) (connection, error) {
	var c connection
	var provider, settings string
	err := q.QueryRowContext(ctx, `SELECT c.id, i.id, i.public_id, i.provider, i.settings, c.state, t.sealed, coalesce(t.expires_at, ''), c.label, c.scopes
		FROM integration_connections c
		JOIN integration_connection_tokens t ON t.connection_id = c.id
		JOIN integrations i ON i.id = c.integration_id
		JOIN memberships m ON m.workspace_id = i.workspace_id AND m.user_id = c.user_id
		JOIN users u ON u.id = c.user_id
		WHERE i.id = ? AND i.workspace_id = ? AND c.user_id = ? AND i.disabled_at IS NULL AND u.disabled_at IS NULL`,
		integration, workspace, user).Scan(&c.id, &c.ref.id, &c.ref.publicID, &provider, &settings, &c.state, &c.sealed, &c.expires, &c.label, &c.scopes)
	if errors.Is(err, sql.ErrNoRows) {
		return connection{}, errConnectionNotFound
	}
	if err != nil {
		return connection{}, err
	}
	p, ok := Lookup(provider).(OAuthProvider)
	if !ok {
		return connection{}, errConnectionNotFound
	}
	if err := json.Unmarshal([]byte(settings), &c.settings); err != nil {
		return connection{}, err
	}
	c.ref.workspace, c.provider = workspace, p
	return c, nil
}

func (s *Store) openTokens(c connection, user int64) (sealedToken, error) {
	plain, err := s.key.Open(c.sealed, c.ref.connectionAD(user, c.id))
	if err != nil {
		return sealedToken{}, errConnectionExpired
	}
	var t sealedToken
	if err := json.Unmarshal(plain, &t); err != nil || t.Access == "" {
		return sealedToken{}, errConnectionExpired
	}
	return t, nil
}

func (s *Store) replaceTokens(ctx context.Context, c connection, user int64, replaced []byte, t *oauth2.Token, managed bool, broker string) ([]byte, error) {
	sealed, err := s.sealTokens(c.ref, user, c.id, t, managed, broker)
	if err != nil {
		return nil, err
	}
	if err := s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE integration_connection_tokens SET sealed = ?, expires_at = ?
			WHERE connection_id = ? AND sealed = ?
			AND (? = 0 OR EXISTS (SELECT 1 FROM integration_connections c
				JOIN integrations i ON i.id = c.integration_id
				JOIN memberships m ON m.workspace_id = i.workspace_id AND m.user_id = c.user_id
				JOIN users u ON u.id = c.user_id
				WHERE c.id = integration_connection_tokens.connection_id AND i.disabled_at IS NULL AND u.disabled_at IS NULL))`,
			sealed, s.expiryOf(t), c.id, replaced, managed)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return errConnectionNotFound
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return sealed, nil
}

func (s *Store) markRefreshFailed(ctx context.Context, c connection, user int64, replaced []byte, requireUsable bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE integration_connections SET state = 'refresh_failed', updated_at = ?
			WHERE id = ? AND integration_id = ? AND user_id = ? AND state = 'active'
			AND EXISTS (SELECT 1 FROM integration_connection_tokens t WHERE t.connection_id = integration_connections.id AND t.sealed = ?)
			AND (? = 0 OR EXISTS (SELECT 1 FROM integrations i
				JOIN memberships m ON m.workspace_id = i.workspace_id AND m.user_id = integration_connections.user_id
				JOIN users u ON u.id = integration_connections.user_id
				WHERE i.id = integration_connections.integration_id AND i.disabled_at IS NULL AND u.disabled_at IS NULL))`,
			s.stamp(s.now()), c.id, c.ref.id, user, replaced, requireUsable)
		return err
	})
}

func (s *Store) dropConnections(ctx context.Context, tx *sql.Tx, integration int64) (int64, error) {
	res, err := tx.ExecContext(ctx, `DELETE FROM integration_connections WHERE integration_id = ?`, integration)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

type connectionLocks struct {
	mu    sync.Mutex
	locks map[int64]chan struct{}
}

func (l *connectionLocks) lock(ctx context.Context, id int64) (func(), error) {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = map[int64]chan struct{}{}
	}
	ch := l.locks[id]
	if ch == nil {
		ch = make(chan struct{}, 1)
		l.locks[id] = ch
	}
	l.mu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type connectionSource struct {
	svc                          *Service
	ctx                          context.Context
	workspace, integration, user int64
	id                           int64
}

func (s *Service) TokenFor(ctx context.Context, workspace, integration, user int64) (oauth2.TokenSource, error) {
	src, err := s.connectionTokenSource(ctx, workspace, integration, user)
	if err != nil {
		return nil, err
	}
	return src, nil
}

func (s *Service) connectionTokenSource(ctx context.Context, workspace, integration, user int64) (*connectionSource, error) {
	c, err := s.store.connectionOf(ctx, s.store.db, workspace, integration, user)
	if err != nil {
		return nil, err
	}
	return &connectionSource{svc: s, ctx: ctx, workspace: workspace, integration: integration, user: user, id: c.id}, nil
}

func (src *connectionSource) Token() (*oauth2.Token, error) {
	token, _, err := src.tokenWithSeal()
	return token, err
}

func (src *connectionSource) tokenWithSeal() (*oauth2.Token, []byte, error) {
	s, ctx := src.svc, src.ctx
	unlock, err := s.connLocks.lock(ctx, src.id)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	c, err := s.store.connectionOf(ctx, s.store.db, src.workspace, src.integration, src.user)
	if err != nil {
		return nil, nil, err
	}
	if c.id != src.id {
		return nil, nil, errConnectionNotFound
	}
	tok, held, err := s.store.storedOAuthToken(c, src.user)
	if err != nil {
		return nil, nil, err
	}
	if tok.Expiry.IsZero() || tok.Expiry.After(s.now().Add(tokenSkew)) {
		return tok, c.sealed, nil
	}
	return s.renew(ctx, c, src.user, tok, held)
}

func (s *Service) renew(ctx context.Context, c connection, user int64, tok *oauth2.Token, held sealedToken) (*oauth2.Token, []byte, error) {
	if held.Managed {
		if !s.managedRenewable(held) {
			return nil, nil, errConnectionExpired
		}
		return s.refreshManaged(ctx, c, user, held)
	}
	if tok.RefreshToken == "" {
		return nil, nil, s.refreshFailed(ctx, c, user, false)
	}
	return s.refresh(ctx, c, user, tok)
}

func (s *Store) storedOAuthToken(c connection, user int64) (*oauth2.Token, sealedToken, error) {
	if c.state != connectionActive {
		return nil, sealedToken{}, errConnectionExpired
	}
	held, err := s.openTokens(c, user)
	if err != nil {
		return nil, sealedToken{}, err
	}
	tok := &oauth2.Token{AccessToken: held.Access, RefreshToken: held.Refresh, TokenType: held.Type}
	if c.expires != "" {
		if tok.Expiry, err = time.Parse(timeFormat, c.expires); err != nil {
			return nil, sealedToken{}, errConnectionExpired
		}
	}
	return tok, held, nil
}

func (s *Service) managedRenewable(held sealedToken) bool {
	return s.managedRefresher != nil && held.Refresh != "" && held.Broker != "" && held.Broker == s.managedRefresher.Origin()
}

func (s *Service) refreshFailed(ctx context.Context, c connection, user int64, requireUsable bool) error {
	if err := s.store.markRefreshFailed(ctx, c, user, c.sealed, requireUsable); err != nil {
		return err
	}
	return errConnectionExpired
}

type transport struct{ c *Client }

func (t transport) RoundTrip(req *http.Request) (*http.Response, error) { return t.c.Do(req) }

func (s *Service) refresh(ctx context.Context, c connection, user int64, old *oauth2.Token) (*oauth2.Token, []byte, error) {
	creds, err := s.store.credentials(ctx, c.ref.workspace, c.ref.id)
	if err != nil {
		return nil, nil, err
	}
	cfg := oauth2.Config{
		ClientID: creds.Settings[SettingClientID], ClientSecret: creds.ClientSecret.Reveal(),
		Endpoint: oauth2.Endpoint{TokenURL: c.provider.TokenURL(c.settings), AuthStyle: oauth2.AuthStyleInParams},
	}
	guarded := s.Client(c.provider, creds.Settings, s.clientOpts...)
	if guarded.testHost != "" {
		u, err := url.Parse(cfg.Endpoint.TokenURL)
		if err != nil {
			return nil, nil, errConnectionRefused
		}
		cfg.Endpoint.TokenURL = guarded.BaseURL(u.Hostname()) + u.EscapedPath()
	}
	hc := &http.Client{Transport: transport{guarded}}
	fresh, err := cfg.TokenSource(context.WithValue(ctx, oauth2.HTTPClient, hc), &oauth2.Token{RefreshToken: old.RefreshToken}).Token()
	if err != nil {
		var re *oauth2.RetrieveError
		switch {
		case errors.As(err, &re) && re.ErrorCode == invalidGrant:
			if s.afterRefresh != nil {
				s.afterRefresh()
			}
			return nil, nil, s.refreshFailed(context.WithoutCancel(ctx), c, user, false)
		case errors.As(err, &re):
			return nil, nil, errConnectionRefused
		}
		return nil, nil, errConnectionUnreachable
	}
	if p, ok := c.provider.(interface {
		readScope() string
		grantedScopes(*oauth2.Token) ([]string, error)
	}); ok {
		grant := fresh
		if fresh.Extra("scope") == nil {
			var scopes []string
			if err := json.Unmarshal([]byte(c.scopes), &scopes); err != nil {
				return nil, nil, s.refreshFailed(ctx, c, user, false)
			}
			grant = fresh.WithExtra(map[string]any{"scope": strings.Join(scopes, " ")})
		}
		if _, err := p.grantedScopes(grant); err != nil {
			return nil, nil, s.refreshFailed(ctx, c, user, false)
		}
	}
	if fresh.ExpiresIn > 0 {
		fresh.Expiry = s.now().Add(time.Duration(fresh.ExpiresIn) * time.Second)
	}
	if fresh.TokenType == "" {
		fresh.TokenType = old.TokenType
	}
	if s.afterRefresh != nil {
		s.afterRefresh()
	}
	sealed, err := s.store.replaceTokens(context.WithoutCancel(ctx), c, user, c.sealed, fresh, false, "")
	if err != nil {
		return nil, nil, err
	}
	if _, err := s.store.connectionOf(ctx, s.store.db, c.ref.workspace, c.ref.id, user); err != nil {
		return nil, nil, err
	}
	return fresh, sealed, nil
}

func (s *Service) refreshManaged(ctx context.Context, c connection, user int64, held sealedToken) (*oauth2.Token, []byte, error) {
	renewed, err := s.managedRefresher.Refresh(ctx, held.Refresh)
	switch {
	case errors.Is(err, oauthbrokerclient.ErrGrantRefused):
		if s.afterRefresh != nil {
			s.afterRefresh()
		}
		return nil, nil, s.refreshFailed(context.WithoutCancel(ctx), c, user, true)
	case err != nil:
		return nil, nil, errConnectionUnreachable
	}
	now := s.now()
	if !renewed.ExpiresAt.After(now) || renewed.ExpiresAt.After(now.Add(365*24*time.Hour)) {
		return nil, nil, errConnectionRefused
	}
	if renewed.RefreshToken == "" {
		renewed.RefreshToken = held.Refresh
	}
	fresh := &oauth2.Token{AccessToken: renewed.AccessToken, RefreshToken: renewed.RefreshToken, TokenType: renewed.TokenType, Expiry: renewed.ExpiresAt}
	if s.afterRefresh != nil {
		s.afterRefresh()
	}
	sealed, err := s.store.replaceTokens(context.WithoutCancel(ctx), c, user, c.sealed, fresh, true, held.Broker)
	if err != nil {
		return nil, nil, err
	}
	if _, err := s.store.connectionOf(ctx, s.store.db, c.ref.workspace, c.ref.id, user); err != nil {
		return nil, nil, err
	}
	return fresh, sealed, nil
}

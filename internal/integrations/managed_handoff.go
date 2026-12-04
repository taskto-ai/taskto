package integrations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/oauthbrokerclient"
)

const managedStartsPerWindow = 6

var (
	errManagedUnavailable = apierr.New(http.StatusConflict, apierr.CodeIntegrationManagedUnavailable, "this integration restricts accounts to a domain, which managed sign-in cannot check")
	errManagedCredential  = apierr.New(http.StatusConflict, apierr.CodeIntegrationManagedCredential, "this server has no credential the managed sign-in broker accepts")
	errManagedBusy        = apierr.New(http.StatusTooManyRequests, apierr.CodeIntegrationOAuthState, "a connection attempt is already in progress; try again")
)

type ManagedBroker interface {
	Origin() string
	Start(context.Context) (oauthbrokerclient.Start, error)
	Result(context.Context, string) (oauthbrokerclient.Tokens, error)
}

type managedEntry struct {
	actor    connectActor
	revision [sha256.Size]byte
	expires  time.Time
	poll     string
	busy     bool
}

type managedHandoffs struct {
	mu      sync.Mutex
	entries map[string]managedEntry
}

func (s *Service) managedRevisionTx(ctx context.Context, tx *sql.Tx, a connectActor) ([sha256.Size]byte, error) {
	var revision [sha256.Size]byte
	err := func() error {
		rec, err := s.store.get(ctx, tx, a.workspace, a.integration)
		if err != nil {
			return err
		}
		if rec.Disabled || rec.Provider != "google_drive" {
			return errNotFound
		}
		readable := false
		for _, id := range rec.Spaces {
			sp, err := s.spaces.CheckTx(ctx, tx, a.user, id)
			if errors.Is(err, access.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if sp.WorkspaceID == a.workspace {
				readable = true
				break
			}
		}
		if !readable {
			return errNotFound
		}
		var login string
		err = tx.QueryRowContext(ctx, `SELECT token_hash FROM sessions WHERE id = ? AND user_id = ? AND expires_at > ?`, a.session, a.user, s.store.stamp(s.now())).Scan(&login)
		if errors.Is(err, sql.ErrNoRows) {
			return errOAuthState
		}
		if err != nil {
			return err
		}
		if rec.Settings[settingHostedDomain] != "" {
			return errManagedUnavailable
		}
		snapshot, err := json.Marshal(struct {
			PublicID, UpdatedAt, Login string
			Settings                   map[string]string
			Spaces                     []int64
		}{rec.publicID, rec.UpdatedAt, login, rec.Settings, rec.Spaces})
		if err != nil {
			return err
		}
		revision = sha256.Sum256(snapshot)
		return nil
	}()
	return revision, err
}

func (s *Service) managedRevision(ctx context.Context, a connectActor) (revision [sha256.Size]byte, err error) {
	err = s.store.read(ctx, func(tx *sql.Tx) error {
		var e error
		revision, e = s.managedRevisionTx(ctx, tx, a)
		return e
	})
	return
}

func carriesPoll(consent, poll string) bool {
	text := consent
	for range 8 {
		if strings.Contains(text, poll) {
			return true
		}
		decoded := unescapeLeniently(text)
		if decoded == text {
			return false
		}
		text = decoded
	}
	return true
}

func unescapeLeniently(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if b, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				out.WriteByte(byte(b))
				i += 2
				continue
			}
		}
		out.WriteByte(s[i])
	}
	return out.String()
}

func (p *managedHandoffs) start(ctx context.Context, s *Service, b ManagedBroker, a connectActor) (string, string, error) {
	revision, err := s.managedRevision(ctx, a)
	if err != nil {
		return "", "", err
	}
	id := oauth2.GenerateVerifier()
	now := s.now()
	p.mu.Lock()
	if p.entries == nil {
		p.entries = make(map[string]managedEntry)
	}
	for _, e := range p.entries {
		if e.busy && e.actor.sameConnection(a) {
			p.mu.Unlock()
			return "", "", errManagedBusy
		}
	}
	replaced := 0
	for k, e := range p.entries {
		if e.busy {
			continue
		}
		if !now.Before(e.expires) {
			delete(p.entries, k)
		} else if e.actor.sameConnection(a) {
			replaced++
		}
	}
	if len(p.entries)-replaced >= oauthPendingMax {
		p.mu.Unlock()
		return "", "", errOAuthState
	}
	reservation, allowed, _ := s.managedStarts.Reserve(strconv.FormatInt(a.user, 10))
	if !allowed {
		p.mu.Unlock()
		return "", "", errManagedBusy
	}
	for k, e := range p.entries {
		if !e.busy && e.actor.sameConnection(a) {
			delete(p.entries, k)
		}
	}
	p.entries[id] = managedEntry{actor: a, revision: revision, expires: now.Add(oauthPendingTTL), busy: true}
	p.mu.Unlock()
	started, err := b.Start(ctx)
	if err == nil && carriesPoll(started.AuthorizationURL, started.Poll) {
		err = oauthbrokerclient.ErrUnavailable
	}
	if err != nil {
		reservation.Give()
	}
	if err == nil {
		var fresh [sha256.Size]byte
		fresh, err = s.managedRevision(ctx, a)
		if err == nil && (fresh != revision || !s.now().Before(now.Add(oauthPendingTTL))) {
			err = errOAuthState
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		delete(p.entries, id)
		return "", "", err
	}
	e := p.entries[id]
	e.poll = started.Poll
	e.busy = false
	p.entries[id] = e
	return id, started.AuthorizationURL, nil
}

func credentialProblem(err error) bool {
	return errors.Is(err, oauthbrokerclient.ErrNoCredential) || errors.Is(err, oauthbrokerclient.ErrCredentialRefused)
}

func finishUsable(now, expires time.Time, tokens oauthbrokerclient.Tokens) error {
	if !now.Before(expires) {
		return errOAuthState
	}
	if !tokens.ExpiresAt.After(now) || tokens.ExpiresAt.After(now.Add(365*24*time.Hour)) {
		return oauthbrokerclient.ErrUnavailable
	}
	return nil
}

func (p *managedHandoffs) complete(ctx context.Context, s *Service, b ManagedBroker, id string, a connectActor) error {
	p.mu.Lock()
	e, ok := p.entries[id]
	if !ok || e.actor != a || e.busy || !s.now().Before(e.expires) {
		p.mu.Unlock()
		return errOAuthState
	}
	e.busy = true
	p.entries[id] = e
	p.mu.Unlock()
	terminal := true
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if terminal {
			delete(p.entries, id)
		} else {
			e.busy = false
			p.entries[id] = e
		}
	}()
	fresh, err := s.managedRevision(ctx, a)
	if err != nil {
		return err
	}
	if fresh != e.revision {
		return errOAuthState
	}
	tokens, err := b.Result(ctx, e.poll)
	if errors.Is(err, oauthbrokerclient.ErrPending) || credentialProblem(err) {
		terminal = false
		return err
	}
	if err != nil {
		return err
	}
	if tokens.AccessToken == "" || tokens.RefreshToken == "" {
		return oauthbrokerclient.ErrUnavailable
	}
	fresh, err = s.managedRevision(ctx, a)
	if err != nil {
		return err
	}
	if fresh != e.revision {
		return errOAuthState
	}
	if err := finishUsable(s.now(), e.expires, tokens); err != nil {
		return err
	}
	label := s.driveAccountLabel(ctx, tokens.AccessToken)
	return s.store.write(ctx, func(tx *sql.Tx) error {
		fresh, err := s.managedRevisionTx(ctx, tx, a)
		if err != nil {
			return err
		}
		if fresh != e.revision {
			return errOAuthState
		}
		if err := finishUsable(s.now(), e.expires, tokens); err != nil {
			return err
		}
		_, err = s.store.saveConnection(ctx, tx, a.workspace, a.integration, a.user, newConnection{
			subject: "managed", label: label, managed: true, broker: b.Origin(), scopes: []string{driveScope}, token: &oauth2.Token{AccessToken: tokens.AccessToken, RefreshToken: tokens.RefreshToken, TokenType: tokens.TokenType, Expiry: tokens.ExpiresAt},
		})
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{
			Workspace: a.workspace, Actor: a.user, Action: audit.IntegrationConnectionCreated, TargetType: audit.TargetIntegration, Target: a.integration,
			Details: audit.Details{"provider": "google_drive", "integration_id": a.integration},
		})
	})
}

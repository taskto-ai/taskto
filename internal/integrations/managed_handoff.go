package integrations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/oauthbrokerclient"
)

type managedBroker interface {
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

func (p *managedHandoffs) start(ctx context.Context, s *Service, b managedBroker, a connectActor) (string, string, error) {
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
	for k, e := range p.entries {
		if !e.busy && !now.Before(e.expires) {
			delete(p.entries, k)
		}
	}
	if len(p.entries) >= oauthPendingMax {
		p.mu.Unlock()
		return "", "", errOAuthState
	}
	p.entries[id] = managedEntry{actor: a, revision: revision, expires: now.Add(oauthPendingTTL), busy: true}
	p.mu.Unlock()
	started, err := b.Start(ctx)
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

func (p *managedHandoffs) result(ctx context.Context, s *Service, b managedBroker, id string, a connectActor) (oauthbrokerclient.Tokens, error) {
	p.mu.Lock()
	e, ok := p.entries[id]
	if !ok || e.actor != a || e.busy || !s.now().Before(e.expires) {
		p.mu.Unlock()
		return oauthbrokerclient.Tokens{}, errOAuthState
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
		return oauthbrokerclient.Tokens{}, err
	}
	if fresh != e.revision {
		return oauthbrokerclient.Tokens{}, errOAuthState
	}
	tokens, err := b.Result(ctx, e.poll)
	if errors.Is(err, oauthbrokerclient.ErrPending) {
		terminal = false
		return oauthbrokerclient.Tokens{}, err
	}
	if err != nil {
		return oauthbrokerclient.Tokens{}, err
	}
	if tokens.AccessToken == "" || tokens.RefreshToken == "" || tokens.ExpiresIn <= 0 || tokens.ExpiresIn > int64((365*24*time.Hour)/time.Second) {
		return oauthbrokerclient.Tokens{}, oauthbrokerclient.ErrUnavailable
	}
	err = s.store.write(ctx, func(tx *sql.Tx) error {
		fresh, err := s.managedRevisionTx(ctx, tx, a)
		if err != nil {
			return err
		}
		if fresh != e.revision || !s.now().Before(e.expires) {
			return errOAuthState
		}
		_, err = s.store.saveConnection(ctx, tx, a.workspace, a.integration, a.user, newConnection{
			subject: "managed", managed: true, scopes: []string{driveScope}, token: &oauth2.Token{AccessToken: tokens.AccessToken, RefreshToken: tokens.RefreshToken, TokenType: tokens.TokenType, Expiry: s.now().Add(time.Duration(tokens.ExpiresIn) * time.Second)},
		})
		return err
	})
	return oauthbrokerclient.Tokens{}, err
}

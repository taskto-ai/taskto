package directory

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

var (
	ErrNeedsPublicURL = errors.New("connecting needs the server's public https address")
	ErrConsentState   = errors.New("this connection attempt expired or is invalid")
	ErrConsentRefused = errors.New("the provider did not connect the workspace")
	ErrBusy           = errors.New("too many connection attempts are in progress")
)

const (
	CallbackPath       = "/directory/google/callback"
	consentTTL         = 10 * time.Minute
	maxPendingConsents = 256
	maxPendingPerUser  = 3
	startsPerUser      = 10
	startWindow        = 10 * time.Minute
)

type Actor struct {
	Workspace int64
	User      int64
	Session   int64
}

type pending struct {
	actor      Actor
	verifier   string
	clientID   string
	secret     Secret
	current    string
	expires    time.Time
	exchanging bool
}

type pendings struct {
	mu     sync.Mutex
	states map[string]pending
}

func (p *pendings) put(now time.Time, state string, entry pending) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, old := range p.states {
		if old.exchanging && old.actor.Workspace == entry.actor.Workspace {
			return false
		}
	}
	for key, old := range p.states {
		if !old.exchanging && (!now.Before(old.expires) || old.actor.Session == entry.actor.Session || old.actor.Workspace == entry.actor.Workspace) {
			delete(p.states, key)
		}
	}
	if len(p.states) >= maxPendingConsents {
		return false
	}
	own := 0
	for _, old := range p.states {
		if old.actor.User == entry.actor.User {
			own++
		}
	}
	if own >= maxPendingPerUser {
		return false
	}
	if p.states == nil {
		p.states = map[string]pending{}
	}
	p.states[state] = entry
	return true
}

func (p *pendings) match(now time.Time, state string, user, session int64, consume bool) (pending, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, old := range p.states {
		if !old.exchanging && !now.Before(old.expires) {
			delete(p.states, key)
		}
	}
	entry, ok := p.states[state]
	if !ok || entry.exchanging || entry.actor.User != user || entry.actor.Session != session || !now.Before(entry.expires) {
		return pending{}, false
	}
	if consume {
		entry.exchanging = true
		p.states[state] = entry
	}
	return entry, true
}

func (p *pendings) finish(state string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.states, state)
}

func (s *Service) SetPublicURL(address string) { s.publicURL = address }

func (s *Service) redirectURI() (string, bool) {
	base, err := url.Parse(s.publicURL)
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return "", false
	}
	return strings.TrimRight(base.String(), "/") + CallbackPath, true
}

func (c Credentials) validClient() bool {
	secret := c.ClientSecret.Reveal()
	return googleClientID.MatchString(c.ClientID) && len(secret) >= 8 && len(secret) <= 250 && printable(secret)
}

func (s *Service) manages(ctx context.Context, workspace, user int64, current string) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	role, member, err := auth.MemberRole(ctx, tx, workspace, user)
	if err != nil {
		return err
	}
	if !member || role != auth.RoleAdmin {
		return ErrNotAdmin
	}
	held, err := heldID(ctx, tx, workspace)
	if err != nil {
		return err
	}
	if held != current {
		return ErrChanged
	}
	return nil
}

func (s *Service) Start(ctx context.Context, actor Actor, c Credentials, current string) (consent, state string, err error) {
	if !c.validClient() {
		return "", "", ErrInvalid
	}
	redirect, ok := s.redirectURI()
	if !ok {
		return "", "", ErrNeedsPublicURL
	}
	if err := s.manages(ctx, actor.Workspace, actor.User, current); err != nil {
		return "", "", err
	}
	slot, ok, _ := s.starts.Reserve(strconv.FormatInt(actor.User, 10))
	if !ok {
		return "", "", ErrBusy
	}
	state, verifier := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	now := s.now()
	if !s.consents.put(now, state, pending{actor: actor, verifier: verifier, clientID: c.ClientID, secret: c.ClientSecret, current: current, expires: now.Add(consentTTL)}) {
		slot.Give()
		return "", "", ErrBusy
	}
	return ConsentURL(c.ClientID, redirect, state, oauth2.S256ChallengeFromVerifier(verifier)), state, nil
}

func (s *Service) Pending(state string, user, session int64) (workspace int64, ok bool) {
	entry, ok := s.consents.match(s.now(), state, user, session, false)
	return entry.actor.Workspace, ok
}

func (s *Service) Finish(ctx context.Context, state string, user, session int64, code string) (int64, error) {
	entry, ok := s.consents.match(s.now(), state, user, session, true)
	if !ok {
		return 0, ErrConsentState
	}
	defer s.consents.finish(state)
	redirect, ok := s.redirectURI()
	if !ok {
		return 0, ErrNeedsPublicURL
	}
	if code == "" || len(code) > 4096 {
		return 0, ErrConsentRefused
	}
	refresh, err := s.google.Exchange(ctx, entry.clientID, entry.secret, redirect, code, entry.verifier)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, ErrConsentRefused
	}
	creds := Credentials{ClientID: entry.clientID, ClientSecret: entry.secret, RefreshToken: refresh}
	if _, err := s.Connect(audit.WithActor(ctx, user), entry.actor.Workspace, user, creds, entry.current); err != nil {
		if held, _ := s.storedOf(ctx, s.db, entry.actor.Workspace); held != entry.clientID {
			s.revoke(ctx, refresh, "")
		}
		return 0, err
	}
	return entry.actor.Workspace, nil
}

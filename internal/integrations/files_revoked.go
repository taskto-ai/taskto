package integrations

import (
	"bytes"
	"context"
	"errors"
	"fmt"
)

var errFileTokenRefused = fmt.Errorf("the provider refused the access token: %w", errFileRefused)

type fileCall struct {
	svc                          *Service
	workspace, integration, user int64
	source                       *connectionSource
	token                        string
	sealed                       []byte
	renewed                      bool
}

func (s *Service) newFileCall(ctx context.Context, workspace, integration, user int64) (*fileCall, error) {
	source, err := s.connectionTokenSource(ctx, workspace, integration, user)
	if err != nil {
		return nil, err
	}
	token, sealed, err := source.tokenWithSeal()
	if err != nil {
		return nil, err
	}
	return &fileCall{svc: s, workspace: workspace, integration: integration, user: user, source: source, token: token.AccessToken, sealed: sealed}, nil
}

func (f *fileCall) do(ctx context.Context, call func(token string) error) error {
	err := call(f.token)
	if !errors.Is(err, errFileTokenRefused) {
		return err
	}
	if f.renewed {
		return f.end(ctx)
	}
	if err := f.renew(ctx); err != nil {
		return err
	}
	err = call(f.token)
	if errors.Is(err, errFileTokenRefused) {
		return f.end(ctx)
	}
	return err
}

func (f *fileCall) renew(ctx context.Context) error {
	f.renewed = true
	s := f.svc
	unlock, err := s.connLocks.lock(ctx, f.source.id)
	if err != nil {
		return err
	}
	c, err := s.store.connectionOf(ctx, s.store.db, f.workspace, f.integration, f.user)
	if err != nil {
		unlock()
		return err
	}
	if !bytes.Equal(c.sealed, f.sealed) {
		unlock()
		token, sealed, err := f.source.tokenWithSeal()
		if err != nil {
			return err
		}
		f.token, f.sealed = token.AccessToken, sealed
		return nil
	}
	tok, held, err := s.store.storedOAuthToken(c, f.user)
	if err == nil {
		tok, f.sealed, err = s.renew(ctx, c, f.user, tok, held)
	}
	unlock()
	if errors.Is(err, errConnectionExpired) {
		return f.end(ctx)
	}
	if err != nil {
		return err
	}
	f.token = tok.AccessToken
	return nil
}

func (f *fileCall) end(ctx context.Context) error {
	s := f.svc
	ctx = context.WithoutCancel(ctx)
	unlock, err := s.connLocks.lock(ctx, f.source.id)
	if err != nil {
		return err
	}
	c, err := s.store.connectionOf(ctx, s.store.db, f.workspace, f.integration, f.user)
	if err == nil {
		err = s.store.markRefreshFailed(ctx, c, f.user, f.sealed, false)
	}
	unlock()
	if err != nil {
		return err
	}
	return f.settled(ctx)
}

func (f *fileCall) settled(ctx context.Context) error {
	s := f.svc
	c, err := s.store.connectionOf(ctx, s.store.db, f.workspace, f.integration, f.user)
	if err != nil {
		return err
	}
	if c.state == connectionActive {
		return errConnectionNotFound
	}
	return errConnectionExpired
}

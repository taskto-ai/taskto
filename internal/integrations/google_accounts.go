package integrations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrAccountNotConnected = errors.New("no such account is connected")
	ErrAccountItemMissing  = errors.New("no such item in the account")
	ErrAccountTooLarge     = errors.New("the account's answer is too large")
	ErrAccountRefused      = errors.New("the provider refused the request")
	ErrAccountInput        = errors.New("the request isn't valid")
)

type AccountChoiceError struct{ Integrations []int64 }

func (*AccountChoiceError) Error() string { return "more than one account is connected" }

type AccountCheck func(ctx context.Context) error

type AccountTxCheck func(ctx context.Context, tx *sql.Tx) error

type AccountRequest struct {
	Workspace   int64
	User        int64
	Integration int64
	Check       AccountCheck
	Release     func(still AccountTxCheck)
}

type accountCall struct {
	svc    *Service
	req    AccountRequest
	client *Client
	call   *fileCall
}

func accountError(err error) error {
	switch {
	case errors.Is(err, errConnectionNotFound), errors.Is(err, errNotFound):
		return ErrAccountNotConnected
	case errors.Is(err, errFileNotFound):
		return ErrAccountItemMissing
	case errors.Is(err, errFileTooLarge):
		return ErrAccountTooLarge
	case errors.Is(err, errFileRefused):
		return ErrAccountRefused
	}
	return err
}

func (s *Service) accountRecord(ctx context.Context, p googleConsent, workspace, integration, user, connection int64, sealed []byte) (record, error) {
	rec, err := s.connectionAccess(ctx, workspace, integration, user, 0, connection, sealed, false)
	if err == nil && rec.Provider != p.ID() {
		err = errNotFound
	}
	return rec, err
}

func (s *Service) accountIDs(ctx context.Context, p googleConsent, workspace, user int64) ([]int64, error) {
	var records []record
	if err := s.store.read(ctx, func(tx *sql.Tx) (err error) {
		records, err = s.store.load(ctx, tx, workspace, 0)
		return err
	}); err != nil {
		return nil, err
	}
	var ids []int64
	for _, rec := range records {
		if rec.Provider != p.ID() {
			continue
		}
		_, err := s.accountRecord(ctx, p, workspace, rec.ID, user, 0, nil)
		if err == nil {
			_, err = s.store.connectionOf(ctx, s.store.db, workspace, rec.ID, user)
		}
		if errors.Is(err, errNotFound) || errors.Is(err, errConnectionNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		ids = append(ids, rec.ID)
	}
	return ids, nil
}

func (s *Service) openAccount(ctx context.Context, p googleConsent, req AccountRequest) (*accountCall, error) {
	if req.Check == nil || req.Release == nil {
		return nil, ErrAccountNotConnected
	}
	if err := req.Check(ctx); err != nil {
		return nil, err
	}
	if req.Integration == 0 {
		ids, err := s.accountIDs(ctx, p, req.Workspace, req.User)
		switch {
		case err != nil:
			return nil, err
		case len(ids) == 0:
			return nil, ErrAccountNotConnected
		case len(ids) > 1:
			return nil, &AccountChoiceError{Integrations: ids}
		}
		req.Integration = ids[0]
	}
	rec, err := s.accountRecord(ctx, p, req.Workspace, req.Integration, req.User, 0, nil)
	if err != nil {
		return nil, accountError(err)
	}
	call, err := s.newFileCall(ctx, req.Workspace, req.Integration, req.User)
	if err != nil {
		return nil, accountError(err)
	}
	return &accountCall{svc: s, req: req, client: s.Client(p, rec.Settings, s.clientOpts...), call: call}, nil
}

func (a *accountCall) allowed(ctx context.Context, p googleConsent) error {
	if err := a.req.Check(ctx); err != nil {
		return err
	}
	_, err := a.svc.accountRecord(ctx, p, a.req.Workspace, a.req.Integration, a.req.User, a.call.source.id, a.call.sealed)
	return accountError(err)
}

func (a *accountCall) release(ctx context.Context, p googleConsent) error {
	if err := a.allowed(ctx, p); err != nil {
		return err
	}
	connection, sealed := a.call.source.id, a.call.sealed
	a.req.Release(func(ctx context.Context, tx *sql.Tx) error {
		_, err := a.svc.connectionAccessTx(ctx, tx, a.req.Workspace, a.req.Integration, a.req.User, 0, connection, sealed, false)
		return accountError(err)
	})
	return nil
}

func (a *accountCall) get(ctx context.Context, p googleConsent, host, path string, values url.Values, limit int64, out any) error {
	if err := a.allowed(ctx, p); err != nil {
		return err
	}
	var data []byte
	err := a.call.do(ctx, func(token string) (err error) {
		data, err = (driveReader{client: a.client, token: token}).getFrom(ctx, host, path, values, limit)
		return err
	})
	if err != nil {
		return accountError(err)
	}
	if json.Unmarshal(data, out) != nil {
		return ErrAccountRefused
	}
	return nil
}

func hiddenRune(r rune) bool {
	switch {
	case r == '\u200c' || r == '\u200d':
		return false
	case unicode.IsControl(r), unicode.In(r, unicode.Cf, unicode.Co, unicode.Cs):
		return true
	}
	return false
}

func untrustedText(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n").Replace(strings.ToValidUTF8(s, "\uFFFD"))
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && hiddenRune(r) {
			return -1
		}
		return r
	}, s)
}

func shortened(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit], true
}

func untrustedLine(s string, limit int) string {
	line, cut := shortened(strings.Join(strings.Fields(untrustedText(s)), " "), limit)
	if cut {
		line += "…"
	}
	return line
}

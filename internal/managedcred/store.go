package managedcred

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/brokercred"
	"taskto.ai/taskto/internal/serverkey"
)

var (
	ErrNotSet      = errors.New("the managed sign-in credential is not set")
	ErrNotOperator = errors.New("only the server's operator may change the managed sign-in credential")
)

const (
	StateSet    = "set"
	StateNotSet = "not set"
)

type Store struct {
	db     *sql.DB
	key    *serverkey.Key
	origin string
	now    func() time.Time
}

func New(db *sql.DB, key *serverkey.Key, origin string) *Store {
	return &Store{db: db, key: key, origin: origin, now: time.Now}
}

func sealAD(origin string) []byte { return []byte("managed-oauth-credential\x00" + origin) }

func (s *Store) Credential(ctx context.Context) (string, error) {
	var origin string
	var sealed []byte
	err := s.db.QueryRowContext(ctx, `SELECT broker_origin, sealed FROM managed_oauth_credential WHERE id = 1`).Scan(&origin, &sealed)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && origin != s.origin) {
		return "", ErrNotSet
	}
	if err != nil {
		return "", err
	}
	plain, err := s.key.Open(sealed, sealAD(origin))
	if err != nil {
		return "", ErrNotSet
	}
	if _, _, ok := brokercred.Parse(string(plain)); !ok {
		return "", ErrNotSet
	}
	return string(plain), nil
}

func (s *Store) State(ctx context.Context) (string, error) {
	_, err := s.Credential(ctx)
	switch {
	case err == nil:
		return StateSet, nil
	case errors.Is(err, ErrNotSet):
		return StateNotSet, nil
	}
	return "", err
}

func (s *Store) Set(ctx context.Context, actor int64, credential string) error {
	if _, _, ok := brokercred.Parse(credential); !ok {
		return ErrNotSet
	}
	sealed, err := s.key.Seal([]byte(credential), sealAD(s.origin))
	if err != nil {
		return err
	}
	return s.change(ctx, actor, audit.ManagedBrokerAccessSet, func(tx *sql.Tx) (bool, error) {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO managed_oauth_credential (id, broker_origin, sealed, updated_at) VALUES (1, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET broker_origin = excluded.broker_origin, sealed = excluded.sealed, updated_at = excluded.updated_at`,
			s.origin, sealed, s.now().UTC().Format(time.RFC3339))
		return err == nil, err
	})
}

func (s *Store) Clear(ctx context.Context, actor int64) error {
	return s.change(ctx, actor, audit.ManagedBrokerAccessCleared, func(tx *sql.Tx) (bool, error) {
		res, err := tx.ExecContext(ctx, `DELETE FROM managed_oauth_credential WHERE id = 1`)
		if err != nil {
			return false, err
		}
		n, err := res.RowsAffected()
		return n > 0, err
	})
}

func (s *Store) change(ctx context.Context, actor int64, action string, write func(*sql.Tx) (bool, error)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	operator, err := auth.IsOperatorIn(ctx, tx, actor)
	if err != nil {
		return err
	}
	if !operator {
		return ErrNotOperator
	}
	var setup int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM workspaces WHERE is_setup = 1`).Scan(&setup); err != nil {
		return err
	}
	changed, err := write(tx)
	if err != nil {
		return err
	}
	if changed {
		if err := audit.Record(ctx, tx, audit.Event{Workspace: setup, Actor: actor, Action: action, TargetType: audit.TargetWorkspace, Target: setup}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

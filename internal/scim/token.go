package scim

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/serverkey"
)

var (
	ErrNotEnabled    = errors.New("the workspace has no SCIM token")
	ErrTokenMismatch = errors.New("the SCIM token is not the workspace's")
	ErrNotAdmin      = errors.New("only a workspace admin may change the SCIM token")
	ErrTokenChanged  = errors.New("the SCIM token is not the one the change was made against")
)

const (
	StateSet    = "set"
	StateNotSet = "not set"

	TokenPrefix = "scim_"

	tokenBytes = 32
	idBytes    = 8
	macPurpose = "scim-token-compare"
)

type TokenStatus struct {
	Token string `json:"token"`
	ID    string `json:"id"`
}

type TokenIssued struct {
	Token string `json:"token"`
	Value string `json:"value"`
}

type Store struct {
	db  *sql.DB
	key *serverkey.Key
	now func() time.Time
}

func NewStore(db *sql.DB, key *serverkey.Key) *Store {
	return &Store{db: db, key: key, now: time.Now}
}

func sealAD(workspace int64) []byte {
	return []byte("scim-token\x00" + strconv.FormatInt(workspace, 10))
}

func newToken() (string, error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return TokenPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

func newTokenID() (string, error) {
	raw := make([]byte, idBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func (s *Store) State(ctx context.Context, workspace int64) (TokenStatus, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT token_id FROM scim_tokens WHERE workspace_id = ?`, workspace).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return TokenStatus{Token: StateNotSet}, nil
	}
	if err != nil {
		return TokenStatus{}, err
	}
	return TokenStatus{Token: StateSet, ID: id}, nil
}

func (s *Store) Verify(ctx context.Context, workspace int64, presented string) error {
	got := s.key.MAC(macPurpose, []byte(presented))
	var sealed []byte
	err := s.db.QueryRowContext(ctx, `SELECT sealed FROM scim_tokens WHERE workspace_id = ?`, workspace).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotEnabled
	}
	if err != nil {
		return err
	}
	plain, err := s.key.Open(sealed, sealAD(workspace))
	if err != nil {
		return ErrNotEnabled
	}
	want := s.key.MAC(macPurpose, plain)
	if subtle.ConstantTimeCompare(want, got) != 1 {
		return ErrTokenMismatch
	}
	return nil
}

func (s *Store) Issue(ctx context.Context, workspace, actor int64, current string) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	id, err := newTokenID()
	if err != nil {
		return "", err
	}
	sealed, err := s.key.Seal([]byte(token), sealAD(workspace))
	if err != nil {
		return "", err
	}
	err = s.change(ctx, workspace, actor, func(tx *sql.Tx) (string, error) {
		stamp := s.now().UTC().Format(time.RFC3339)
		held, err := heldID(ctx, tx, workspace)
		if err != nil {
			return "", err
		}
		if held != current {
			return "", ErrTokenChanged
		}
		if held != "" {
			_, err := tx.ExecContext(ctx, `UPDATE scim_tokens SET token_id = ?, sealed = ?, rotated_at = ? WHERE workspace_id = ? AND token_id = ?`, id, sealed, stamp, workspace, held)
			return audit.SCIMTokenRotated, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO scim_tokens (workspace_id, token_id, sealed, created_at) VALUES (?, ?, ?, ?)`, workspace, id, sealed, stamp)
		return audit.SCIMTokenCreated, err
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s *Store) Revoke(ctx context.Context, workspace, actor int64, current string) error {
	return s.change(ctx, workspace, actor, func(tx *sql.Tx) (string, error) {
		held, err := heldID(ctx, tx, workspace)
		if err != nil {
			return "", err
		}
		if held == "" {
			return "", nil
		}
		if held != current {
			return "", ErrTokenChanged
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM scim_tokens WHERE workspace_id = ? AND token_id = ?`, workspace, held); err != nil {
			return "", err
		}
		return audit.SCIMTokenRevoked, nil
	})
}

func heldID(ctx context.Context, tx *sql.Tx, workspace int64) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT token_id FROM scim_tokens WHERE workspace_id = ?`, workspace).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s *Store) change(ctx context.Context, workspace, actor int64, write func(*sql.Tx) (string, error)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	role, member, err := auth.MemberRole(ctx, tx, workspace, actor)
	if err != nil {
		return err
	}
	if !member || role != auth.RoleAdmin {
		return ErrNotAdmin
	}
	action, err := write(tx)
	if err != nil {
		return err
	}
	if action != "" {
		event := audit.Event{Workspace: workspace, Actor: actor, Action: action, TargetType: audit.TargetWorkspace, Target: workspace}
		if err := audit.Record(ctx, tx, event); err != nil {
			return err
		}
	}
	return tx.Commit()
}

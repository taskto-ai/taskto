package scim

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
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
)

const (
	StateSet    = "set"
	StateNotSet = "not set"

	TokenPrefix = "scim_"

	tokenBytes = 32
	macPurpose = "scim-token-compare"
)

type TokenStatus struct {
	Token string `json:"token"`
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

func (s *Store) State(ctx context.Context, workspace int64) (string, error) {
	var present bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM scim_tokens WHERE workspace_id = ?)`, workspace).Scan(&present)
	if err != nil {
		return "", err
	}
	if present {
		return StateSet, nil
	}
	return StateNotSet, nil
}

func (s *Store) Verify(ctx context.Context, workspace int64, presented string) error {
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
	got := s.key.MAC(macPurpose, []byte(presented))
	if subtle.ConstantTimeCompare(want, got) != 1 {
		return ErrTokenMismatch
	}
	return nil
}

func (s *Store) Issue(ctx context.Context, workspace, actor int64) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	sealed, err := s.key.Seal([]byte(token), sealAD(workspace))
	if err != nil {
		return "", err
	}
	err = s.change(ctx, workspace, actor, func(tx *sql.Tx) (string, error) {
		var existing bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM scim_tokens WHERE workspace_id = ?)`, workspace).Scan(&existing); err != nil {
			return "", err
		}
		stamp := s.now().UTC().Format(time.RFC3339)
		if existing {
			_, err := tx.ExecContext(ctx, `UPDATE scim_tokens SET sealed = ?, rotated_at = ? WHERE workspace_id = ?`, sealed, stamp, workspace)
			return audit.SCIMTokenRotated, err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO scim_tokens (workspace_id, sealed, created_at) VALUES (?, ?, ?)`, workspace, sealed, stamp)
		return audit.SCIMTokenCreated, err
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s *Store) Revoke(ctx context.Context, workspace, actor int64) error {
	return s.change(ctx, workspace, actor, func(tx *sql.Tx) (string, error) {
		res, err := tx.ExecContext(ctx, `DELETE FROM scim_tokens WHERE workspace_id = ?`, workspace)
		if err != nil {
			return "", err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return "", err
		}
		return audit.SCIMTokenRevoked, nil
	})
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

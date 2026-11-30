package desk

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxNamedDesks = 20
	MaxNameRunes  = 60
)

var (
	ErrMain        = errors.New("the main desk has no name to change")
	ErrNameInvalid = errors.New("desk name is empty, too long or has control characters")
	ErrNameTaken   = errors.New("desk name is taken")
	ErrLimit       = errors.New("too many desks")
	ErrOrder       = errors.New("desk order is not the person's named desks")
)

type NewDesk struct {
	Name   string          `json:"name"`
	Layout json.RawMessage `json:"layout,omitempty" apitypes:"json"`
}

type DeskRename struct {
	Version int64  `json:"version"`
	Name    string `json:"name"`
}

type DeskOrder struct {
	IDs []int64 `json:"ids" apitypes:"nonnull"`
}

func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > MaxNameRunes || !utf8.ValidString(name) {
		return "", ErrNameInvalid
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", ErrNameInvalid
	}
	return name, nil
}

type named struct {
	id   int64
	name string
}

func namedDesks(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, workspaceID, userID int64) ([]named, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name FROM desks
		WHERE user_id = ? AND workspace_id = ? AND name <> ''
		ORDER BY position, id`, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []named
	for rows.Next() {
		var n named
		if err := rows.Scan(&n.id, &n.name); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func nameTaken(others []named, except int64, name string) bool {
	for _, o := range others {
		if o.id != except && strings.EqualFold(o.name, name) {
			return true
		}
	}
	return false
}

func (s *Service) isMember(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) (bool, error) {
	var members int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM memberships WHERE user_id = ? AND workspace_id = ?`, userID, workspaceID).Scan(&members)
	return members > 0, err
}

func (s *Service) Create(ctx context.Context, workspaceID, userID int64, name string, layout json.RawMessage) (Desk, error) {
	name, err := cleanName(name)
	if err != nil {
		return Desk{}, err
	}
	stored := []byte(emptyLayout)
	if trimmed := strings.TrimSpace(string(layout)); trimmed != "" && trimmed != "null" {
		if stored, err = Check(workspaceID, layout); err != nil {
			return Desk{}, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Desk{}, err
	}
	defer func() { _ = tx.Rollback() }()
	member, err := s.isMember(ctx, tx, workspaceID, userID)
	if err != nil {
		return Desk{}, err
	}
	if !member {
		return Desk{}, ErrNotFound
	}
	existing, err := namedDesks(ctx, tx, workspaceID, userID)
	if err != nil {
		return Desk{}, err
	}
	if len(existing) >= MaxNamedDesks {
		return Desk{}, ErrLimit
	}
	if nameTaken(existing, 0, name) {
		return Desk{}, ErrNameTaken
	}
	var d Desk
	var raw string
	err = tx.QueryRowContext(ctx, `INSERT INTO desks (user_id, workspace_id, name, layout, version, position, updated_at)
		VALUES (?, ?, ?, ?, 1, (SELECT coalesce(max(position), -1) + 1 FROM desks WHERE user_id = ? AND workspace_id = ?), ?)
		RETURNING id, name, layout, version, updated_at`,
		userID, workspaceID, name, string(stored), userID, workspaceID, s.stamp()).
		Scan(&d.ID, &d.Name, &raw, &d.Version, &d.UpdatedAt)
	if err != nil {
		return Desk{}, err
	}
	if err := tx.Commit(); err != nil {
		return Desk{}, err
	}
	d.Layout = json.RawMessage(raw)
	return d, nil
}

func (s *Service) Rename(ctx context.Context, workspaceID, userID, id, version int64, name string) (Desk, error) {
	if id == 0 {
		return Desk{}, ErrMain
	}
	name, err := cleanName(name)
	if err != nil {
		return Desk{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Desk{}, err
	}
	defer func() { _ = tx.Rollback() }()
	current, err := getByIDWith(ctx, tx, workspaceID, userID, id)
	if err != nil {
		return Desk{}, err
	}
	if current.Name == "" {
		return Desk{}, ErrMain
	}
	if current.Version != version {
		return current, ErrChanged
	}
	existing, err := namedDesks(ctx, tx, workspaceID, userID)
	if err != nil {
		return Desk{}, err
	}
	if nameTaken(existing, id, name) {
		return Desk{}, ErrNameTaken
	}
	var d Desk
	var raw string
	err = tx.QueryRowContext(ctx, `UPDATE desks SET name = ?, updated_at = ?
		WHERE id = ? AND user_id = ? AND workspace_id = ? AND name <> '' AND version = ?
		RETURNING id, name, layout, version, updated_at`,
		name, s.stamp(), id, userID, workspaceID, version).
		Scan(&d.ID, &d.Name, &raw, &d.Version, &d.UpdatedAt)
	if err != nil {
		return Desk{}, err
	}
	if err := tx.Commit(); err != nil {
		return Desk{}, err
	}
	d.Layout = json.RawMessage(raw)
	return d, nil
}

func (s *Service) Delete(ctx context.Context, workspaceID, userID, id int64) error {
	if id == 0 {
		return ErrMain
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	current, err := getByIDWith(ctx, tx, workspaceID, userID, id)
	if err != nil {
		return err
	}
	if current.Name == "" {
		return ErrMain
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM desks WHERE id = ? AND user_id = ? AND workspace_id = ? AND name <> ''`, id, userID, workspaceID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) Order(ctx context.Context, workspaceID, userID int64, ids []int64) (DeskList, error) {
	if ids == nil {
		return DeskList{}, ErrOrder
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DeskList{}, err
	}
	defer func() { _ = tx.Rollback() }()
	existing, err := namedDesks(ctx, tx, workspaceID, userID)
	if err != nil {
		return DeskList{}, err
	}
	have := make([]int64, 0, len(existing))
	for _, n := range existing {
		have = append(have, n.id)
	}
	want := slices.Clone(ids)
	slices.Sort(have)
	slices.Sort(want)
	if !slices.Equal(have, want) {
		return DeskList{}, ErrOrder
	}
	for position, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE desks SET position = ? WHERE id = ? AND user_id = ? AND workspace_id = ? AND name <> ''`, position, id, userID, workspaceID); err != nil {
			return DeskList{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return DeskList{}, err
	}
	return s.List(ctx, workspaceID, userID)
}

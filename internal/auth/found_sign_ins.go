package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/audit"
)

const (
	maxFoundSignIns = 20
	maxFoundActions = 200
)

type FoundSignInList struct {
	SignIns []FoundSignIn `json:"sign_ins" apitypes:"nonnull"`
}

type FoundSignIn struct {
	ID                 int64         `json:"id"`
	Browser            string        `json:"browser"`
	OS                 string        `json:"os"`
	StartedAt          string        `json:"started_at"`
	EndedAt            string        `json:"ended_at"`
	DesktopLoginsEnded int64         `json:"desktop_logins_ended"`
	AccessEnded        int64         `json:"access_ended"`
	Actions            []FoundAction `json:"actions" apitypes:"nonnull"`
	More               bool          `json:"more"`
}

type FoundAction struct {
	At            string  `json:"at"`
	Action        string  `json:"action"`
	WorkspaceID   *int64  `json:"workspace_id"`
	WorkspaceLeft bool    `json:"workspace_left"`
	Name          *string `json:"name"`
	Conversation  *int64  `json:"conversation"`
}

func (s *Service) reportFound(ctx context.Context, tx *sql.Tx, login foundLogin) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO found_sign_ins (user_id, browser, os, started_at, ended_at, desktop_logins_ended, access_ended)
		VALUES (?, ?, ?, ?, ?, 0, 0) RETURNING id`, login.user, login.browser, login.os, login.created, stamp(s.now())).Scan(&id)
	if err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO found_sign_in_sessions (session, found_id)
		SELECT public_id, ? FROM sessions WHERE public_id IN `+withWhatItMade, id, login.publicID)
	return id, err
}

func (s *Service) tellFound(ctx context.Context, tx *sql.Tx, user, report int64, desktop, access int) error {
	if _, err := tx.ExecContext(ctx, `UPDATE found_sign_ins SET desktop_logins_ended = ?, access_ended = ? WHERE id = ?`,
		desktop, access, report); err != nil {
		return err
	}
	for _, h := range s.foundHooks {
		if err := h(ctx, tx, user, report); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) handleFoundSignIns(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	list, err := s.foundSignIns(r.Context(), u.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, FoundSignInList{SignIns: list})
}

func (s *Service) foundSignIns(ctx context.Context, user int64) ([]FoundSignIn, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	list, err := queryAll(ctx, tx, func(rows *sql.Rows, f *FoundSignIn) error {
		return rows.Scan(&f.ID, &f.Browser, &f.OS, &f.StartedAt, &f.EndedAt, &f.DesktopLoginsEnded, &f.AccessEnded)
	}, `SELECT id, browser, os, started_at, ended_at, desktop_logins_ended, access_ended
		FROM found_sign_ins WHERE user_id = ? ORDER BY id DESC LIMIT ?`, user, maxFoundSignIns)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if err := readFoundActions(ctx, tx, user, &list[i]); err != nil {
			return nil, err
		}
	}
	if list == nil {
		list = []FoundSignIn{}
	}
	return list, nil
}

func readFoundActions(ctx context.Context, tx *sql.Tx, user int64, f *FoundSignIn) error {
	events, err := audit.OfFoundSignIn(ctx, tx, user, f.ID, maxFoundActions+1)
	if err != nil {
		return err
	}
	if len(events) > maxFoundActions {
		events, f.More = events[:maxFoundActions], true
	}
	f.Actions = make([]FoundAction, 0, len(events))
	for _, e := range events {
		a, err := foundAction(ctx, tx, user, e)
		if err != nil {
			return err
		}
		f.Actions = append(f.Actions, a)
	}
	return nil
}

func foundAction(ctx context.Context, tx *sql.Tx, user int64, e audit.Row) (FoundAction, error) {
	a := FoundAction{At: e.At, Action: e.Action}
	if e.WorkspaceID != nil {
		var member bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships WHERE workspace_id = ? AND user_id = ?)`,
			*e.WorkspaceID, user).Scan(&member); err != nil {
			return a, err
		}
		if !member {
			a.WorkspaceLeft = true
			return a, nil
		}
		a.WorkspaceID = e.WorkspaceID
	}
	if e.TargetID == nil || e.TargetCreatedAt == nil {
		return a, nil
	}
	query, ok := ownNames[e.TargetType]
	if !ok {
		return a, nil
	}
	var name string
	err := tx.QueryRowContext(ctx, query, *e.TargetID, user, *e.TargetCreatedAt).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	a.Name = &name
	if e.TargetType == audit.TargetConversation {
		a.Conversation = e.TargetID
	}
	return a, nil
}

var ownNames = map[string]string{
	audit.TargetAccessToken:  `SELECT name FROM access_tokens WHERE id = ? AND user_id = ? AND created_at = ?`,
	audit.TargetRoutine:      `SELECT title FROM routines WHERE id = ? AND owner_id = ? AND created_at = ?`,
	audit.TargetConversation: `SELECT title FROM conversations WHERE id = ? AND owner_id = ? AND created_at = ?`,
}

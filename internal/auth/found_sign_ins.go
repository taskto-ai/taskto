package auth

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

const (
	foundSignInPage  = 20
	firstFoundPage   = 5
	foundActionsPage = 50
)

type FoundSignInList struct {
	SignIns []FoundSignIn `json:"sign_ins" apitypes:"nonnull"`
	More    bool          `json:"more"`
}

type FoundSignIn struct {
	ID                 int64        `json:"id"`
	Browser            string       `json:"browser"`
	OS                 string       `json:"os"`
	StartedAt          string       `json:"started_at"`
	EndedAt            string       `json:"ended_at"`
	DesktopLoginsEnded int64        `json:"desktop_logins_ended"`
	AccessEnded        int64        `json:"access_ended"`
	Groups             []FoundGroup `json:"groups" apitypes:"nonnull"`
}

type FoundGroup struct {
	Action  string        `json:"action"`
	Count   int64         `json:"count"`
	Actions []FoundAction `json:"actions" apitypes:"nonnull"`
}

type FoundActionPage struct {
	Actions []FoundAction `json:"actions" apitypes:"nonnull"`
	More    bool          `json:"more"`
}

type FoundAction struct {
	ID            int64   `json:"id"`
	At            string  `json:"at"`
	Action        string  `json:"action"`
	WorkspaceID   *int64  `json:"workspace_id"`
	WorkspaceLeft bool    `json:"workspace_left"`
	Personal      bool    `json:"personal"`
	Name          *string `json:"name"`
	Conversation  *int64  `json:"conversation"`
	AllowAll      *bool   `json:"allow_all"`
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

func foundBefore(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.URL.Query().Get("before")
	if raw == "" {
		return math.MaxInt64, true
	}
	before, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || before <= 0 {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "before is the id of the last one shown")
		return 0, false
	}
	return before, true
}

func (s *Service) handleFoundSignIns(w http.ResponseWriter, r *http.Request) {
	before, ok := foundBefore(w, r)
	if !ok {
		return
	}
	u, _ := UserFrom(r.Context())
	list, err := s.foundSignIns(r.Context(), u.ID, before)
	if err != nil {
		serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, list)
}

func (s *Service) handleFoundActions(w http.ResponseWriter, r *http.Request) {
	found, ok := pathID(w, r, "found", apierr.CodeNotFound, "report not found")
	if !ok {
		return
	}
	before, ok := foundBefore(w, r)
	if !ok {
		return
	}
	u, _ := UserFrom(r.Context())
	page, err := s.foundActionPage(r.Context(), u.ID, found, r.URL.Query().Get("action"), before)
	if errors.Is(err, errNotFound) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "report not found")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}

func (s *Service) foundActionPage(ctx context.Context, user, found int64, action string, before int64) (FoundActionPage, error) {
	page := FoundActionPage{}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, err
	}
	defer func() { _ = tx.Rollback() }()
	var mine bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM found_sign_ins WHERE id = ? AND user_id = ?)`, found, user).Scan(&mine); err != nil {
		return page, err
	}
	if !mine {
		return page, errNotFound
	}
	page.Actions, err = readFoundActions(ctx, tx, user, found, action, before, foundActionsPage+1)
	if len(page.Actions) > foundActionsPage {
		page.Actions, page.More = page.Actions[:foundActionsPage], true
	}
	return page, err
}

func (s *Service) foundSignIns(ctx context.Context, user, before int64) (FoundSignInList, error) {
	out := FoundSignInList{SignIns: []FoundSignIn{}}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback() }()
	list, err := queryAll(ctx, tx, func(rows *sql.Rows, f *FoundSignIn) error {
		return rows.Scan(&f.ID, &f.Browser, &f.OS, &f.StartedAt, &f.EndedAt, &f.DesktopLoginsEnded, &f.AccessEnded)
	}, `SELECT id, browser, os, started_at, ended_at, desktop_logins_ended, access_ended
		FROM found_sign_ins WHERE user_id = ? AND id < ? ORDER BY id DESC LIMIT ?`, user, before, foundSignInPage+1)
	if err != nil {
		return out, err
	}
	if len(list) > foundSignInPage {
		list, out.More = list[:foundSignInPage], true
	}
	for i := range list {
		if list[i].Groups, err = readFoundGroups(ctx, tx, user, list[i].ID); err != nil {
			return out, err
		}
	}
	out.SignIns = append(out.SignIns, list...)
	return out, nil
}

func readFoundGroups(ctx context.Context, tx *sql.Tx, user, found int64) ([]FoundGroup, error) {
	counts, err := audit.CountFoundSignIn(ctx, tx, user, found)
	if err != nil {
		return nil, err
	}
	groups := make([]FoundGroup, len(counts))
	for i, c := range counts {
		first, err := readFoundActions(ctx, tx, user, found, c.Action, math.MaxInt64, firstFoundPage)
		if err != nil {
			return nil, err
		}
		groups[i] = FoundGroup{Action: c.Action, Count: c.Events, Actions: first}
	}
	return groups, nil
}

func readFoundActions(ctx context.Context, tx *sql.Tx, user, found int64, action string, before int64, limit int) ([]FoundAction, error) {
	events, err := audit.OfFoundSignIn(ctx, tx, user, found, action, before, limit)
	if err != nil {
		return nil, err
	}
	actions := make([]FoundAction, len(events))
	for i, e := range events {
		if actions[i], err = foundAction(ctx, tx, user, e); err != nil {
			return nil, err
		}
	}
	return actions, nil
}

func foundAction(ctx context.Context, tx *sql.Tx, user int64, e audit.FoundEvent) (FoundAction, error) {
	a := FoundAction{ID: e.ID, At: e.At, Action: e.Action, Personal: e.Details["scope"] == "user"}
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
		if permissions, ok := e.Details["permissions"].(string); ok {
			allowed := permissions == "allow_all"
			a.AllowAll = &allowed
		}
		if e.Conversation != nil {
			return a, a.findChat(ctx, tx, user, *e.Conversation)
		}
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

func (a *FoundAction) findChat(ctx context.Context, tx *sql.Tx, user, conversation int64) error {
	var id int64
	var title string
	err := tx.QueryRowContext(ctx, `SELECT id, title FROM conversations
		WHERE id = ? AND owner_id = ? AND workspace_id = ? AND trashed_at IS NULL
		AND workspace_id NOT IN (SELECT id FROM suspended_workspaces)`, conversation, user, *a.WorkspaceID).Scan(&id, &title)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	a.Conversation, a.Name = &id, &title
	return nil
}

var ownNames = map[string]string{
	audit.TargetAccessToken:  `SELECT name FROM access_tokens WHERE id = ? AND user_id = ? AND created_at = ?`,
	audit.TargetSkill:        `SELECT title FROM skills WHERE id = ? AND user_id = ? AND created_at = ?`,
	audit.TargetAgentProfile: `SELECT title FROM agent_profiles WHERE id = ? AND user_id = ? AND created_at = ?`,
	audit.TargetRoutine:      `SELECT title FROM routines WHERE id = ? AND owner_id = ? AND created_at = ?`,
	audit.TargetConversation: `SELECT title FROM conversations WHERE id = ? AND owner_id = ? AND created_at = ?`,
}

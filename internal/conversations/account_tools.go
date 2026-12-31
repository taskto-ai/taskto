package conversations

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/suspension"
)

var (
	ErrAccountToolsOff = apierr.New(http.StatusForbidden, apierr.CodeConversationAccountToolsOff,
		"mail and calendar are off in this chat: only its owner turns them on, in the chat's menu under Mail and calendar")
	ErrAccountToolsRefused = apierr.New(http.StatusForbidden, apierr.CodeConversationAccountToolsRefused,
		"mail and calendar are read only in a private chat that its owner started and is in")
	errAccountToolsAsk = apierr.New(http.StatusConflict, apierr.CodeConversationAccountToolsAsk,
		"a chat with mail or calendar always asks before it acts: it can't allow everything")
	errAccountLink = apierr.New(http.StatusConflict, apierr.CodeConversationAccountLink,
		"a chat that has looked at mail or a calendar can't be linked in another chat: take the link out and send again")
	ErrAccountRoutine = apierr.New(http.StatusForbidden, apierr.CodeConversationAccountRoutine,
		"a chat that has looked at mail or a calendar can't propose or change a routine: the person asks for it in another chat")
)

func IsAccountTool(name string) bool {
	switch name {
	case "search_mail", "read_mail", "list_calendar_events":
		return true
	}
	return false
}

const accountToolsOn = `c.account_tools = 'on' AND c.origin_kind IS NULL AND c.cli_permissions = 'ask' AND c.tools_held = 0
	AND NOT EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id)`

func CheckAccountTools(ctx context.Context, q Querier, p Principal) error {
	now, err := PrivatePrincipalOf(ctx, q, p.Conversation)
	if errors.Is(err, ErrInactive) || err == nil && (now.Workspace != p.Workspace || now.User != p.User) {
		return ErrAccountToolsRefused
	}
	if err != nil {
		return err
	}
	var on, never bool
	err = q.QueryRowContext(ctx, `SELECT `+accountToolsOn+`, c.account_tools = 'never' OR c.origin_kind IS NOT NULL
		FROM conversations c WHERE c.id = ?`, p.Conversation).Scan(&on, &never)
	switch {
	case errors.Is(err, sql.ErrNoRows) || err == nil && never:
		return ErrAccountToolsRefused
	case err != nil:
		return err
	case !on:
		return ErrAccountToolsOff
	}
	return nil
}

type TxCheck func(ctx context.Context, tx *sql.Tx) error

func MarkAccountContent(ctx context.Context, sqlDB *sql.DB, p Principal, still TxCheck) (bool, error) {
	var marked bool
	err := db.Durable(ctx, sqlDB, func(ctx context.Context, conn *sql.Conn) error {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		res, err := tx.ExecContext(ctx, `UPDATE conversations SET owner_only_content = 1, account_content = 1
			WHERE id IN (SELECT c.id `+activeOwnerFrom+` AND c.workspace_id = ? AND c.owner_id = ? AND `+accountToolsOn+`)`,
			p.Conversation, p.Workspace, p.User)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n != 1 {
			return err
		}
		if err := still(ctx, tx); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		marked = true
		return nil
	})
	return marked, err
}

func inheritAccountContent(ctx context.Context, tx *sql.Tx, parent, child int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE conversations SET owner_only_content = 1, account_content = 1, cli_permissions = 'ask'
		WHERE id = ? AND EXISTS (SELECT 1 FROM conversations p WHERE p.id = ? AND p.account_content = 1)`, child, parent)
	return err
}

func HoldsAccountContent(ctx context.Context, q Querier, id int64) (bool, error) {
	var held bool
	err := q.QueryRowContext(ctx, `SELECT account_content = 1 FROM conversations WHERE id = ?`, id).Scan(&held)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return held, err
}

const accountToolsShown = `CASE WHEN c.owner_id = ?1 AND c.account_tools <> 'never'
	AND NOT EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id) AND (c.account_tools = 'on' OR EXISTS (
	SELECT 1 FROM integration_connections ic JOIN integrations i ON i.id = ic.integration_id
	WHERE i.workspace_id = c.workspace_id AND ic.user_id = c.owner_id AND i.disabled_at IS NULL
	AND i.provider IN ('google_gmail', 'google_calendar'))) THEN c.account_tools ELSE '' END`

func (s *Service) handleAccountTools(w http.ResponseWriter, r *http.Request) {
	c, ok := s.writable(w, r)
	if !ok {
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	if req.Enabled == nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "send enabled, true or false")
		return
	}
	user, workspace := caller(r)
	accounts := s.assistantAccounts.Load()
	if accounts == nil {
		serverError(w, r, errors.New("conversations: no account service"))
		return
	}
	done, err := accounts.InSession(w, r, func(ctx context.Context, tx *sql.Tx, _ int64) error {
		return setAccountTools(ctx, tx, Principal{Conversation: c.ID, Workspace: workspace, User: user}, *req.Enabled)
	})
	var refused *apierr.Error
	switch {
	case errors.As(err, &refused):
		apierr.WriteError(w, refused)
		return
	case err != nil:
		serverError(w, r, err)
		return
	case !done:
		return
	}
	if c, err = s.reach(r.Context(), workspace, user, c.ID); err != nil {
		conversationError(w, r, c, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func setAccountTools(ctx context.Context, tx *sql.Tx, p Principal, enabled bool) error {
	var before, permissions string
	var shared bool
	err := tx.QueryRowContext(ctx, `SELECT c.account_tools, c.cli_permissions,
		c.origin_kind IS NOT NULL OR c.tools_held = 1 OR EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id)
		FROM conversations c WHERE c.trashed_at IS NULL AND c.archived_at IS NULL AND c.id = ? AND c.workspace_id = ? AND c.owner_id = ?
		AND `+suspension.NotSuspendedSQL(`c.workspace_id`)+`
		AND EXISTS (SELECT 1 FROM memberships m WHERE m.workspace_id = c.workspace_id AND m.user_id = c.owner_id)`,
		p.Conversation, p.Workspace, p.User).Scan(&before, &permissions, &shared)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.New(http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
	}
	if err != nil {
		return err
	}
	if enabled && (before == "never" || shared) {
		return ErrAccountToolsRefused
	}
	if enabled && permissions != "ask" {
		return errAccountToolsAsk
	}
	if enabled == (before == "on") {
		return nil
	}
	after := "off"
	if enabled {
		after = "on"
	}
	if _, err := tx.ExecContext(ctx, `UPDATE conversations SET account_tools = ? WHERE id = ?`, after, p.Conversation); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: p.Workspace, Actor: p.User, Action: audit.ConversationAccountToolsChanged,
		TargetType: audit.TargetUser, Target: p.User, Details: audit.Details{"enabled": enabled}})
}

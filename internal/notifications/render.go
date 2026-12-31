package notifications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/suspension"
)

type Item struct {
	ID          int64             `json:"id"`
	WorkspaceID int64             `json:"workspace_id"`
	Kind        string            `json:"kind"`
	Params      map[string]string `json:"params,omitempty"`
	Target      Target            `json:"target"`
	Read        bool              `json:"read"`
	CreatedAt   string            `json:"created_at"`
}

type Target struct {
	Section string `json:"section"`
	Item    string `json:"item,omitempty"`
}

type stored struct {
	id, userID, workspaceID int64
	kind                    string
	ref                     Ref
	createdAt               string
	read                    bool
}

const storedColumns = `id, user_id, workspace_id, kind, ref, created_at, read_at IS NOT NULL`

func scanStored(row interface{ Scan(...any) error }) (stored, error) {
	var n stored
	var ref string
	if err := row.Scan(&n.id, &n.userID, &n.workspaceID, &n.kind, &ref, &n.createdAt, &n.read); err != nil {
		return stored{}, err
	}
	if err := json.Unmarshal([]byte(ref), &n.ref); err != nil {
		return stored{}, fmt.Errorf("notification %d: ref: %w", n.id, err)
	}
	return n, nil
}

type reader struct {
	permissionDeadline time.Time
	pending            map[chat]pendingQuestions
	s                  *Service
	access             *access.Checker
	db                 access.Querier
	userID             int64
	effectDetails      bool
}

func (s *Service) readerFor(userID int64) *reader {
	return &reader{s: s, access: s.access, db: s.db, userID: userID}
}

func (s *Service) readerIn(tx *sql.Tx, userID int64) *reader {
	return &reader{s: s, access: s.access.On(tx), db: tx, userID: userID}
}

func (r *reader) item(ctx context.Context, n stored) (Item, error) {
	it := Item{ID: n.id, WorkspaceID: n.workspaceID, Read: n.read, CreatedAt: n.createdAt}
	suspended, err := suspension.Is(ctx, r.db, n.workspaceID)
	if err != nil {
		return Item{}, err
	}
	if suspended {
		it.Kind, it.Target = KindChanged, Target{Section: "home"}
		return it, nil
	}
	params, target, ok, err := r.describe(ctx, n)
	if err != nil {
		return Item{}, err
	}
	if !ok {
		it.Kind, it.Target = KindChanged, Target{Section: "home"}
		return it, nil
	}
	it.Kind, it.Params, it.Target = n.kind, params, target
	return it, nil
}

const ActionSwitchAccount = "switch_cli_account"

func AssistantSwitchSQL(token, start string) string {
	grant, request := token+`.assistant`, start+`.request`
	return `json_extract(` + request + `,'$.action')='` + ActionSwitchAccount + `' AND json_extract(` + grant + `,'$.cli_accounts')=1
 AND json_extract(` + grant + `,'$.cli')='ask' AND json_extract(` + grant + `,'$.open')<>'blocked'
 AND EXISTS(SELECT 1 FROM assistant_starts o JOIN conversations c ON c.id=o.conversation_id
 WHERE c.id=CAST(json_extract(` + request + `,'$.conversation') AS INTEGER) AND o.token_id=` + start + `.token_id AND o.revision=` + start + `.revision
 AND o.accepted_cli IS NOT NULL AND o.state='started' AND o.concluded=0 AND c.tools_held=1 AND c.archived_at IS NULL AND c.trashed_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM conversation_members m WHERE m.conversation_id=c.id))`
}

func AssistantRequestSQL(token, start string) string {
	return `((` + AssistantConversationSQL(token, start) + `) OR (` + AssistantSwitchSQL(token, start) + `)
 OR (json_extract(` + token + `.assistant,'$.routines')=1 AND json_extract(` + start + `.request,'$.routine') IS NOT NULL))`
}

func AssistantConversationSQL(token, start string) string {
	grant, request := token+`.assistant`, start+`.request`
	open, cli, provider := `json_extract(`+grant+`,'$.open')`, `coalesce(json_extract(`+grant+`,'$.cli'),'')`, `coalesce(json_extract(`+request+`,'$.provider'),'')`
	return `json_extract(` + request + `,'$.action') IS NULL AND CASE WHEN ` + provider + ` LIKE 'cli-%' THEN ` + cli + `='ask' AND ` + open + `<>'blocked' ELSE ` + open + `='ask' END`
}

func (r *reader) describeAccount(ctx context.Context, p map[string]string) error {
	return r.access.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
		if p["action"] == ActionSwitchAccount {
			var title string
			if err := tx.QueryRowContext(ctx, `SELECT title FROM conversations WHERE id=? AND owner_id=?`, p["conversation"], r.userID).Scan(&title); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			p["title"] = title
		}
		var label string
		var number int64
		err := tx.QueryRowContext(ctx, `SELECT label,slot FROM cli_accounts WHERE user_id=? AND state='connected' AND slot IS NOT NULL
 AND cli||CASE WHEN slot>1 THEN '-'||slot ELSE '' END||'.'||generation=?`, r.userID, p["account"]).Scan(&label, &number)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		p["account_label"], p["account_number"] = label, strconv.FormatInt(number, 10)
		return err
	})
}

func (r *reader) actorName(ctx context.Context, workspace, user int64) (string, error) {
	if user == 0 {
		return "", nil
	}
	var name string
	err := r.db.QueryRowContext(ctx, `SELECT u.name FROM users u
		JOIN memberships m ON m.user_id = u.id AND m.workspace_id = ? WHERE u.id = ?`, workspace, user).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

func requestParams(raw string) (map[string]string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return nil, err
	}
	p := map[string]string{}
	for name, value := range fields {
		if name != "attachments" {
			var text string
			if err := json.Unmarshal(value, &text); err != nil {
				return nil, err
			}
			p[name] = text
			continue
		}
		var files []struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(value, &files); err != nil {
			return nil, err
		}
		paths := make([]string, len(files))
		for i, f := range files {
			paths[i] = f.Path
		}
		p["files"] = strings.Join(paths, "\n")
	}
	return p, nil
}

func (r *reader) describe(ctx context.Context, n stored) (params map[string]string, target Target, ok bool, err error) {
	switch n.kind {
	case KindAssistantRequest:
		var name, host, raw string
		err := r.access.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT t.name,json_extract(t.assistant,'$.host'),a.request FROM assistant_starts a
 JOIN access_tokens t ON t.id=a.token_id AND t.scope_revision=a.revision
 JOIN users u ON u.id=t.user_id AND u.disabled_at IS NULL
 JOIN memberships m ON m.user_id=t.user_id AND m.workspace_id=t.workspace_id
 WHERE a.id=? AND t.user_id=? AND t.workspace_id=? AND a.state='pending'
 AND a.expires_at>? AND (t.expires_at IS NULL OR t.expires_at>?) AND t.created_at>? AND `+AssistantRequestSQL(`t`, `a`),
				n.ref.Approval, r.userID, n.workspaceID, r.s.now(), r.s.now(), r.s.tokenBorn()).Scan(&name, &host, &raw)
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil, Target{}, false, nil
		}
		if err != nil {
			return nil, Target{}, false, err
		}
		p, err := requestParams(raw)
		if err != nil {
			return nil, Target{}, false, err
		}
		if p["account"] != "" {
			if err := r.describeAccount(ctx, p); err != nil {
				return nil, Target{}, false, err
			}
		}
		if p["routine"] != "" {
			var title, prompt, provider, model, calendar, onceOn, endDate string
			err = r.access.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
				return tx.QueryRowContext(ctx, `SELECT title,prompt,provider,model_id,calendar,once_on,end_date FROM routines
 WHERE id=? AND owner_id=? AND workspace_id=? AND version=?`, p["routine"], r.userID, n.workspaceID, p["version"]).Scan(&title, &prompt, &provider, &model, &calendar, &onceOn, &endDate)
			})
			if errors.Is(err, sql.ErrNoRows) {
				return nil, Target{}, false, nil
			}
			if err != nil {
				return nil, Target{}, false, err
			}
			p["once_on"], p["end_date"] = onceOn, endDate
			p["title"], p["prompt"], p["provider"], p["model"], p["calendar"] = title, prompt, provider, model, calendar
		}
		p["client"], p["host"], p["request"] = name, host, strconv.FormatInt(n.ref.Approval, 10)
		return p, Target{Section: "notifications"}, true, nil
	case KindApprovalRequested:
		var table string
		switch n.ref.ApprovalType {
		case "integration":
			table = "app_integration_approvals"
		case "data_source":
			table = "app_data_source_approvals"
		default:
			return nil, Target{}, false, nil
		}
		var app string
		err := r.access.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT ap.name FROM `+table+` a
			JOIN apps ap ON ap.id = a.app_id JOIN spaces sp ON sp.id = ap.space_id
			JOIN memberships m ON m.workspace_id = sp.workspace_id AND m.user_id = ? AND m.role = 'admin'
			JOIN users u ON u.id = m.user_id AND u.disabled_at IS NULL
			WHERE a.id = ? AND a.status = 'requested' AND sp.workspace_id = ?`, r.userID, n.ref.Approval, n.workspaceID).Scan(&app)
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil, Target{}, false, nil
		}
		if err != nil {
			return nil, Target{}, false, err
		}
		return map[string]string{"app": app}, Target{Section: "admin", Item: "integration-approvals"}, true, nil

	case KindDocumentMention:
		var path sql.NullString
		var comment sql.NullInt64
		sp, err := r.access.CheckWith(ctx, r.userID, n.ref.Space, `t.path, c.id`, `
			LEFT JOIN document_threads t ON t.id = ? AND t.space_id = s.id AND t.workspace_id = s.workspace_id AND t.space_generation = s.generation
			AND NOT EXISTS (SELECT 1 FROM document_removals d WHERE d.space_id = t.space_id AND d.space_generation = t.space_generation AND d.path = t.path AND d.id > t.removal_seq)
			LEFT JOIN document_comments c ON c.id = ? AND c.thread_id = t.id`, []any{n.ref.Thread, n.ref.Comment}, &path, &comment)
		if errors.Is(err, access.ErrNotFound) || err == nil && (sp.WorkspaceID != n.workspaceID || !path.Valid || !comment.Valid) {
			return nil, Target{}, false, nil
		}
		if err != nil {
			return nil, Target{}, false, err
		}
		by, err := r.actorName(ctx, n.workspaceID, n.ref.User)
		if err != nil {
			return nil, Target{}, false, err
		}
		return map[string]string{"title": path.String, "by": by, "space": sp.Name}, Target{Section: "knowledge", Item: strconv.FormatInt(sp.ID, 10) + ":" + path.String}, true, nil
	case KindCardAssigned, KindCardComment, KindCardMention, KindCardDue, KindCardOverdue:
		var title, due, col, boardArchived, board sql.NullString
		var assignee sql.NullInt64
		var agent sql.NullBool
		sp, err := r.access.CheckWith(ctx, r.userID, n.ref.Space, `c.title, c.due, c.col, c.assignee_id, c.assignee_agent, b.archived_at, b.name`, `
			LEFT JOIN boards b ON b.id = ? AND b.space_id = s.id
			LEFT JOIN cards c ON c.id = ? AND c.board_id = b.id`,
			[]any{n.ref.Board, n.ref.Card}, &title, &due, &col, &assignee, &agent, &boardArchived, &board)
		if errors.Is(err, access.ErrNotFound) || err == nil && (sp.WorkspaceID != n.workspaceID || !title.Valid) {
			return nil, Target{}, false, nil
		}
		if err != nil {
			return nil, Target{}, false, err
		}
		item := strconv.FormatInt(sp.ID, 10) + ":" + strconv.FormatInt(n.ref.Board, 10) + ":" + strconv.FormatInt(n.ref.Card, 10)
		params := map[string]string{"title": title.String, "board": board.String}
		if n.kind == KindCardAssigned || n.kind == KindCardComment || n.kind == KindCardMention {
			by, err := r.actorName(ctx, n.workspaceID, n.ref.User)
			if err != nil {
				return nil, Target{}, false, err
			}
			params["by"] = by
		}
		if n.kind == KindCardDue || n.kind == KindCardOverdue {
			if !due.Valid || due.String != n.ref.Due || sp.ArchivedAt != nil || boardArchived.Valid ||
				agent.Bool || !assignee.Valid || assignee.Int64 != r.userID ||
				col.String == "done" || col.String == "archived" {
				return nil, Target{}, false, nil
			}
			params["due"] = due.String
		}
		return params, Target{Section: "boards", Item: item}, true, nil
	case KindIntegrationEvent, KindMailboxLoginRefused, KindMailboxStalled:
		mailbox := n.kind != KindIntegrationEvent
		var name string
		var err error
		if n.ref.Message != 0 || mailbox {
			err = r.db.QueryRowContext(ctx, `SELECT i.display_name FROM integrations i
				JOIN memberships m ON m.workspace_id = i.workspace_id AND m.user_id = ? AND m.role = 'admin'
				WHERE i.id = ? AND i.workspace_id = ?`, r.userID, n.ref.Integration, n.workspaceID).Scan(&name)
		} else {
			err = r.db.QueryRowContext(ctx, `SELECT i.display_name FROM integration_events e
				JOIN integrations i ON i.id = e.integration_id
				JOIN memberships m ON m.workspace_id = i.workspace_id AND m.user_id = ? AND m.role = 'admin'
				WHERE e.id = ? AND i.id = ? AND i.workspace_id = ?`, r.userID, n.ref.Event, n.ref.Integration, n.workspaceID).Scan(&name)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil, Target{}, false, nil
		}
		if err != nil {
			return nil, Target{}, false, err
		}
		target := Target{Section: "admin", Item: "integration-events"}
		if mailbox {
			target.Item = "integrations"
		}
		return map[string]string{"integration": name}, target, true, nil
	case KindRoutineDisabled:
		if n.ref.Routine == 0 {
			return r.routinesRestored(ctx, n)
		}
		var title, reason string
		err := r.db.QueryRowContext(ctx, `SELECT routines.title, routines.paused_reason FROM routines
			JOIN memberships m ON m.workspace_id = routines.workspace_id AND m.user_id = routines.owner_id
			WHERE routines.id = ? AND routines.owner_id = ? AND routines.workspace_id = ?`,
			n.ref.Routine, r.userID, n.workspaceID).Scan(&title, &reason)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, Target{}, false, nil
		}
		if err != nil {
			return nil, Target{}, false, err
		}
		return map[string]string{"title": title, "reason": reason}, Target{Section: "conversations", Item: "routines:" + strconv.FormatInt(n.ref.Routine, 10)}, true, nil
	case KindBudgetReached, KindBudgetMemberReached:
		if n.ref.Percent != 80 && n.ref.Percent != 100 {
			return nil, Target{}, false, nil
		}
		params := map[string]string{"percent": strconv.FormatInt(n.ref.Percent, 10)}
		if n.kind == KindBudgetMemberReached {
			var name string
			err := r.db.QueryRowContext(ctx, `SELECT u.name FROM memberships admin
				JOIN memberships m ON m.workspace_id = admin.workspace_id JOIN users u ON u.id = m.user_id
				WHERE admin.workspace_id = ? AND admin.user_id = ? AND admin.role = 'admin' AND m.user_id = ?`,
				n.workspaceID, r.userID, n.ref.User).Scan(&name)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, Target{}, false, nil
			}
			if err != nil {
				return nil, Target{}, false, err
			}
			params["name"] = name
		} else {
			var member bool
			if err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships WHERE workspace_id = ? AND user_id = ?)`, n.workspaceID, r.userID).Scan(&member); err != nil || !member {
				return nil, Target{}, false, err
			}
		}
		return params, Target{Section: "home"}, true, nil
	case KindRoutineFinished, KindRoutineFailed:
		var title, refused string
		var note sql.NullString
		var conversation sql.NullInt64
		err := r.db.QueryRowContext(ctx, `SELECT routines.title, rr.note,
			CASE WHEN EXISTS (SELECT 1 FROM conversations c WHERE c.id = rr.conversation_id AND c.trashed_at IS NOT NULL) THEN NULL ELSE rr.conversation_id END,
			CASE WHEN rr.state = 'failed' AND rr.error_code = ? THEN rr.refused_class ELSE '' END
			FROM routines JOIN routine_runs rr ON rr.routine_id = routines.id
			JOIN memberships m ON m.workspace_id = routines.workspace_id AND m.user_id = routines.owner_id
			WHERE routines.id = ? AND rr.id = ? AND routines.owner_id = ? AND routines.workspace_id = ?`,
			string(apierr.CodeAgentApprovalUnavailable), n.ref.Routine, n.ref.Run, r.userID, n.workspaceID).Scan(&title, &note, &conversation, &refused)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, Target{}, false, nil
		}
		if err != nil {
			return nil, Target{}, false, err
		}
		params := map[string]string{"title": title}
		if note.Valid && note.String != "" {
			params["note"] = note.String
		}
		if refused != "" {
			params["reason"] = string(apierr.CodeAgentApprovalUnavailable)
			params["class"] = refused
		}
		target := Target{Section: "home"}
		if conversation.Valid {
			target = Target{Section: "conversations", Item: strconv.FormatInt(conversation.Int64, 10)}
		}
		return params, target, true, nil
	case KindNodeNewAddress, KindNodeWake:
		var name string
		query, args := `SELECT n.name FROM nodes n JOIN memberships m ON m.user_id = n.user_id AND m.workspace_id = ?
			WHERE n.id = ? AND n.user_id = ? AND n.confirmed_at IS NOT NULL AND n.removed_at IS NULL`, []any{n.workspaceID, n.ref.Node, r.userID}
		if n.kind == KindNodeWake {
			query = `SELECT n.name FROM nodes n JOIN conversations c ON c.id = ? AND c.owner_id = n.user_id AND c.workspace_id = ? AND c.trashed_at IS NULL
				JOIN memberships m ON m.user_id = n.user_id AND m.workspace_id = c.workspace_id
				WHERE n.id = ? AND n.user_id = ? AND n.confirmed_at IS NOT NULL AND n.removed_at IS NULL`
			args = []any{n.ref.Conversation, n.workspaceID, n.ref.Node, r.userID}
		}
		if err := r.db.QueryRowContext(ctx, query, args...).Scan(&name); errors.Is(err, sql.ErrNoRows) {
			return nil, Target{}, false, nil
		} else if err != nil {
			return nil, Target{}, false, err
		}
		if n.kind == KindNodeWake {
			return map[string]string{"name": name}, Target{Section: "conversations", Item: strconv.FormatInt(n.ref.Conversation, 10)}, true, nil
		}
		return map[string]string{"name": name, "address": n.ref.Address}, Target{Section: "settings", Item: "computers"}, true, nil
	case KindSignInFound:
		target, ok, err := r.foundSignIn(ctx, n)
		return nil, target, ok, err
	case KindPermission:
		return r.permission(ctx, n)
	case KindQuestion:
		return r.question(ctx, n)
	case KindConversationFinished, KindConversationBrowser:
		return r.turnNotice(ctx, n)
	case KindConversationHeldParts:
		return r.heldParts(ctx, n)
	case KindLimitWaitEnded, KindConversationShared, KindConversationReminder, KindConversationNote, KindConversationMention:
		if r.s.conversations == nil || (n.kind != KindConversationShared && n.ref.ConversationRuntime <= 0) {
			return nil, Target{}, false, nil
		}
		title, owner, readable, err := r.s.conversations.ReadableIn(ctx, r.db, n.workspaceID, r.userID, n.ref.Conversation, n.ref.ConversationRuntime)
		if err != nil || !readable {
			return nil, Target{}, false, err
		}
		params := map[string]string{"title": title, "owner": owner}
		if n.kind == KindConversationMention {
			by, err := r.actorName(ctx, n.workspaceID, n.ref.User)
			if err != nil {
				return nil, Target{}, false, err
			}
			params = map[string]string{"title": title, "by": by}
		}
		return params, Target{Section: "conversations", Item: strconv.FormatInt(n.ref.Conversation, 10)}, true, nil
	case KindAppReminder:
		if r.s.reminders == nil {
			return nil, Target{}, false, nil
		}
		text, shown, err := r.s.reminders.ReminderText(ctx, r.access, r.userID, n.workspaceID, n.ref)
		if err != nil || !shown {
			return nil, Target{}, false, err
		}
		return map[string]string{"app": text.App, "title": text.Title},
			Target{Section: "apps", Item: strconv.FormatInt(text.Space, 10) + "-" + strconv.FormatInt(n.ref.App, 10)}, true, nil
	case KindGalleryReviewed:
		var kind, state string
		err := r.db.QueryRowContext(ctx, `SELECT kind,state FROM gallery_reviews WHERE workspace_id=? AND author=? AND id=? AND state<>'pending'`, n.workspaceID, r.userID, n.ref.Submission).Scan(&kind, &state)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, Target{}, false, nil
		}
		if err != nil {
			return nil, Target{}, false, err
		}
		if kind == "skill" {
			return map[string]string{"decision": state}, Target{Section: "settings", Item: "skills"}, true, nil
		}
		return nil, Target{Section: "apps", Item: "templates"}, true, nil
	case KindPublicationForm:
		app := strconv.FormatInt(n.ref.App, 10)
		var title, name string
		var shown bool
		err := r.access.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
			err := tx.QueryRowContext(ctx, `SELECT p.title FROM publications p
				JOIN spaces s ON s.id = p.space_id AND s.generation = p.space_generation AND s.workspace_id = p.workspace_id AND s.archived_at IS NULL
				WHERE p.id = ? AND p.kind = 'app_form' AND p.revoked_at IS NULL AND p.created_by = ?
				AND p.workspace_id = ? AND p.space_id = ? AND substr(p.subject, 1, ?) = ?`,
				n.ref.Publication, r.userID, n.workspaceID, n.ref.Space, len(app)+1, app+":").Scan(&title)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			sp, acc, appName, err := snap.AppNamed(ctx, r.userID, n.ref.Space, n.ref.App)
			if errors.Is(err, access.ErrNotFound) || errors.Is(err, access.ErrAppNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			name, shown = appName, acc.View && sp.WorkspaceID == n.workspaceID
			return nil
		})
		if err != nil || !shown {
			return nil, Target{}, false, err
		}
		return map[string]string{"title": title, "app": name}, Target{Section: "apps", Item: strconv.FormatInt(n.ref.Space, 10) + "-" + app}, true, nil
	case KindAppEffectFailed, KindAppScheduleFailed:
		sp, acc, name, err := r.access.AppNamed(ctx, r.userID, n.ref.Space, n.ref.App)
		if errors.Is(err, access.ErrNotFound) || errors.Is(err, access.ErrAppNotFound) {
			return nil, Target{}, false, nil
		}
		if err != nil {
			return nil, Target{}, false, err
		}
		if !acc.View || sp.WorkspaceID != n.workspaceID {
			return nil, Target{}, false, nil
		}
		params := map[string]string{"app": name}
		if n.kind == KindAppEffectFailed && r.effectDetails && r.s.effects != nil {
			detail, err := r.s.effects.EffectNotice(ctx, r.access, r.userID, n.workspaceID, n.ref)
			if err != nil {
				return nil, Target{}, false, err
			}
			if detail.RecordID != 0 {
				params["record"] = detail.Record
				params["record_type"] = detail.RecordType
				params["record_id"] = strconv.FormatInt(detail.RecordID, 10)
				params["effect_kind"] = detail.Kind
			}
		}
		return params, Target{Section: "apps", Item: strconv.FormatInt(n.ref.Space, 10) + "-" + strconv.FormatInt(n.ref.App, 10)}, true, nil
	}
	return nil, Target{}, false, nil
}

func (r *reader) heldParts(ctx context.Context, n stored) (map[string]string, Target, bool, error) {
	if r.s.conversations == nil {
		return nil, Target{}, false, nil
	}
	title, _, readable, err := r.s.conversations.ReadableIn(ctx, r.db, n.workspaceID, r.userID, n.ref.Conversation, 0)
	if err != nil || !readable {
		return nil, Target{}, false, err
	}
	var pending bool
	err = r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations c
		WHERE c.id = ?1 AND c.workspace_id = ?2 AND c.owner_id = ?3 AND c.trashed_at IS NULL
		AND c.owner_only_scan = 0 AND c.reader_hold_from IS NOT NULL AND c.reader_parts_shown_at IS NULL
		AND EXISTS (SELECT 1 FROM conversation_members m WHERE m.conversation_id = c.id))`,
		n.ref.Conversation, n.workspaceID, r.userID).Scan(&pending)
	if err != nil || !pending {
		return nil, Target{}, false, err
	}
	return map[string]string{"title": title}, Target{Section: "conversations", Item: strconv.FormatInt(n.ref.Conversation, 10)}, true, nil
}

func (r *reader) routinesRestored(ctx context.Context, n stored) (map[string]string, Target, bool, error) {
	var member bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships WHERE workspace_id = ? AND user_id = ?)`, n.workspaceID, r.userID).Scan(&member)
	if err != nil || !member {
		return nil, Target{}, false, err
	}
	return map[string]string{"reason": n.ref.Result}, Target{Section: "conversations", Item: "routines"}, true, nil
}

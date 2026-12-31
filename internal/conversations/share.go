package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/providers"
)

const maxMembers = 50

type Member struct {
	User    Person `json:"user"`
	Role    string `json:"role"`
	AddedAt string `json:"added_at"`
}

type Members struct {
	Members []Member `json:"members"`
	Viewing []int64  `json:"viewing,omitempty"`
}

var (
	errNotWorkspaceMember = errors.New("not a member of the workspace")
	errMembersLimit       = errors.New("too many members")
	errNotShared          = errors.New("not shared with that person")
	errAlreadyShared      = errors.New("already shared with that person")
)

func (s *Service) Readable(ctx context.Context, workspace, user, id, runtimeID int64) (title, owner string, ok bool, err error) {
	return s.ReadableIn(ctx, s.db, workspace, user, id, runtimeID)
}

func (s *Service) ReadableIn(ctx context.Context, q access.Querier, workspace, user, id, runtimeID int64) (title, owner string, ok bool, err error) {
	c, err := reachIn(ctx, q, workspace, user, id)
	if errors.Is(err, errNotFound) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	if runtimeID != 0 && c.agentID != runtimeID {
		return "", "", false, nil
	}
	return c.Title, c.Owner.Name, true, nil
}

func (s *Service) hasOtherPeople(ctx context.Context, id int64) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?)`, id).Scan(&found)
	return found, err
}

func (s *Service) OthersCanRead(ctx context.Context, id int64) (bool, error) {
	return s.hasOtherPeople(ctx, id)
}

func (s *Service) toolsHeld(ctx context.Context, id int64) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT tools_held = 1 OR EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = c.id AND role = ?)
		FROM conversations c WHERE c.id = ?`, RoleParticipant, id).Scan(&found)
	return found, err
}

func (s *Service) settleTools(ctx context.Context, rt Runtime, c Conversation) error {
	var held bool
	if err := s.db.QueryRowContext(ctx, `SELECT tools_held = 1 FROM conversations WHERE id = ?`, c.ID).Scan(&held); err != nil || !held {
		return err
	}
	gateCtx, cancel := context.WithTimeout(ctx, s.admitLimit)
	defer cancel()
	release, err := s.gate.Change(gateCtx, c.ID)
	if err != nil {
		return nil
	}
	defer release()
	busy, err := rt.Busy(ctx, c.agentID)
	if err != nil || busy {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE conversations SET tools_held = 0
		WHERE id = ?1 AND NOT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?1 AND role = ?2)`, c.ID, RoleParticipant)
	return err
}

func (s *Service) changeSharing(w http.ResponseWriter, r *http.Request, id int64) (func(), bool) {
	ctx, cancel := context.WithTimeout(r.Context(), s.admitLimit)
	defer cancel()
	release, err := s.gate.Change(ctx, id)
	if err != nil {
		if r.Context().Err() == nil {
			apierr.Write(w, http.StatusConflict, apierr.CodeConversationBusy, "the conversation is in use: try again in a moment")
		}
		return nil, false
	}
	return release, true
}

func (s *Service) useSharing(w http.ResponseWriter, r *http.Request, id int64) (func(), bool) {
	ctx, cancel := context.WithTimeout(r.Context(), s.admitLimit)
	defer cancel()
	release, err := s.gate.Use(ctx, id)
	if err != nil {
		if r.Context().Err() == nil {
			slog.WarnContext(r.Context(), "conversations: the conversation's sharing was held until the time to admit a request ran out", "path", r.URL.Path, "err", err)
			unavailable(w)
		}
		return nil, false
	}
	return release, true
}

func isCLIProvider(provider string) bool {
	return strings.HasPrefix(provider, providers.CLIProviderPrefix)
}

func (s *Service) refuseSharedCLI(w http.ResponseWriter, r *http.Request, id int64, provider string) bool {
	if !onOwnersLogin(provider) {
		return false
	}
	held, err := s.toolsHeld(r.Context(), id)
	if err != nil {
		serverError(w, r, err)
		return true
	}
	if held {
		writeSharedCLI(w)
	}
	return held
}

func writeSharedCLI(w http.ResponseWriter) {
	apierr.Write(w, http.StatusConflict, apierr.CodeConversationSharedCLI,
		"a conversation on a CLI model or a model on a computer can't have participants: its turns use the owner's own login or computer")
}

func stillReaches(ctx context.Context, tx *sql.Tx, c Conversation, actor int64) error {
	var same bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 `+reachFrom+`
		WHERE c.id = ?3 AND c.owner_id = ?4 AND c.agent_id = ?5 AND `+reachWhere+`)`,
		actor, c.WorkspaceID, c.ID, c.Owner.ID, c.agentID).Scan(&same); err != nil {
		return err
	}
	if !same {
		return errNotFound
	}
	return nil
}

func (s *Service) members(ctx context.Context, c Conversation) (Members, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Members{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := stillReaches(ctx, tx, c, c.viewer); err != nil {
		return Members{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT u.id, u.name, m.role, m.added_at, u.disabled_at IS NULL
		FROM conversation_members m
		JOIN users u ON u.id = m.user_id
		WHERE m.conversation_id = ?
		ORDER BY m.added_at, u.id`, c.ID)
	if err != nil {
		return Members{}, err
	}
	defer rows.Close()
	out := Members{Members: []Member{}}
	eligible := []int64{c.Owner.ID}
	for rows.Next() {
		var m Member
		var enabled bool
		if err := rows.Scan(&m.User.ID, &m.User.Name, &m.Role, &m.AddedAt, &enabled); err != nil {
			return Members{}, err
		}
		out.Members = append(out.Members, m)
		if enabled {
			eligible = append(eligible, m.User.ID)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range eligible {
		if len(s.viewing[streamViewer{c.WorkspaceID, c.ID, c.agentID, id}]) > 0 {
			out.Viewing = append(out.Viewing, id)
		}
	}
	return out, rows.Err()
}

func (s *Service) member(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, id, user int64) (Member, error) {
	var m Member
	err := q.QueryRowContext(ctx, `SELECT u.id, u.name, m.role, m.added_at
		FROM conversation_members m JOIN users u ON u.id = m.user_id
		WHERE m.conversation_id = ? AND m.user_id = ?`, id, user).Scan(&m.User.ID, &m.User.Name, &m.Role, &m.AddedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Member{}, errNotShared
	}
	return m, err
}

func (s *Service) share(ctx context.Context, c Conversation, actor, target int64, role string, ifNew bool) (Member, error) {
	return s.shareThen(ctx, c, actor, target, role, ifNew, PrivateReadsRead, nil)
}

func (s *Service) shareThen(ctx context.Context, c Conversation, actor, target int64, role string, ifNew bool, seen PrivateReads, beforeCommit func(context.Context) error) (Member, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Member{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if actor != c.Owner.ID {
		return Member{}, errNotFound
	}
	if err := stillReaches(ctx, tx, c, actor); err != nil {
		return Member{}, err
	}
	var bound bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM skill_folders WHERE conversation_id=?)", c.ID).Scan(&bound); err != nil {
		return Member{}, err
	}
	if bound {
		return Member{}, errNotFound
	}
	if held, err := holdsOwnerOnly(ctx, tx, c.ID); err != nil {
		return Member{}, err
	} else if held {
		return Member{}, errOwnerOnlyContent
	}
	if err := ConfirmPrivateReads(ctx, tx, c.ID, seen); err != nil {
		return Member{}, err
	}
	var inWorkspace bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships JOIN users ON users.id = memberships.user_id WHERE workspace_id = ? AND user_id = ? AND users.disabled_at IS NULL)`,
		c.WorkspaceID, target).Scan(&inWorkspace); err != nil {
		return Member{}, err
	}
	if !inWorkspace {
		return Member{}, errNotWorkspaceMember
	}
	event := audit.Event{Workspace: c.WorkspaceID, TargetType: audit.TargetConversation, Target: c.ID}
	var current string
	err = tx.QueryRowContext(ctx, `SELECT role FROM conversation_members WHERE conversation_id = ? AND user_id = ?`, c.ID, target).Scan(&current)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM conversation_members WHERE conversation_id = ?`, c.ID).Scan(&count); err != nil {
			return Member{}, err
		}
		if count >= maxMembers {
			return Member{}, errMembersLimit
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, ?, ?)`,
			c.ID, target, role, actor); err != nil {
			return Member{}, err
		}
		event.Action, event.Details = audit.ConversationShared, audit.Details{"user_id": target, "role": role}
		if err := audit.Record(ctx, tx, event); err != nil {
			return Member{}, err
		}
		if err := notifications.Add(ctx, tx, notifications.Notice{
			UserID: target, WorkspaceID: c.WorkspaceID, Kind: notifications.KindConversationShared,
			Ref: notifications.Ref{Conversation: c.ID},
		}); err != nil {
			return Member{}, err
		}
		if beforeCommit != nil {
			if err := beforeCommit(ctx); err != nil {
				return Member{}, err
			}
		}
	case err != nil:
		return Member{}, err
	case ifNew:
		return Member{}, errAlreadyShared
	case current != role:
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_members SET role = ? WHERE conversation_id = ? AND user_id = ?`,
			role, c.ID, target); err != nil {
			return Member{}, err
		}
		event.Action, event.Details = audit.ConversationShareChanged, audit.Details{"user_id": target, "role": role}
		if err := audit.Record(ctx, tx, event); err != nil {
			return Member{}, err
		}
	}
	m, err := s.member(ctx, tx, c.ID, target)
	if err != nil {
		return Member{}, err
	}
	return m, tx.Commit()
}

func (s *Service) unshare(ctx context.Context, c Conversation, actor, target int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if actor != c.Owner.ID && actor != target {
		return errNotFound
	}
	if err := stillReaches(ctx, tx, c, actor); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM conversation_members WHERE conversation_id = ? AND user_id = ?`, c.ID, target)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errNotShared
	}
	if err := audit.Record(ctx, tx, audit.Event{Workspace: c.WorkspaceID, Action: audit.ConversationUnshared,
		TargetType: audit.TargetConversation, Target: c.ID, Details: audit.Details{"user_id": target}}); err != nil {
		return err
	}
	return tx.Commit()
}

func memberInPath(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
	if err != nil || id < 1 {
		apierr.Write(w, http.StatusNotFound, apierr.CodeMemberNotFound, "member not found")
		return 0, false
	}
	return id, true
}

func (s *Service) handleMembers(w http.ResponseWriter, r *http.Request) {
	c, ok := s.conversationInPath(w, r)
	if !ok {
		return
	}
	list, err := s.members(r.Context(), c)
	if errors.Is(err, errNotFound) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

type ShareAvailability struct {
	PrivateAttachments bool                `json:"private_attachments"`
	PrivateReads       PrivateReads        `json:"private_reads"`
	PrivateReadsCauses []PrivateReadsCause `json:"private_reads_causes" apitypes:"nonnull"`
}

func (s *Service) handleShareAvailability(w http.ResponseWriter, r *http.Request) {
	c, ok := s.ownedInPath(w, r)
	if !ok {
		return
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	attached, err := s.hasPrivateAttachments(r.Context(), rt, c, s.heldWithoutWriting)
	if errors.Is(err, errClassifyBusy) {
		attached, err = true, nil
	}
	if err != nil {
		conversationError(w, r, c, err)
		return
	}
	current, ok := s.ownedInPath(w, r)
	if !ok {
		return
	}
	if current.ID != c.ID || current.Owner.ID != c.Owner.ID || current.agentID != c.agentID {
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
		return
	}
	reads, err := privateMarksOf(r.Context(), s.db, c.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ShareAvailability{PrivateAttachments: attached, PrivateReads: reads.level(), PrivateReadsCauses: reads.causes()})
}

func (s *Service) currentTitle(ctx context.Context, id int64) (title string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT title FROM conversations WHERE id = ?`, id).Scan(&title)
	return title, err
}

func (s *Service) hasPrivateAttachments(ctx context.Context, rt Runtime, c Conversation, legacyHeld func(context.Context, Runtime, Conversation) (bool, error)) (bool, error) {
	var bound bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM skill_folders WHERE conversation_id=?)", c.ID).Scan(&bound); err != nil || bound {
		return bound, err
	}
	if held, err := legacyHeld(ctx, rt, c); held || err != nil {
		return held, err
	}
	scan := s.newCitationScan(c.WorkspaceID)
	title, err := s.currentTitle(ctx, c.ID)
	if err != nil {
		return false, err
	}
	if cited, err := scan.cites(ctx, c.Owner.ID, title); cited || err != nil {
		return cited, err
	}
	return s.matchEntries(ctx, rt, c, func(ctx context.Context, e entryView) (bool, error) {
		if e.readsFileSource() {
			return true, nil
		}
		if e.Kind == "taskto.input" {
			var input inputData
			if err := json.Unmarshal(e.Data, &input); err != nil {
				return false, err
			}
			if len(input.Attached) > 0 || len(input.Files) > 0 || input.Private {
				return true, nil
			}
		}
		return scan.entryCites(ctx, c.Owner.ID, e)
	})
}

func (s *Service) matchPrivateInput(ctx context.Context, rt Runtime, c Conversation, match func(inputData) bool) (bool, error) {
	return s.matchEntries(ctx, rt, c, func(_ context.Context, e entryView) (bool, error) {
		if e.Kind != "taskto.input" {
			return false, nil
		}
		var input inputData
		if err := json.Unmarshal(e.Data, &input); err != nil {
			return false, err
		}
		return match(input), nil
	})
}

func (s *Service) matchEntries(ctx context.Context, rt Runtime, c Conversation, match func(context.Context, entryView) (bool, error)) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	var before int64
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		entries, more, err := s.exportPageOf(ctx, rt, c, before)
		if err != nil {
			return false, err
		}
		for _, raw := range entries {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			var entry entryView
			if err := json.Unmarshal(raw, &entry); err != nil {
				return false, err
			}
			if found, err := match(ctx, entry); found || err != nil {
				return found, err
			}
		}
		if !more {
			return false, nil
		}
		if len(entries) == 0 {
			return false, errors.New("an empty entry page has a continuation")
		}
		first, err := entryID(entries[0])
		if err != nil || first < 1 || (before != 0 && first >= before) {
			return false, errors.New("the agent runtime's entries did not move back")
		}
		before = first
	}
}

func (s *Service) handleShare(w http.ResponseWriter, r *http.Request) {
	c, ok := s.ownedInPath(w, r)
	if !ok {
		return
	}
	target, ok := memberInPath(w, r)
	if !ok {
		return
	}
	var req struct {
		Role         string       `json:"role"`
		IfNew        bool         `json:"if_new"`
		PrivateReads PrivateReads `json:"private_reads"`
	}
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	if req.Role != RoleViewer && req.Role != RoleParticipant {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `role must be "viewer" or "participant"`)
		return
	}
	if target == c.Owner.ID {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "the owner already has the conversation: share it with someone else")
		return
	}
	releaseSharing, ok := s.changeSharing(w, r, c.ID)
	if !ok {
		return
	}
	defer releaseSharing()
	if !s.stillReadable(w, r, c) {
		return
	}
	if req.IfNew {
		var present bool
		if err := s.db.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ? AND user_id = ?)`,
			c.ID, target).Scan(&present); err != nil {
			serverError(w, r, err)
			return
		}
		if present {
			apierr.Write(w, http.StatusConflict, apierr.CodeConversationMemberExists, "that person already has this conversation shared with them")
			return
		}
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	if req.Role == RoleParticipant {
		done, err := s.holdModel(r.Context(), c.ID)
		if err != nil {
			if r.Context().Err() == nil {
				apierr.Write(w, http.StatusConflict, apierr.CodeConversationBusy, "the conversation's model is being changed: try again in a moment")
			}
			return
		}
		defer done()
		state, err := rt.Model(r.Context(), c.agentID)
		if err != nil && !hasNoModel(err) {
			conversationError(w, r, c, err)
			return
		}
		if err == nil && onOwnersLogin(state.Provider) {
			writeSharedCLI(w)
			return
		}
		held, err := s.toolsHeld(r.Context(), c.ID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		if !held {
			busy, err := rt.Busy(r.Context(), c.agentID)
			if err != nil {
				conversationError(w, r, c, err)
				return
			}
			if busy {
				apierr.Write(w, http.StatusConflict, apierr.CodeConversationBusy, "wait for the current turn to finish before adding a participant")
				return
			}
		}
	}
	others, err := s.hasOtherPeople(r.Context(), c.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if !others {
		busy, err := rt.Busy(r.Context(), c.agentID)
		if err != nil {
			conversationError(w, r, c, err)
			return
		}
		if busy {
			apierr.Write(w, http.StatusConflict, apierr.CodeConversationBusy, "wait for the current turn to finish before sharing")
			return
		}
	}
	attached, err := s.hasPrivateAttachments(r.Context(), rt, c, s.heldForOthers)
	if errors.Is(err, errClassifyBusy) {
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationBusy, "the conversation is in use: try again in a moment")
		return
	}
	if err != nil {
		conversationError(w, r, c, err)
		return
	}
	if attached {
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationPrivateAttachments, "conversations with folder skills or private attachments cannot be shared")
		return
	}
	user, _ := caller(r)
	var clearFailed error
	var beforeCommit func(context.Context) error
	if !others {
		beforeCommit = func(ctx context.Context) error {
			clearFailed = rt.ClearGuidance(ctx, c.agentID)
			return clearFailed
		}
	}
	m, err := s.shareThen(r.Context(), c, user, target, req.Role, req.IfNew, req.PrivateReads, beforeCommit)
	var refused *apierr.Error
	switch {
	case clearFailed != nil:
		conversationError(w, r, c, clearFailed)
	case errors.Is(err, errNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
	case errors.Is(err, errOwnerOnlyContent):
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationPrivateAttachments, "conversations with folder skills or private attachments cannot be shared")
	case errors.As(err, &refused):
		apierr.WriteError(w, refused)
	case errors.Is(err, errNotWorkspaceMember):
		apierr.Write(w, http.StatusNotFound, apierr.CodeMemberNotFound, "member not found")
	case errors.Is(err, errAlreadyShared):
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationMemberExists, "that person already has this conversation shared with them")
	case errors.Is(err, errMembersLimit):
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationMembersLimit,
			"a conversation can be shared with at most 50 people", apierr.Params{"max": maxMembers})
	case err != nil:
		serverError(w, r, err)
	default:
		writeJSON(w, http.StatusOK, m)
	}
}

func (s *Service) handleUnshare(w http.ResponseWriter, r *http.Request) {
	c, ok := s.conversationInPath(w, r)
	if !ok {
		return
	}
	target, ok := memberInPath(w, r)
	if !ok {
		return
	}
	user, _ := caller(r)
	if c.Role != RoleOwner && target != user {
		apierr.Write(w, http.StatusForbidden, apierr.CodeConversationReadOnly, "this conversation is shared with you to read: only its owner can remove other people")
		return
	}
	releaseSharing, ok := s.changeSharing(w, r, c.ID)
	if !ok {
		return
	}
	defer releaseSharing()
	switch err := s.unshare(r.Context(), c, user, target); {
	case errors.Is(err, errNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
	case errors.Is(err, errNotShared):
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationMemberGone, "that person doesn't have this conversation shared")
	case err != nil:
		serverError(w, r, err)
	default:
		s.endViewerStreams(c.ID, target)
		w.WriteHeader(http.StatusNoContent)
	}
}

func ReadableTitleTx(ctx context.Context, tx *sql.Tx, workspace, user, id int64) (string, error) {
	var title string
	err := tx.QueryRowContext(ctx, "SELECT c.title "+reachFrom+" WHERE c.id = ?3 AND "+reachWhere, user, workspace, id).Scan(&title)
	return title, err
}

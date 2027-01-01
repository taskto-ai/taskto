package conversations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/credscan"
)

type Suggestion struct {
	ID      int64  `json:"id"`
	Author  int64  `json:"author"`
	Content string `json:"content"`
}

type Suggestions struct {
	Suggestions []Suggestion `json:"suggestions" apitypes:"nonnull"`
	Archived    bool         `json:"archived"`
}

const suggestionBytes = 8192

func (s *Service) suggestions(w http.ResponseWriter, r *http.Request) {
	c, ok := s.conversationInPath(w, r)
	if !ok {
		return
	}
	user, _ := caller(r)
	if r.Method == http.MethodGet {
		rows, err := s.db.QueryContext(r.Context(), `SELECT id,author_id,content FROM conversation_suggestions
    WHERE conversation_id=? AND (author_id=? OR ?) ORDER BY id`, c.ID, user, user == c.Owner.ID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		defer rows.Close()
		out := Suggestions{Suggestions: []Suggestion{}, Archived: c.ArchivedAt != nil}
		for rows.Next() {
			var v Suggestion
			if err := rows.Scan(&v.ID, &v.Author, &v.Content); err != nil {
				serverError(w, r, err)
				return
			}
			out.Suggestions = append(out.Suggestions, v)
		}
		if err := rows.Err(); err != nil {
			serverError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	if c.Role != RoleViewer {
		apierr.Write(w, 403, apierr.CodeConversationReadOnly, "only a viewer can suggest a message")
		return
	}
	var req struct {
		Content string `json:"content"`
	}
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	if strings.TrimSpace(req.Content) == "" || len(req.Content) > suggestionBytes {
		apierr.Write(w, 400, apierr.CodeBadRequest, "invalid suggestion length")
		return
	}
	if credscan.Likely(req.Content) {
		apierr.Write(w, 400, apierr.CodeCredentialInMessage, "credential in suggestion")
		return
	}
	if allowed, _ := s.postLimiter.Take(fmt.Sprintf("suggest:%d:%d", c.ID, user)); !allowed {
		suggestionFull(w)
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	live, err := reachIn(ctx, tx, c.WorkspaceID, user, c.ID)
	if err != nil && !errors.Is(err, errNotFound) {
		serverError(w, r, err)
		return
	}
	if live.Role != RoleViewer || live.agentID != c.agentID || live.ArchivedAt != nil {
		suggestionGone(w)
		return
	}
	v := Suggestion{Author: user, Content: req.Content}
	err = tx.QueryRowContext(ctx, `INSERT INTO conversation_suggestions(conversation_id,author_id,content,created_at)
 SELECT ?1,?2,?3,?4 WHERE (SELECT count(*) FROM conversation_suggestions WHERE conversation_id=?1)<50
 AND (SELECT count(*) FROM conversation_suggestions WHERE conversation_id=?1 AND author_id=?2)<5 RETURNING id`, c.ID, user, v.Content, s.now().UnixMilli()).Scan(&v.ID)
	if errors.Is(err, sql.ErrNoRows) {
		suggestionFull(w)
		return
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func suggestionFull(w http.ResponseWriter) {
	apierr.Write(w, 429, apierr.CodeConversationRateLimited, "too many suggestions")
}
func suggestionGone(w http.ResponseWriter) {
	apierr.Write(w, 404, apierr.CodeConversationNotFound, "suggestion unavailable")
}

type suggestedSend struct {
	Suggestion
	session *auth.Service
}

func (s *Service) decideSuggestion(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := s.ownedInPath(w, r)
		if !ok {
			return
		}
		if _, bearer := auth.BearerToken(r); bearer {
			apierr.Write(w, 403, apierr.CodeTokenRefused, "session required")
			return
		}
		id, err := strconv.ParseInt(r.PathValue("suggestion"), 10, 64)
		if err != nil || id <= 0 {
			suggestionGone(w)
			return
		}
		v := suggestedSend{Suggestion: Suggestion{ID: id}, session: a}
		err = s.db.QueryRowContext(r.Context(), `SELECT author_id,content FROM conversation_suggestions WHERE id=? AND conversation_id=?`, id, c.ID).Scan(&v.Author, &v.Content)
		if errors.Is(err, sql.ErrNoRows) {
			suggestionGone(w)
			return
		}
		if err != nil {
			serverError(w, r, err)
			return
		}
		if r.Method == http.MethodDelete {
			if v.consume(w, r, c) {
				w.WriteHeader(http.StatusNoContent)
			}
			return
		}
		var edit struct {
			Content *string `json:"content"`
		}
		if !apierr.ReadJSON(w, r, &edit, maxBody) {
			return
		}
		content := v.Content
		if edit.Content != nil {
			content = *edit.Content
		}
		if len(content) > suggestionBytes {
			apierr.Write(w, 400, apierr.CodeBadRequest, "invalid suggestion length")
			return
		}
		s.sendMessage(w, r, c, messageRequest{Content: content}, &v)
	}
}

func (v *suggestedSend) consume(w http.ResponseWriter, r *http.Request, c Conversation) bool {
	done, err := v.session.InSession(w, r, func(ctx context.Context, tx *sql.Tx, user int64) error {
		if user != c.Owner.ID {
			return errNotFound
		}
		if err := stillReaches(ctx, tx, c, user); err != nil {
			return err
		}
		live, err := reachIn(ctx, tx, c.WorkspaceID, v.Author, c.ID)
		if err != nil {
			return err
		}
		if live.Role != RoleViewer || live.agentID != c.agentID || r.Method != http.MethodDelete && live.ArchivedAt != nil {
			return errNotFound
		}
		var id int64
		return tx.QueryRowContext(ctx, `DELETE FROM conversation_suggestions WHERE id=? AND conversation_id=? AND author_id=? AND content=? RETURNING id`, v.ID, c.ID, v.Author, v.Content).Scan(&id)
	})
	if errors.Is(err, errNotFound) || errors.Is(err, sql.ErrNoRows) {
		suggestionGone(w)
	} else if err != nil {
		serverError(w, r, err)
	}
	return done
}

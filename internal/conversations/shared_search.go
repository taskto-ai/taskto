package conversations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const (
	sharedSearchBatch = 20
	sharedSearchWait  = 8 * time.Second
	sharedQueryBytes  = 500
)

type SharedSearchPage struct {
	Results    []SharedSearchResult `json:"results" apitypes:"nonnull"`
	NextBefore int64                `json:"next_before,omitempty"`
	Incomplete bool                 `json:"incomplete,omitempty"`
	Version    string               `json:"version"`
}

type SharedSearchResult struct {
	ConversationID int64               `json:"conversation_id"`
	Title          string              `json:"title"`
	Archived       bool                `json:"archived"`
	UpdatedAt      string              `json:"updated_at"`
	Snippet        []SharedSearchPiece `json:"snippet" apitypes:"nonnull"`
}

type SharedSearchPiece struct {
	Text  string `json:"text"`
	Match bool   `json:"match,omitempty"`
}

type sharedCandidate struct {
	id, owner, agent, revision  int64
	role, added, title, updated string
	archived                    bool
}

func sharedCandidates(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, user, workspace, before int64) ([]sharedCandidate, error) {
	rows, err := q.QueryContext(ctx, `SELECT c.id, c.owner_id, c.agent_id, rv.revision,
		m.role, m.added_at, c.title, c.updated_at, c.archived_at IS NOT NULL `+reachFrom+`
		JOIN search_conversation_revisions rv ON rv.conversation_id = c.id
		WHERE `+reachWhere+` AND m.user_id = ?1 AND c.owner_id <> ?1 AND (?3 = 0 OR c.id < ?3)
		ORDER BY c.id DESC LIMIT ?4`, user, workspace, before, sharedSearchBatch+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sharedCandidate
	for rows.Next() {
		var c sharedCandidate
		if err := rows.Scan(&c.id, &c.owner, &c.agent, &c.revision, &c.role, &c.added, &c.title, &c.updated, &c.archived); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func sharedVersion(rows []sharedCandidate) string {
	h := sha256.New()
	for _, c := range rows {
		fmt.Fprintf(h, "%d:%d:%d:%d:%s:%s\n", c.id, c.owner, c.agent, c.revision, c.role, c.added)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Service) sharedSearch(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string `json:"q"`
			Before    int64  `json:"before"`
			CheckOnly bool   `json:"check_only"`
		}
		if !apierr.ReadJSON(w, r, &req, maxBody) {
			return
		}
		q := strings.TrimSpace(req.Query)
		switch {
		case req.Before < 0:
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "invalid cursor")
			return
		case !req.CheckOnly && q == "":
			apierr.Write(w, http.StatusBadRequest, apierr.CodeSearchQueryRequired, "a search query is required")
			return
		case len(q) > sharedQueryBytes:
			apierr.Write(w, http.StatusBadRequest, apierr.CodeSearchQueryTooLong, "query too long", apierr.Params{"max": sharedQueryBytes})
			return
		}
		user, workspace := caller(r)
		rows, err := sharedCandidates(r.Context(), s.db, user, workspace, req.Before)
		if err != nil {
			serverError(w, r, err)
			return
		}
		page := SharedSearchPage{Results: []SharedSearchResult{}, Version: sharedVersion(rows)}
		if req.CheckOnly || len(rows) == 0 {
			writeJSON(w, http.StatusOK, page)
			return
		}
		match := regexp.MustCompile("(?i)" + regexp.QuoteMeta(q))
		if err := s.searchSharedMessages(r.Context(), user, workspace, rows, match, &page); err != nil {
			serverError(w, r, err)
			return
		}
		ok, err := a.InSession(w, r, func(ctx context.Context, tx *sql.Tx, user int64) error {
			now, err := sharedCandidates(ctx, tx, user, workspace, req.Before)
			if err == nil && !slices.Equal(rows, now) {
				page = SharedSearchPage{Results: []SharedSearchResult{}, Incomplete: true, Version: sharedVersion(now)}
			}
			return err
		})
		if err != nil {
			serverError(w, r, err)
		} else if ok {
			writeJSON(w, http.StatusOK, page)
		}
	}
}

func (s *Service) searchSharedMessages(ctx context.Context, user, workspace int64, rows []sharedCandidate, match *regexp.Regexp, page *SharedSearchPage) error {
	if len(rows) > sharedSearchBatch {
		rows = rows[:sharedSearchBatch]
		page.NextBefore = rows[len(rows)-1].id
	}
	wait, cancel := context.WithTimeout(ctx, sharedSearchWait)
	defer cancel()
	var rt Runtime
	if s.agent != nil {
		rt, _ = s.exportRuntime(wait)
	}
	for _, c := range rows {
		snippet := []SharedSearchPiece{}
		if rt != nil && wait.Err() == nil {
			current, err := s.reach(ctx, workspace, user, c.id)
			if errors.Is(err, errNotFound) {
				page.Incomplete = true
				continue
			}
			if err != nil {
				return err
			}
			if current.Owner.ID != c.owner || current.agentID != c.agent || current.Role != c.role {
				page.Incomplete = true
				continue
			}
			messages, err := rt.Messages(wait, c.agent)
			if err == nil {
				snippet = sharedSnippet(wait, match, messages)
			}
			if err != nil || wait.Err() != nil {
				page.Incomplete = true
			}
		} else {
			page.Incomplete = true
		}
		if len(snippet) > 0 || match.MatchString(c.title) {
			page.Results = append(page.Results, SharedSearchResult{
				ConversationID: c.id, Title: c.title, UpdatedAt: c.updated, Archived: c.archived, Snippet: snippet,
			})
		}
	}
	return nil
}

func sharedSnippet(ctx context.Context, match *regexp.Regexp, messages []agentrt.Message) []SharedSearchPiece {
	for _, m := range messages {
		if ctx.Err() != nil {
			break
		}
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		at := match.FindStringIndex(m.Text)
		if at == nil {
			continue
		}
		left, right := at[0], at[1]
		for range 64 {
			_, n := utf8.DecodeLastRuneInString(m.Text[:left])
			left -= n
			_, n = utf8.DecodeRuneInString(m.Text[right:])
			right += n
		}
		before, after := m.Text[left:at[0]], m.Text[at[1]:right]
		if left > 0 {
			before = "…" + before
		}
		if right < len(m.Text) {
			after += "…"
		}
		return []SharedSearchPiece{
			{Text: strings.Clone(before)},
			{Text: strings.Clone(m.Text[at[0]:at[1]]), Match: true},
			{Text: strings.Clone(after)},
		}
	}
	return []SharedSearchPiece{}
}

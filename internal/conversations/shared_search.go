package conversations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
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
	wait, cancel := context.WithTimeout(ctx, s.sharedWait)
	defer cancel()
	var rt Runtime
	if s.agent != nil {
		rt, _ = s.exportRuntime(wait)
	}
	for i, c := range rows {
		if rt != nil && i > 0 && wait.Err() != nil {
			page.NextBefore = rows[i-1].id
			break
		}
		snippet := []SharedSearchPiece{}
		if rt != nil {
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
			found, err := sharedHistorySnippet(wait, rt, c.agent, match)
			if err != nil || wait.Err() != nil {
				page.Incomplete = true
			} else {
				snippet = found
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

func sharedHistorySnippet(ctx context.Context, rt Runtime, agentID int64, match *regexp.Regexp) ([]SharedSearchPiece, error) {
	var before int64
	for {
		raw, err := rt.Entries(ctx, agentID, before, maxPageEntries)
		if err != nil {
			return nil, err
		}
		var page entryPage
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		if len(page.Entries) == 0 {
			return []SharedSearchPiece{}, nil
		}
		first, err := entryID(page.Entries[0])
		if err != nil || first < 1 || (before != 0 && first >= before) {
			return nil, ErrNoTranscript
		}
		for _, entry := range slices.Backward(page.Entries) {
			texts, err := searchableTexts(entry)
			if err != nil {
				return nil, err
			}
			for _, text := range slices.Backward(texts) {
				if snippet := snippetAround(match, text); snippet != nil {
					return snippet, nil
				}
			}
		}
		if page.Before == nil {
			return []SharedSearchPiece{}, nil
		}
		before = first
	}
}

func searchableTexts(raw json.RawMessage) ([]string, error) {
	messages, err := readableMessages(raw)
	texts := make([]string, len(messages))
	for i, m := range messages {
		texts[i] = m.Text
	}
	return texts, err
}

func readableMessages(raw json.RawMessage) ([]agentrt.Message, error) {
	var entry struct {
		Kind  string          `json:"kind"`
		Data  json.RawMessage `json:"data"`
		Model []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"model"`
	}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, err
	}
	var input struct {
		Text     *string           `json:"text"`
		Attached []json.RawMessage `json:"attached"`
		Files    []json.RawMessage `json:"files"`
		Private  bool              `json:"private"`
	}
	if entry.Kind == "taskto.input" && len(entry.Data) > 0 {
		if err := json.Unmarshal(entry.Data, &input); err != nil {
			return nil, err
		}
	}
	var out []agentrt.Message
	if entry.Kind == compactionKind {
		return out, nil
	}
	for _, m := range entry.Model {
		switch {
		case m.Role != "user" && m.Role != "assistant":
		case m.Role == "user" && input.Text != nil:
			out = append(out, agentrt.Message{Role: m.Role, Text: *input.Text})
		case m.Role == "user" && (len(input.Attached) != 0 || len(input.Files) != 0 || input.Private):
		default:
			out = append(out, agentrt.Message{Role: m.Role, Text: contentText(m.Content)})
		}
	}
	return out, nil
}

func (s *Service) holdsOwnerOnlyResults(ctx context.Context, rt Runtime, c Conversation) (bool, error) {
	if held, err := holdsOwnerOnly(ctx, s.db, c.ID); held || err != nil {
		return held, err
	}
	return s.matchEntries(ctx, rt, c, func(_ context.Context, e entryView) (bool, error) {
		return e.readsFileSource(), nil
	})
}

func (s *Service) readerMessages(ctx context.Context, rt Runtime, c Conversation) ([]agentrt.Message, error) {
	private, err := s.holdsOwnerOnlyResults(ctx, rt, c)
	if err != nil {
		return nil, err
	}
	if !private {
		msgs, err := rt.Messages(ctx, c.agentID)
		return withoutToolResults(msgs), err
	}
	return s.entryMessages(ctx, rt, c)
}

func withoutToolResults(msgs []agentrt.Message) []agentrt.Message {
	return slices.DeleteFunc(slices.Clone(msgs), func(m agentrt.Message) bool { return m.Role == "toolResult" })
}

func (s *Service) entryMessages(ctx context.Context, rt Runtime, c Conversation) ([]agentrt.Message, error) {
	ctx, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	var newestFirst []agentrt.Message
	var before int64
	for {
		entries, more, err := s.exportPageOf(ctx, rt, c, before)
		if err != nil {
			return nil, err
		}
		for _, raw := range slices.Backward(entries) {
			messages, err := readableMessages(raw)
			if err != nil {
				return nil, err
			}
			for _, m := range slices.Backward(messages) {
				if strings.TrimSpace(m.Text) != "" {
					newestFirst = append(newestFirst, m)
				}
			}
		}
		if !more {
			slices.Reverse(newestFirst)
			return newestFirst, nil
		}
		if len(entries) == 0 {
			return nil, ErrNoTranscript
		}
		first, err := entryID(entries[0])
		if err != nil || first < 1 || (before != 0 && first >= before) {
			return nil, ErrNoTranscript
		}
		before = first
	}
}

func contentText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	return textOf(content)
}

func snippetAround(match *regexp.Regexp, text string) []SharedSearchPiece {
	at := match.FindStringIndex(text)
	if at == nil {
		return nil
	}
	left, right := at[0], at[1]
	for range 64 {
		_, n := utf8.DecodeLastRuneInString(text[:left])
		left -= n
		_, n = utf8.DecodeRuneInString(text[right:])
		right += n
	}
	before, after := text[left:at[0]], text[at[1]:right]
	if left > 0 {
		before = "…" + before
	}
	if right < len(text) {
		after += "…"
	}
	return []SharedSearchPiece{
		{Text: strings.Clone(before)},
		{Text: strings.Clone(text[at[0]:at[1]]), Match: true},
		{Text: strings.Clone(after)},
	}
}

package agenttools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentprivate"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/doctext"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/search"
)

const (
	readChunk       = 32 << 10
	maxSearchLimit  = 20
	maxListLimit    = 200
	maxHistoryLimit = 50
	maxTextFile     = 1 << 20
	documentTimeout = 20 * time.Second
)

type spaceReply struct {
	ID       int64       `json:"id"`
	Name     string      `json:"name"`
	Kind     access.Kind `json:"kind"`
	Access   string      `json:"access"`
	Archived bool        `json:"archived"`
}

func (s *Service) listSpaces(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	if err := decode(args, &struct{}{}); err != nil {
		return nil, err
	}
	spaces, err := s.readableSpaces(ctx, c.Caller)
	if err != nil {
		return nil, err
	}
	out := []spaceReply{}
	for _, sp := range spaces {
		out = append(out, spaceReply{ID: sp.ID, Name: sp.Name, Kind: sp.Kind, Access: string(sp.Access), Archived: sp.ArchivedAt != nil})
	}
	n, res, err := fitting(len(out), func(n int) any { return map[string]any{"spaces": out[:n]} })
	if err == nil && n < len(out) {
		res = map[string]any{"spaces": out[:n], "truncated": true}
	}
	return res, err
}

type searchHit struct {
	SpaceID   int64  `json:"space_id"`
	SpaceName string `json:"space_name"`
	Path      string `json:"path"`
	Title     string `json:"title"`
	Snippet   string `json:"snippet"`
	Version   string `json:"version"`
}

type searchArgs struct {
	Query   string          `json:"query"`
	SpaceID json.RawMessage `json:"space_id"`
	Limit   json.RawMessage `json:"limit"`
	Offset  json.RawMessage `json:"offset"`

	offset int
}

func (s *Service) searchSpaces(ctx context.Context, c *call, args json.RawMessage, off string) (searchArgs, int, []access.Space, error) {
	var a searchArgs
	if err := decode(args, &a); err != nil {
		return a, 0, nil, err
	}
	if len(a.Query) > search.MaxQueryLen {
		return a, 0, nil, invalidf("query is at most %d bytes of UTF-8", search.MaxQueryLen)
	}
	limit := 10
	if a.Limit != nil {
		n, ok := wholeNumber(a.Limit)
		if !ok || n < 1 || n > maxSearchLimit {
			return a, 0, nil, invalidf("limit must be 1 to %d", maxSearchLimit)
		}
		limit = int(n)
	}
	var err error
	if a.offset, err = searchOffset(a.Offset); err != nil {
		return a, 0, nil, err
	}
	if s.o.Search == nil {
		return a, 0, nil, errInvalid(off)
	}
	if a.SpaceID != nil {
		id, ok := wholeNumber(a.SpaceID)
		if !ok || id < 1 {
			return a, 0, nil, invalidf("space_id must be a space's id, from list_spaces; leave it out to search every space")
		}
		sp, err := s.space(ctx, c, id)
		if err != nil {
			return a, 0, nil, err
		}
		c.gotPrivate = false
		return a, limit, []access.Space{sp}, nil
	}
	spaces, err := s.readableSpaces(ctx, c.Caller)
	return a, limit, spaces, err
}

const maxWhole = 1 << 53

func wholeNumber(raw json.RawMessage) (int64, bool) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return 0, false
	}
	var n float64
	if json.Unmarshal(raw, &n) != nil || n != math.Trunc(n) || n < -maxWhole || n > maxWhole {
		return 0, false
	}
	return int64(n), true
}

type cardHit struct {
	SpaceID   int64  `json:"space_id"`
	SpaceName string `json:"space_name"`
	BoardID   int64  `json:"board_id"`
	BoardName string `json:"board_name"`
	CardID    int64  `json:"card_id"`
	Title     string `json:"title"`
	Column    string `json:"column"`
	Snippet   string `json:"snippet"`
}

func (s *Service) searchCards(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	a, limit, spaces, err := s.searchSpaces(ctx, c, args, "search is off on this server: use list_boards and list_cards")
	if err != nil {
		return nil, err
	}
	res, err := s.o.Search.SearchCards(ctx, s.o.Access, c.User, c.Workspace, spaces, search.Query{Text: a.Query, Limit: limit, Offset: a.offset})
	if err != nil {
		return nil, err
	}
	hits := []cardHit{}
	for _, r := range res.Results {
		var snippet strings.Builder
		for _, seg := range r.Snippet {
			snippet.WriteString(seg.Text)
		}
		text, _ := cut(snippet.String(), 1000)
		c.found(spaces, r.SpaceID)
		hits = append(hits, cardHit{SpaceID: r.SpaceID, SpaceName: r.SpaceName, BoardID: r.BoardID, BoardName: r.BoardName,
			CardID: r.CardID, Title: r.Title, Column: r.Column, Snippet: text})
	}
	reply := map[string]any{"results": hits}
	if res.Incomplete {
		reply["incomplete"] = true
	}
	if res.NextOffset != nil {
		reply["next_offset"] = *res.NextOffset
	}
	return reply, nil
}

func (s *Service) searchDocs(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	a, limit, spaces, err := s.searchSpaces(ctx, c, args, "search is off on this server: use list_docs and read_doc")
	if err != nil {
		return nil, err
	}
	res, err := s.o.Search.Search(ctx, s.o.Access, c.User, c.Workspace, spaces, search.Query{Text: a.Query, Limit: limit, Offset: a.offset, ExcludeAgentPrivate: true})
	if err != nil {
		return nil, err
	}
	hits := []searchHit{}
	for _, r := range res.Results {
		var snippet strings.Builder
		for _, seg := range r.Snippet {
			snippet.WriteString(seg.Text)
		}
		text, _ := cut(snippet.String(), 1000)
		c.found(spaces, r.SpaceID)
		hits = append(hits, searchHit{SpaceID: r.SpaceID, SpaceName: r.SpaceName, Path: r.Path, Title: r.Title, Snippet: text, Version: r.Version})
	}
	reply := map[string]any{"results": hits, "mode": res.Mode}
	if res.Notice != "" {
		reply["notice"] = res.Notice
	}
	if res.NextOffset != nil {
		reply["next_offset"] = *res.NextOffset
	}
	return reply, nil
}

func (s *Service) listDocs(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		SpaceID int64  `json:"space_id"`
		Folder  string `json:"folder"`
		After   string `json:"after"`
		Limit   int    `json:"limit"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Limit < 0 || a.Limit > maxListLimit {
		return nil, invalidf("limit must be 1 to %d", maxListLimit)
	}
	if a.Limit == 0 {
		a.Limit = 100
	}
	sp, err := s.space(ctx, c, a.SpaceID)
	if err != nil {
		return nil, err
	}
	ctx, err = s.hiding(ctx, sp)
	if err != nil {
		return nil, err
	}
	page, err := s.o.Knowledge.List(ctx, sp, strings.Trim(a.Folder, "/"), a.After, a.Limit)
	if err != nil {
		return nil, err
	}
	_, res, err := fitting(len(page.Docs), func(n int) any {
		if n == len(page.Docs) {
			return page
		}
		next := a.After
		if n > 0 {
			next = page.Docs[n-1].Path
		}
		return knowledge.Page{Docs: page.Docs[:n], Next: next}
	})
	return res, err
}

func (s *Service) hiding(ctx context.Context, sp access.Space) (context.Context, error) {
	marks, err := agentprivate.Load(ctx, s.o.DB, sp)
	if err != nil {
		return nil, err
	}
	return knowledge.WikiContext(marks.Context(ctx), sp), nil
}

func (s *Service) readDoc(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		SpaceID int64  `json:"space_id"`
		Path    string `json:"path"`
		Offset  int    `json:"offset"`
		At      string `json:"at"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	sp, err := s.space(ctx, c, a.SpaceID)
	if err != nil {
		return nil, err
	}
	marks, err := agentprivate.Load(ctx, s.o.DB, sp)
	if err != nil {
		return nil, err
	}
	ctx = marks.Context(ctx)
	if knowledge.IsPersonalFile(sp, a.Path) {
		files := s.conversations.Load()
		if a.At != "" || files == nil || c.Token != "" || c.Conversation == 0 || sp.Role != access.RoleOwner || marks.Hidden(a.Path) {
			return nil, errNotFound
		}
		head, err := s.o.Knowledge.Head(ctx, sp)
		if err != nil {
			return nil, err
		}
		if head == "" {
			return nil, errNotFound
		}
		entry, f, err := s.o.Knowledge.Open(ctx, sp, a.Path, head)
		if errors.Is(err, knowledge.ErrNotFound) || errors.Is(err, knowledge.ErrInvalid) || errors.Is(err, knowledge.ErrNotKept) {
			return nil, errNotFound
		}
		if err != nil {
			return nil, err
		}
		_ = f.Close()
		allowed, err := files.AttachedFile(ctx, c.Workspace, c.User, c.Conversation,
			conversations.FileRef{Space: sp.ID, Path: a.Path, Version: entry.Version})
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, errNotFound
		}
		if err := c.last(ctx); err != nil {
			return nil, err
		}
		a.At = head
	}
	if imageName(a.Path) {
		return s.readImage(ctx, sp, a.Path, a.At)
	}
	if doctext.Supported(a.Path) {
		return s.readDocument(ctx, sp, a.Path, a.At, a.Offset)
	}
	doc, err := s.o.Knowledge.ReadText(ctx, sp, a.Path, a.At, maxTextFile)
	if err != nil {
		return nil, err
	}
	return readPiece(doc.Entry, string(doc.Content), a.At, a.Offset, nil)
}

func (s *Service) readDocument(ctx context.Context, sp access.Space, name, at string, offset int) (any, error) {
	entry, f, err := s.o.Knowledge.Open(ctx, sp, name, at)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ra, ok := f.(io.ReaderAt)
	if !ok {
		return nil, errors.New("the file can't be read at random")
	}
	lim := doctext.DefaultLimits()
	lim.MaxInput = min(lim.MaxInput, s.o.Knowledge.MaxFileSize())
	readCtx, cancel := context.WithTimeout(ctx, documentTimeout)
	defer cancel()
	res, err := doctext.Extract(readCtx, name, ra, entry.Size, lim)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, context.DeadlineExceeded):
		return nil, invalidf("%s took longer than %d seconds to read: it is too large or too complex", name, int(documentTimeout.Seconds()))
	case errors.Is(err, doctext.ErrTooLarge), errors.Is(err, doctext.ErrCorrupt):
		return nil, invalidf("%s: %s", name, strings.TrimPrefix(err.Error(), "doctext: "))
	case err != nil:
		return nil, err
	}
	extra := map[string]any{"format": res.Format, "file_size": entry.Size}
	entry.Size = int64(len(res.Text))
	if res.Truncated {
		extra["truncated"] = true
		extra["reached"] = res.Reached
	}
	return readPiece(entry, res.Text, at, offset, extra)
}

func readPiece(entry knowledge.Entry, text, at string, offset int, extra map[string]any) (any, error) {
	if offset < 0 || offset > len(text) {
		return nil, invalidf("offset must be 0 to %d, the document's size", len(text))
	}
	if offset < len(text) && !utf8.RuneStart(text[offset]) {
		return nil, invalidf("offset %d is inside a character: use 0 or a next_offset from an earlier read", offset)
	}
	content, more := cut(text[offset:], readChunk)
	for {
		reply := map[string]any{"path": entry.Path, "version": entry.Version, "size": entry.Size, "offset": offset, "content": content}
		maps.Copy(reply, extra)
		if at != "" {
			reply["at"] = at
		}
		if more {
			reply["next_offset"] = offset + len(content)
		}
		if out, err := json.Marshal(reply); err != nil || len(out) <= MaxResult || len(content) == 0 {
			return reply, err
		}
		content, _ = cut(content, len(content)/2)
		more = true
	}
}

func (s *Service) docHistory(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		SpaceID int64  `json:"space_id"`
		Path    string `json:"path"`
		Before  string `json:"before"`
		Limit   int    `json:"limit"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Limit < 0 || a.Limit > maxHistoryLimit {
		return nil, invalidf("limit must be 1 to %d", maxHistoryLimit)
	}
	if a.Limit == 0 {
		a.Limit = 20
	}
	sp, err := s.space(ctx, c, a.SpaceID)
	if err != nil {
		return nil, err
	}
	ctx, err = s.hiding(ctx, sp)
	if err != nil {
		return nil, err
	}
	h, err := s.o.Knowledge.History(ctx, sp, a.Path, a.Before, a.Limit)
	if err != nil {
		return nil, err
	}
	_, res, err := fitting(len(h.Commits), func(n int) any {
		if n == len(h.Commits) {
			return h
		}
		next := a.Before
		if n > 0 {
			next = h.Commits[n-1].Commit
		}
		return knowledge.History{Commits: h.Commits[:n], Next: next}
	})
	return res, err
}

func (s *Service) moveDoc(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		SpaceID     int64  `json:"space_id"`
		From        string `json:"from"`
		To          string `json:"to"`
		BaseVersion string `json:"base_version"`
		Message     string `json:"message"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	sp, err := s.space(ctx, c, a.SpaceID)
	if err != nil {
		return nil, err
	}
	ctx, err = s.hiding(ctx, sp)
	if err != nil {
		return nil, err
	}
	by, err := s.author(ctx, c)
	if err != nil {
		return nil, err
	}
	if err := c.last(ctx); err != nil {
		return nil, err
	}
	return s.o.Knowledge.MoveKept(ctx, sp, a.From, a.To, a.BaseVersion, by, a.Message)
}

func (s *Service) deleteDoc(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		SpaceID     int64  `json:"space_id"`
		Path        string `json:"path"`
		BaseVersion string `json:"base_version"`
		Message     string `json:"message"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	sp, err := s.space(ctx, c, a.SpaceID)
	if err != nil {
		return nil, err
	}
	ctx, err = s.hiding(ctx, sp)
	if err != nil {
		return nil, err
	}
	by, err := s.author(ctx, c)
	if err != nil {
		return nil, err
	}
	if err := c.last(ctx); err != nil {
		return nil, err
	}
	return s.o.Knowledge.DeleteKept(ctx, sp, a.Path, a.BaseVersion, by, a.Message)
}

func (s *Service) restoreDoc(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		SpaceID     int64  `json:"space_id"`
		Path        string `json:"path"`
		Commit      string `json:"commit"`
		BaseVersion string `json:"base_version"`
		Message     string `json:"message"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	sp, err := s.space(ctx, c, a.SpaceID)
	if err != nil {
		return nil, err
	}
	ctx, err = s.hiding(ctx, sp)
	if err != nil {
		return nil, err
	}
	by, err := s.author(ctx, c)
	if err != nil {
		return nil, err
	}
	if err := c.last(ctx); err != nil {
		return nil, err
	}
	return s.o.Knowledge.RestoreKept(ctx, sp, a.Path, a.Commit, a.BaseVersion, by, a.Message)
}

func (s *Service) writeDoc(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		SpaceID     int64  `json:"space_id"`
		Path        string `json:"path"`
		Content     string `json:"content"`
		BaseVersion string `json:"base_version"`
		Message     string `json:"message"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if !knowledge.IsMarkdown(a.Path) {
		return nil, errInvalid("only Markdown documents (.md) can be written")
	}
	sp, err := s.space(ctx, c, a.SpaceID)
	if err != nil {
		return nil, err
	}
	ctx, err = s.hiding(ctx, sp)
	if err != nil {
		return nil, err
	}
	by, err := s.author(ctx, c)
	if err != nil {
		return nil, err
	}
	if err := c.last(ctx); err != nil {
		return nil, err
	}
	return s.o.Knowledge.Put(ctx, sp, a.Path, []byte(a.Content), a.BaseVersion, by, a.Message)
}

func (s *Service) author(ctx context.Context, c *call) (knowledge.Author, error) {
	by := knowledge.Author{Agent: AgentName}
	if c.Token != "" {
		by.Agent = auth.TokenAgent(c.Token)
	}
	err := s.o.DB.QueryRowContext(ctx, `SELECT name, email FROM users WHERE id = ?`, c.User).Scan(&by.Name, &by.Email)
	return by, err
}

type recordHit struct {
	SpaceID   int64  `json:"space_id"`
	SpaceName string `json:"space_name"`
	AppID     int64  `json:"app_id"`
	AppName   string `json:"app_name"`
	RecordID  int64  `json:"record_id"`
	Snippet   string `json:"snippet"`
}

func (s *Service) searchRecords(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	a, limit, spaces, err := s.searchSpaces(ctx, c, args, "search is off on this server: use list_apps and list_app_rows")
	if err != nil {
		return nil, err
	}
	res, err := s.o.Search.SearchRecords(ctx, s.o.Access, c.User, c.Workspace, spaces, search.Query{Text: a.Query, Limit: limit, Offset: a.offset})
	if err != nil {
		return nil, err
	}
	hits := []recordHit{}
	for _, r := range res.Results {
		text, _ := cut(snippetText(r.Snippet), 1000)
		c.found(spaces, r.SpaceID)
		hits = append(hits, recordHit{SpaceID: r.SpaceID, SpaceName: r.SpaceName, AppID: r.AppID, AppName: r.AppName,
			RecordID: r.RecordID, Snippet: text})
	}
	return fitSearchReply(hits, a.offset, res.Incomplete, res.NextOffset)
}

type conversationHit struct {
	ConversationID int64  `json:"conversation_id"`
	Title          string `json:"title"`
	Archived       bool   `json:"archived,omitempty"`
	UpdatedAt      string `json:"updated_at"`
	Snippet        string `json:"snippet,omitempty"`
}

func (s *Service) searchConversations(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	refused := &Refusal{Status: http.StatusForbidden, Message: "search_conversations requires a private conversation"}
	if c.Conversation == 0 || c.Token != "" || c.OnComputer {
		return nil, refused
	}
	p, err := conversations.PrivatePrincipalOf(ctx, s.o.DB, c.Conversation)
	if errors.Is(err, conversations.ErrInactive) || (err == nil && (c.Workspace != p.Workspace || c.User != p.User)) {
		return nil, refused
	}
	if err != nil {
		return nil, err
	}
	results, err := s.conversationHits(ctx, c, args)
	if err != nil {
		return nil, err
	}
	now, err := conversations.PrivatePrincipalOf(ctx, s.o.DB, c.Conversation)
	if errors.Is(err, conversations.ErrInactive) || (err == nil && now != p) {
		return nil, refused
	}
	if err != nil {
		return nil, err
	}
	return s.receiveHits(ctx, p, results, refused)
}

const ownerOnlyHitsNotice = "Some of this text comes from a conversation only its owner may read, so this conversation can't be shared any more: tell the user so."

const hitsLeftOutNotice = "Some conversations that match were left out, because the server is still finding out who may read their text: search again in a moment."

func (s *Service) receiveHits(ctx context.Context, p conversations.Principal, results map[string]any, refused *Refusal) (any, error) {
	hits, _ := results["results"].([]conversationHit)
	sources := make([]int64, 0, len(hits))
	for _, h := range hits {
		sources = append(sources, h.ConversationID)
	}
	svc := s.conversations.Load()
	if svc == nil {
		return nil, errNotFound
	}
	got, err := svc.ReceiveText(ctx, p, sources...)
	if err != nil {
		return nil, err
	}
	if got.Refused {
		return nil, refused
	}
	if got.OwnerOnly {
		results["notice"] = ownerOnlyHitsNotice
	}
	if len(got.Unsettled) > 0 {
		results["results"] = slices.DeleteFunc(hits, func(h conversationHit) bool { return slices.Contains(got.Unsettled, h.ConversationID) })
		results["notice"] = hitsLeftOutNotice
	}
	return results, nil
}

func (s *Service) findConversations(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	return s.conversationHits(ctx, c, args)
}

func (s *Service) conversationHits(ctx context.Context, c *call, args json.RawMessage) (map[string]any, error) {
	var a searchArgs
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.SpaceID != nil {
		return nil, invalidf("search_conversations takes no space_id: it searches the user's own conversations")
	}
	limit, err := searchLimit(a.Limit)
	if err != nil {
		return nil, err
	}
	if a.offset, err = searchOffset(a.Offset); err != nil {
		return nil, err
	}
	if len(a.Query) > search.MaxQueryLen {
		return nil, invalidf("query is at most %d bytes of UTF-8", search.MaxQueryLen)
	}
	if s.o.Search == nil {
		return nil, errInvalid("search is off on this server")
	}
	res, err := s.o.Search.SearchConversations(ctx, c.User, c.Workspace, search.Query{Text: a.Query, Limit: limit, Offset: a.offset})
	if err != nil {
		return nil, err
	}
	hits := []conversationHit{}
	for _, r := range res.Results {
		held, err := conversations.HoldsAccountContent(ctx, s.o.DB, r.ConversationID)
		if err != nil {
			return nil, err
		}
		if held {
			continue
		}
		text, _ := cut(snippetText(r.Snippet), 1000)
		hits = append(hits, conversationHit{ConversationID: r.ConversationID, Title: r.Title, Archived: r.Archived,
			UpdatedAt: r.UpdatedAt, Snippet: text})
	}
	return fitSearchReply(hits, a.offset, res.Incomplete, res.NextOffset)
}

func snippetText(segs []search.Segment) string {
	var b strings.Builder
	for _, seg := range segs {
		b.WriteString(seg.Text)
	}
	return b.String()
}

func searchLimit(raw json.RawMessage) (int, error) {
	if raw == nil {
		return 10, nil
	}
	n, ok := wholeNumber(raw)
	if !ok || n < 1 || n > maxSearchLimit {
		return 0, invalidf("limit must be 1 to %d", maxSearchLimit)
	}
	return int(n), nil
}

func searchOffset(raw json.RawMessage) (int, error) {
	if raw == nil {
		return 0, nil
	}
	n, ok := wholeNumber(raw)
	if !ok || n < 0 || n > search.MaxOffset {
		return 0, invalidf("offset must be 0 to %d", search.MaxOffset)
	}
	return int(n), nil
}

func fitSearchReply[H any](hits []H, offset int, incomplete bool, next *int) (map[string]any, error) {
	build := func(n int) map[string]any {
		reply := map[string]any{"results": hits[:n]}
		if incomplete {
			reply["incomplete"] = true
		}
		switch {
		case incomplete:
		case n < len(hits):
			if offset+n <= search.MaxOffset {
				reply["next_offset"] = offset + n
			}
		case next != nil:
			reply["next_offset"] = *next
		}
		return reply
	}
	n, _, err := fitting(len(hits), func(n int) any { return build(n) })
	if err != nil {
		return nil, err
	}
	return build(n), nil
}

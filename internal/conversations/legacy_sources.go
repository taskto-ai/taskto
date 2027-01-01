package conversations

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/agentrt"
)

const (
	searchConversationsTool = "search_conversations"
	readChildTool           = "read_child_conversation"
	waitChildrenTool        = "wait_conversations"
)

type history struct {
	first   int64
	newest  int64
	sources map[int64]int64
	reads   readsProof
}

func (h history) private() bool { return h.first != math.MaxInt64 }

func isConversationTextTool(name string) bool {
	return name == searchConversationsTool || name == readChildTool || name == waitChildrenTool
}

func linkedSources(data json.RawMessage) ([]int64, bool) {
	if len(data) == 0 {
		return nil, true
	}
	var in struct {
		Attached []struct {
			Conversation int64 `json:"conversation"`
		} `json:"attached"`
	}
	if json.Unmarshal(data, &in) != nil {
		return nil, false
	}
	var ids []int64
	for _, a := range in.Attached {
		if a.Conversation <= 0 {
			return nil, false
		}
		ids = append(ids, a.Conversation)
	}
	return ids, true
}

func resultSources(tool string, content json.RawMessage) ([]int64, bool) {
	var text string
	if json.Unmarshal(content, &text) != nil {
		text = textOf(content)
	}
	if tool == searchConversationsTool {
		return hitSources([]byte(text))
	}
	return childSources([]byte(text))
}

func hitSources(result []byte) ([]int64, bool) {
	var reply struct {
		Results *[]struct {
			Conversation int64 `json:"conversation_id"`
		} `json:"results"`
	}
	if json.Unmarshal(result, &reply) != nil || reply.Results == nil {
		return nil, false
	}
	var ids []int64
	for _, hit := range *reply.Results {
		if hit.Conversation <= 0 {
			return nil, false
		}
		ids = append(ids, hit.Conversation)
	}
	return ids, true
}

func childSources(result []byte) ([]int64, bool) {
	var family struct {
		Children *[]ChildStatus `json:"children"`
	}
	if json.Unmarshal(result, &family) != nil || family.Children == nil {
		return nil, false
	}
	var ids []int64
	for _, c := range *family.Children {
		if !c.carriesText() {
			continue
		}
		if c.Conversation <= 0 {
			return nil, false
		}
		ids = append(ids, c.Conversation)
	}
	return ids, true
}

func (s *Service) historyOf(ctx context.Context, rt Runtime, c Conversation) (h history, kept bool, err error) {
	s.historyMu.Lock()
	h, kept = s.histories[c.ID]
	s.historyMu.Unlock()
	if kept {
		return h, true, nil
	}
	if h, err = s.readHistory(ctx, rt, c); err != nil {
		return history{}, false, err
	}
	s.historyMu.Lock()
	s.histories[c.ID] = h
	s.historyMu.Unlock()
	return h, false, nil
}

func (s *Service) forgetHistory(id int64) {
	s.historyMu.Lock()
	delete(s.histories, id)
	s.historyMu.Unlock()
}

func (s *Service) forgetHistories() {
	s.historyMu.Lock()
	clear(s.histories)
	s.historyMu.Unlock()
}

func (s *Service) readHistory(ctx context.Context, rt Runtime, c Conversation) (history, error) {
	limited, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	h, err := s.readEntries(limited, rt, c)
	if err != nil && ctx.Err() == nil && limited.Err() != nil {
		return history{}, &UnreadableHistory{c.ID, errSlowHistory}
	}
	return h, err
}

func (s *Service) readEntries(ctx context.Context, rt Runtime, c Conversation) (history, error) {
	reads, err := s.newPrivateReadScan(ctx, c)
	if err != nil {
		return history{}, err
	}
	scan, citations := newLegacyScan(reads), s.newCitationScan(c.WorkspaceID)
	if err := s.observeRecord(ctx, scan, citations, c); err != nil {
		return history{}, err
	}
	var before, newest int64
	for {
		entries, more, err := s.exportPageOf(ctx, rt, c, before)
		if err != nil {
			return history{}, err
		}
		if before == 0 && len(entries) > 0 {
			if newest, err = entryID(entries[len(entries)-1]); err != nil {
				return history{}, &UnreadableHistory{c.ID, errBrokenHistory}
			}
		}
		for _, raw := range entries {
			scan.observe(raw)
			if err := scan.observeCitations(ctx, citations, c.Owner.ID, raw); err != nil {
				return history{}, err
			}
		}
		scan.endPage()
		if !more {
			first, _ := scan.firstAffected()
			return history{first: first, newest: newest, sources: scan.sources, reads: reads.verdict()}, nil
		}
		if len(entries) == 0 {
			return history{}, &UnreadableHistory{c.ID, errBrokenHistory}
		}
		first, err := entryID(entries[0])
		if err != nil || first < 1 || (before != 0 && first >= before) {
			return history{}, &UnreadableHistory{c.ID, errBrokenHistory}
		}
		before = first
	}
}

const childParentSQL = `SELECT parent_id FROM conversation_children WHERE id = ?`

func (s *Service) observeRecord(ctx context.Context, scan *legacyScan, citations *citationScan, c Conversation) error {
	var title string
	var origin sql.NullString
	var bound, child bool
	err := s.db.QueryRowContext(ctx, `SELECT title, EXISTS (SELECT 1 FROM skill_folders WHERE conversation_id = conversations.id),
			coalesce(origin_kind = 'child', 0), origin, unchecked_copy
		FROM conversations WHERE id = ?`, c.ID).Scan(&title, &bound, &child, &origin, &scan.uncheckedCopy)
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	if child {
		parent, known, err := s.parentOf(ctx, origin.String)
		if err != nil {
			return err
		}
		scan.received(1, []int64{parent}, known)
	}
	cited, err := citations.cites(ctx, c.Owner.ID, title)
	if err == nil && (cited || bound) {
		scan.note(1)
	}
	return err
}

func (s *Service) parentOf(ctx context.Context, origin string) (parent int64, known bool, err error) {
	job, _ := strings.CutPrefix(origin, "child:")
	id, _ := strconv.ParseInt(job, 10, 64)
	err = s.db.QueryRowContext(ctx, childParentSQL, id).Scan(&parent)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return parent, err == nil, err
}

func (l *legacyScan) observeCitations(ctx context.Context, citations *citationScan, owner int64, raw json.RawMessage) error {
	id, _ := entryID(raw)
	e, readable := viewOf(raw)
	if !readable {
		l.note(id)
		return nil
	}
	cited, err := citations.entryCites(ctx, owner, e)
	if err == nil && cited {
		l.note(id)
	}
	return err
}

func viewOf(raw json.RawMessage) (e entryView, readable bool) {
	readable = json.Unmarshal(raw, &e) == nil
	return e, readable
}

func (h history) inOrder() []int64 {
	return slices.SortedFunc(maps.Keys(h.sources), func(a, b int64) int {
		return cmp.Or(cmp.Compare(h.sources[a], h.sources[b]), cmp.Compare(a, b))
	})
}

func (s *Service) firstPrivate(ctx context.Context, rt Runtime, id int64, h history) (int64, bool, error) {
	seen := map[int64]bool{id: true}
	for _, source := range h.inOrder() {
		at := h.sources[source]
		if at >= h.first {
			break
		}
		if private, err := s.privateSource(ctx, rt, source, seen); err != nil || private {
			return at, private, err
		}
	}
	return h.first, h.private(), nil
}

func (s *Service) privateSource(ctx context.Context, rt Runtime, id int64, seen map[int64]bool) (bool, error) {
	if seen[id] {
		return false, nil
	}
	seen[id] = true
	c := Conversation{ID: id}
	var pending, marked bool
	err := s.db.QueryRowContext(ctx, `SELECT workspace_id, owner_id, agent_id, owner_only_scan, `+ownerOnlySQL+` FROM conversations WHERE id = ?`, id).
		Scan(&c.WorkspaceID, &c.Owner.ID, &c.agentID, &pending, &marked)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil || marked || !pending {
		return marked, err
	}
	h, _, err := s.historyOf(ctx, rt, c)
	if gone(err) {
		return true, nil
	}
	if err != nil || h.private() {
		return err == nil, err
	}
	for source := range h.sources {
		if private, err := s.privateSource(ctx, rt, source, seen); err != nil || private {
			return private, err
		}
	}
	return false, nil
}

func gone(err error) bool {
	var status *agentrt.StatusError
	return errors.Is(err, errNotFound) || errors.As(err, &status) && status.Code == http.StatusNotFound
}

func (s *Service) readAhead(ctx context.Context, rt Runtime, c Conversation) error {
	h, _, err := s.historyOf(ctx, rt, c)
	if err == nil {
		_, _, err = s.firstPrivate(ctx, rt, c.ID, h)
	}
	return err
}

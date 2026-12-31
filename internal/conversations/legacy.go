package conversations

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"slices"
	"time"

	"taskto.ai/taskto/internal/browser"
)

const (
	legacySweepEvery    = 5 * time.Minute
	maxLegacyTranscript = 64 << 10
	copyKind            = "taskto.copy"
	inputKind           = "taskto.input"
)

var privateToolMarks = [][]byte{[]byte("read_file"), []byte("search_files"), []byte("browser_"),
	[]byte("search_mail"), []byte("read_mail"), []byte("list_calendar_events"),
	[]byte(searchConversationsTool), []byte(readChildTool), []byte(waitChildrenTool)}

var errClassifyBusy = errors.New("the conversation is in use and cannot be classified now")

type scanKind int

const (
	scanTurn scanKind = iota
	scanCall
	scanBrowserResult
)

type scanEvent struct {
	kind    scanKind
	entry   int64
	call    string
	testing bool
}

type legacyScan struct {
	first   int64
	page    []scanEvent
	pages   [][]scanEvent
	sources map[int64]int64
}

type legacyEntry struct {
	ID    int64           `json:"id"`
	Kind  string          `json:"kind"`
	Data  json.RawMessage `json:"data"`
	Model []struct {
		Role       string          `json:"role"`
		ToolName   string          `json:"toolName"`
		ToolCallID string          `json:"toolCallId"`
		IsError    bool            `json:"isError"`
		Content    json.RawMessage `json:"content"`
		Details    json.RawMessage `json:"details"`
	} `json:"model"`
}

type legacyPart struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type cliTurnDetails struct {
	Transcript   *string   `json:"transcript"`
	Tools        *[]string `json:"tools"`
	ToolsPartial bool      `json:"toolsPartial"`
}

func newLegacyScan() *legacyScan {
	return &legacyScan{first: math.MaxInt64, sources: map[int64]int64{}}
}

func (l *legacyScan) note(entry int64) {
	l.first = min(l.first, max(entry, 1))
}

func (l *legacyScan) received(entry int64, sources []int64, known bool) {
	if !known {
		l.note(entry)
		return
	}
	for _, id := range sources {
		if at, seen := l.sources[id]; !seen || entry < at {
			l.sources[id] = max(entry, 1)
		}
	}
}

func (l *legacyScan) endPage() {
	l.pages = append(l.pages, l.page)
	l.page = nil
}

func (l *legacyScan) observe(raw json.RawMessage) {
	var entry legacyEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		id, _ := entryID(raw)
		l.note(id)
		return
	}
	switch entry.Kind {
	case copyKind:
		l.note(entry.ID)
	case inputKind:
		l.page = append(l.page, scanEvent{kind: scanTurn})
		if recordsPrivateInput(entry.Data) {
			l.note(entry.ID)
		}
		linked, known := linkedSources(entry.Data)
		l.received(entry.ID, linked, known)
	}
	for _, m := range entry.Model {
		switch {
		case m.Role == "assistant":
			l.observeCalls(m.Content)
		case m.Role != "toolResult":
		case m.ToolName == cliTool:
			if cliTurnMayHavePrivateUse(m.IsError, m.Details) {
				l.note(entry.ID)
			}
		case m.IsError:
		case IsFileSourceTool(m.ToolName), IsAccountTool(m.ToolName), isConnectorAnswer(m.ToolName):
			l.note(entry.ID)
		case isConversationTextTool(m.ToolName):
			sources, known := resultSources(m.ToolName, m.Content)
			l.received(entry.ID, sources, known)
		case IsBrowserPageTool(m.ToolName):
			l.page = append(l.page, scanEvent{kind: scanBrowserResult, entry: entry.ID, call: m.ToolCallID})
		}
	}
}

func (l *legacyScan) observeCalls(content json.RawMessage) {
	var parts []legacyPart
	if json.Unmarshal(content, &parts) != nil {
		return
	}
	for _, p := range parts {
		if p.Type == "toolCall" && p.ID != "" {
			testing := IsBrowserPageTool(p.Name) && !UsesPersonalBrowser(p.Arguments)
			l.page = append(l.page, scanEvent{kind: scanCall, call: p.ID, testing: testing})
		}
	}
}

func recordsPrivateInput(data json.RawMessage) bool {
	if len(data) == 0 {
		return false
	}
	var in struct {
		Files   []json.RawMessage `json:"files"`
		Cited   bool              `json:"cited"`
		Private bool              `json:"private"`
	}
	return json.Unmarshal(data, &in) != nil || len(in.Files) > 0 || in.Cited || in.Private
}

func cliTurnMayHavePrivateUse(failed bool, details json.RawMessage) bool {
	var d cliTurnDetails
	if len(details) == 0 || json.Unmarshal(details, &d) != nil {
		return true
	}
	if d.Tools != nil {
		return d.ToolsPartial || slices.ContainsFunc(*d.Tools, func(name string) bool {
			return mentionsPrivateTool([]byte(name))
		})
	}
	if failed || d.Transcript == nil || len(*d.Transcript) >= maxLegacyTranscript {
		return true
	}
	return mentionsPrivateTool([]byte(*d.Transcript))
}

func UsesPersonalBrowser(args json.RawMessage) bool {
	var a struct {
		Browser browser.Kind `json:"browser"`
	}
	if json.Unmarshal(args, &a) != nil {
		return true
	}
	return a.Browser != browser.Testing
}

func mentionsPrivateTool(text []byte) bool {
	return slices.ContainsFunc(privateToolMarks, func(mark []byte) bool { return bytes.Contains(text, mark) })
}

func (l *legacyScan) firstAffected() (int64, bool) {
	calls := map[string]bool{}
	for _, page := range slices.Backward(l.pages) {
		for _, ev := range page {
			switch ev.kind {
			case scanTurn:
				clear(calls)
			case scanCall:
				_, again := calls[ev.call]
				calls[ev.call] = ev.testing && !again
			case scanBrowserResult:
				testing, matched := calls[ev.call]
				delete(calls, ev.call)
				if !matched || !testing {
					l.note(ev.entry)
				}
			}
		}
	}
	return l.first, l.first != math.MaxInt64
}

type legacyVerdict struct {
	first    int64
	affected bool
	settled  bool
}

func (s *Service) historyEndsAt(ctx context.Context, rt Runtime, c Conversation, newest int64) (bool, error) {
	busy, err := rt.Busy(ctx, c.agentID)
	if err != nil || busy {
		return false, err
	}
	entries, _, err := s.exportPageOf(ctx, rt, c, 0)
	if err != nil {
		return false, err
	}
	var last int64
	if len(entries) > 0 {
		if last, err = entryID(entries[len(entries)-1]); err != nil {
			return false, ErrNoTranscript
		}
	}
	return last == newest, nil
}

func (s *Service) legacyVerdictOf(ctx context.Context, rt Runtime, c Conversation) (legacyVerdict, error) {
	limited, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	v, err := s.verdictWithin(limited, rt, c)
	if err != nil && ctx.Err() == nil && limited.Err() != nil {
		return legacyVerdict{}, errClassifyBusy
	}
	return v, err
}

func (s *Service) verdictWithin(ctx context.Context, rt Runtime, c Conversation) (legacyVerdict, error) {
	for {
		h, kept, err := s.historyOf(ctx, rt, c)
		if err != nil {
			return legacyVerdict{}, err
		}
		first, affected, err := s.firstPrivate(ctx, rt, c.ID, h)
		if err != nil || affected {
			return legacyVerdict{first: first, affected: affected}, err
		}
		settled, err := s.historyEndsAt(ctx, rt, c, h.newest)
		if err != nil || settled || !kept {
			if !settled {
				s.forgetHistory(c.ID)
			}
			return legacyVerdict{settled: settled}, err
		}
		s.forgetHistory(c.ID)
	}
}

func (s *Service) classifyLegacy(ctx context.Context, rt Runtime, c Conversation) error {
	v, err := s.legacyVerdictOf(ctx, rt, c)
	if err != nil || !v.affected && !v.settled {
		return err
	}
	var hold sql.NullInt64
	if v.affected {
		hold = sql.NullInt64{Int64: v.first, Valid: true}
	}
	_, err = s.db.ExecContext(ctx, `UPDATE conversations SET owner_only_scan = 0,
			owner_only_content = owner_only_content OR ?2,
			reader_hold_from = CASE WHEN ?2 = 1 AND EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?1)
				THEN ?3 ELSE reader_hold_from END
		WHERE id = ?1 AND owner_only_scan = 1`, c.ID, v.affected, hold)
	if err != nil {
		return err
	}
	s.forgetHistory(c.ID)
	if v.affected {
		s.noticeAfterClassifying(ctx, c.ID)
	}
	return nil
}

func (s *Service) legacyState(ctx context.Context, id int64) (pending, marked bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT owner_only_scan = 1, owner_only_content = 1 FROM conversations WHERE id = ?`, id).Scan(&pending, &marked)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	return pending, marked, err
}

func (s *Service) settleLegacy(ctx context.Context, rt Runtime, c Conversation) error {
	pending, _, err := s.legacyState(ctx, c.ID)
	if err != nil || !pending {
		return err
	}
	return s.classifyLegacy(ctx, rt, c)
}

func (s *Service) heldForOthers(ctx context.Context, rt Runtime, c Conversation) (bool, error) {
	if err := s.settleLegacy(ctx, rt, c); err != nil {
		return false, err
	}
	pending, marked, err := s.legacyState(ctx, c.ID)
	if err != nil {
		return false, err
	}
	if pending && !marked {
		return false, errClassifyBusy
	}
	return holdsOwnerOnly(ctx, s.db, c.ID)
}

func (s *Service) heldUnderGate(ctx context.Context, rt Runtime, c Conversation) (bool, error) {
	pending, marked, err := s.legacyState(ctx, c.ID)
	if err != nil || !pending {
		return marked, err
	}
	gateCtx, cancel := context.WithTimeout(ctx, s.admitLimit)
	defer cancel()
	release, err := s.gate.Change(gateCtx, c.ID)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, errClassifyBusy
	}
	defer release()
	return s.heldForOthers(ctx, rt, c)
}

func (s *Service) heldWithoutWriting(ctx context.Context, rt Runtime, c Conversation) (bool, error) {
	pending, marked, err := s.legacyState(ctx, c.ID)
	if err != nil || !pending {
		return marked, err
	}
	if marked {
		return true, nil
	}
	v, err := s.legacyVerdictOf(ctx, rt, c)
	if err != nil {
		return false, err
	}
	if !v.affected && !v.settled {
		return false, errClassifyBusy
	}
	return v.affected, nil
}

func readerHold(ctx context.Context, q Querier, id int64) (int64, error) {
	var from sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT CASE WHEN owner_only_scan = 1 THEN 1 WHEN reader_parts_shown_at IS NOT NULL THEN 0 ELSE reader_hold_from END FROM conversations WHERE id = ?`, id).Scan(&from)
	if errors.Is(err, sql.ErrNoRows) {
		return 1, nil
	}
	return from.Int64, err
}

func (s *Service) StartLegacyClassification() {
	s.goBackground(func() {
		tick := time.NewTicker(legacySweepEvery)
		defer tick.Stop()
		for {
			if s.agent != nil {
				if err := s.classifyPending(s.closing); err != nil && s.closing.Err() == nil {
					slog.Warn("conversations: classifying older conversations is incomplete, will retry", "err", err)
				}
			}
			if err := s.noticePendingHeldParts(s.closing); err != nil && s.closing.Err() == nil {
				slog.Warn("conversations: telling owners about hidden parts is incomplete, will retry", "err", err)
			}
			select {
			case <-s.closing.Done():
				return
			case <-tick.C:
			}
		}
	})
}

type pendingConversation struct {
	id, workspace, owner, agent int64
}

func (s *Service) pendingScans(ctx context.Context, shared bool, after int64) ([]pendingConversation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.workspace_id, c.owner_id, c.agent_id FROM conversations c
		WHERE c.owner_only_scan = 1 AND c.id > ?1
		AND EXISTS (SELECT 1 FROM conversation_members m WHERE m.conversation_id = c.id) = ?2
		ORDER BY c.id LIMIT 50`, after, shared)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pendingConversation
	for rows.Next() {
		var p pendingConversation
		if err := rows.Scan(&p.id, &p.workspace, &p.owner, &p.agent); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) classifyPending(ctx context.Context) error {
	rt, err := s.exportRuntime(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, shared := range []bool{true, false} {
		var after int64
		for {
			batch, err := s.pendingScans(ctx, shared, after)
			if err != nil {
				return err
			}
			if len(batch) == 0 {
				break
			}
			for _, p := range batch {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := s.classifyHeld(ctx, rt, p); err != nil {
					failed = err
				}
				after = p.id
			}
		}
	}
	if failed == nil {
		s.forgetHistories()
	}
	return failed
}

func (s *Service) classifyHeld(ctx context.Context, rt Runtime, p pendingConversation) error {
	c := Conversation{ID: p.id, WorkspaceID: p.workspace, Owner: Person{ID: p.owner}, viewer: p.owner, agentID: p.agent}
	if err := s.readAhead(ctx, rt, c); err != nil {
		return err
	}
	gateCtx, cancel := context.WithTimeout(ctx, s.admitLimit)
	defer cancel()
	release, err := s.gate.Change(gateCtx, p.id)
	if err != nil {
		return err
	}
	defer release()
	return s.classifyLegacy(ctx, rt, c)
}

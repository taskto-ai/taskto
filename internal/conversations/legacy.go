package conversations

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"time"

	"taskto.ai/taskto/internal/browser"
)

const legacySweepEvery = 5 * time.Minute

var ownerOnlyMarks = [][]byte{[]byte("read_file"), []byte("search_files"), []byte("browser_")}

type legacyScan struct {
	first    int64
	browsers []browserResult
	testing  map[string]bool
}

type browserResult struct {
	entry int64
	call  string
}

type legacyEntry struct {
	ID    int64 `json:"id"`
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

func newLegacyScan() *legacyScan {
	return &legacyScan{first: math.MaxInt64, testing: map[string]bool{}}
}

func (l *legacyScan) note(entry int64) {
	l.first = min(l.first, max(entry, 1))
}

func (l *legacyScan) observe(raw json.RawMessage) {
	var entry legacyEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		id, _ := entryID(raw)
		l.note(id)
		return
	}
	for _, m := range entry.Model {
		switch {
		case m.Role == "assistant":
			l.observeCalls(m.Content)
		case m.Role != "toolResult" || m.IsError:
		case IsFileSourceTool(m.ToolName):
			l.note(entry.ID)
		case IsBrowserPageTool(m.ToolName):
			l.browsers = append(l.browsers, browserResult{entry.ID, m.ToolCallID})
		case m.ToolName == cliTool && mentionsOwnerOnlyTool(m.Content, m.Details):
			l.note(entry.ID)
		}
	}
}

func (l *legacyScan) observeCalls(content json.RawMessage) {
	var parts []legacyPart
	if json.Unmarshal(content, &parts) != nil {
		return
	}
	for _, p := range parts {
		if p.Type == "toolCall" && IsBrowserPageTool(p.Name) && p.ID != "" && !UsesPersonalBrowser(p.Arguments) {
			l.testing[p.ID] = true
		}
	}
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

func mentionsOwnerOnlyTool(parts ...json.RawMessage) bool {
	for _, p := range parts {
		for _, mark := range ownerOnlyMarks {
			if bytes.Contains(p, mark) {
				return true
			}
		}
	}
	return false
}

func (l *legacyScan) firstAffected() (int64, bool) {
	first := l.first
	for _, r := range l.browsers {
		if r.call == "" || !l.testing[r.call] {
			first = min(first, max(r.entry, 1))
		}
	}
	return first, first != math.MaxInt64
}

func (s *Service) scanLegacy(ctx context.Context, rt Runtime, c Conversation) (int64, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	scan := newLegacyScan()
	var before int64
	for {
		entries, more, err := s.exportPageOf(ctx, rt, c, before)
		if err != nil {
			return 0, false, err
		}
		for _, raw := range entries {
			scan.observe(raw)
		}
		if !more {
			first, found := scan.firstAffected()
			return first, found, nil
		}
		if len(entries) == 0 {
			return 0, false, ErrNoTranscript
		}
		first, err := entryID(entries[0])
		if err != nil || first < 1 || (before != 0 && first >= before) {
			return 0, false, ErrNoTranscript
		}
		before = first
	}
}

func (s *Service) classifyLegacy(ctx context.Context, rt Runtime, c Conversation) error {
	first, found, err := s.scanLegacy(ctx, rt, c)
	if err != nil {
		return err
	}
	var hold sql.NullInt64
	if found {
		hold = sql.NullInt64{Int64: first, Valid: true}
	}
	_, err = s.db.ExecContext(ctx, `UPDATE conversations SET owner_only_scan = 0,
			owner_only_content = owner_only_content OR ?2,
			reader_hold_from = CASE WHEN ?2 = 1 AND EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?1)
				THEN ?3 ELSE reader_hold_from END
		WHERE id = ?1 AND owner_only_scan = 1`, c.ID, found, hold)
	return err
}

func (s *Service) settleLegacy(ctx context.Context, rt Runtime, c Conversation) error {
	var pending bool
	if err := s.db.QueryRowContext(ctx, `SELECT owner_only_scan = 1 FROM conversations WHERE id = ?`, c.ID).Scan(&pending); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if !pending {
		return nil
	}
	return s.classifyLegacy(ctx, rt, c)
}

func (s *Service) heldForOthers(ctx context.Context, rt Runtime, c Conversation) (bool, error) {
	if err := s.settleLegacy(ctx, rt, c); err != nil {
		return false, err
	}
	return holdsOwnerOnly(ctx, s.db, c.ID)
}

func readerHold(ctx context.Context, q Querier, id int64) (int64, error) {
	var from sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT CASE WHEN owner_only_scan = 1 THEN 1 ELSE reader_hold_from END FROM conversations WHERE id = ?`, id).Scan(&from)
	if errors.Is(err, sql.ErrNoRows) {
		return 1, nil
	}
	return from.Int64, err
}

func (s *Service) StartLegacyClassification() {
	if s.agent == nil {
		return
	}
	s.goBackground(func() {
		tick := time.NewTicker(legacySweepEvery)
		defer tick.Stop()
		for {
			if err := s.classifyPending(s.closing); err != nil && s.closing.Err() == nil {
				slog.Warn("conversations: classifying older conversations is incomplete, will retry", "err", err)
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
	return failed
}

func (s *Service) classifyHeld(ctx context.Context, rt Runtime, p pendingConversation) error {
	gateCtx, cancel := context.WithTimeout(ctx, s.admitLimit)
	defer cancel()
	release, err := s.gate.Change(gateCtx, p.id)
	if err != nil {
		return err
	}
	defer release()
	c := Conversation{ID: p.id, WorkspaceID: p.workspace, Owner: Person{ID: p.owner}, viewer: p.owner, agentID: p.agent}
	return s.classifyLegacy(ctx, rt, c)
}

package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/usage"
)

var ErrGone = errors.New("the agent runtime doesn't have this conversation")

var ErrRuntimeDown = errors.New("the agent runtime isn't answering")

var errSubmissionState = errors.New("the agent runtime gave a submission an unusable state")

var ErrRuntimeOff = fmt.Errorf("%w: the agent runtime is off", ErrRuntimeDown)

const settleWait = time.Hour

func (s *Service) transcriptRuntime(ctx context.Context) (Runtime, error) {
	if s.agent == nil {
		return nil, fmt.Errorf("%w: %w: the agent runtime is off", ErrNoTranscript, ErrRuntimeDown)
	}
	rt, err := s.exportRuntime(ctx)
	if err != nil && errors.Is(err, ErrNoTranscript) {
		err = fmt.Errorf("%w: %w", ErrRuntimeDown, err)
	}
	return rt, err
}

func (s *Service) Transcript(ctx context.Context, agentID int64) (string, error) {
	rt, err := s.transcriptRuntime(ctx)
	if err != nil {
		return "", err
	}
	return s.runtimeTranscript(ctx, rt, agentID)
}

func (s *Service) runtimeTranscript(ctx context.Context, rt Runtime, agentID int64) (string, error) {
	callCtx, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	msgs, err := rt.Messages(callCtx, agentID)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var se *agentrt.StatusError
		switch {
		case errors.As(err, &se) && se.Code == http.StatusNotFound:
			return "", ErrGone
		case errors.As(err, &se):
			return "", fmt.Errorf("%w: %w", ErrNoTranscript, err)
		}
		return "", fmt.Errorf("%w: %w: %w", ErrNoTranscript, ErrRuntimeDown, err)
	}
	return joinTranscript(msgs), nil
}

func joinTranscript(msgs []agentrt.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		if (m.Role != "user" && m.Role != "assistant") || strings.TrimSpace(m.Text) == "" {
			continue
		}
		b.WriteString(m.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

func (s *Service) readerTranscript(ctx context.Context, c Conversation) (string, error) {
	rt, err := s.transcriptRuntime(ctx)
	if err != nil {
		return "", err
	}
	msgs, err := s.entryMessages(ctx, rt, c)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: %w: %w", ErrNoTranscript, ErrRuntimeDown, err)
	}
	return joinTranscript(msgs), nil
}

type entryPage struct {
	Entries []json.RawMessage `json:"entries"`
	Before  *int64            `json:"before"`
}

func (s *Service) entryCursor(ctx context.Context, rt Runtime, agentID int64) (int64, error) {
	raw, err := rt.Entries(ctx, agentID, 0, maxPageEntries)
	if err != nil {
		return 0, err
	}
	var page entryPage
	if err := json.Unmarshal(raw, &page); err != nil {
		return 0, err
	}
	var cursor int64
	for _, raw := range page.Entries {
		var entry struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal(raw, &entry); err != nil {
			return 0, err
		}
		if entry.ID > cursor {
			cursor = entry.ID
		}
	}
	return cursor, nil
}

func (s *Service) markWhenSettled(rt Runtime, p Principal, engine string, sub int64, held *budgets.Reservation) {
	s.goBackground(func() {
		defer held.EndTurn()
		ctx, cancel := context.WithTimeout(s.closing, settleWait)
		defer cancel()
		if _, err := rt.Wait(ctx, sub); err != nil {
			return
		}
		if err := s.recordAgentUsage(ctx, rt, p, engine); err != nil {
			slog.Warn("conversations: recording agent token usage", "conversation", p.Conversation, "err", err)
		} else {
			held.Release(context.Background())
		}
		if err := s.touch(s.closing, p.Conversation, p.AgentConversation, false); err != nil && s.closing.Err() == nil {
			slog.Warn("conversations: marking a conversation updated after a reply", "conversation", p.Conversation, "err", err)
		}
	})
}

type usageTotals struct {
	turns                                int64
	input, output, cacheRead, cacheWrite *int64
	partial                              [4]bool
}

func (t *usageTotals) add(u *messageUsage) {
	counts := [4]*int64{reportedCount(u.Input), reportedCount(u.Output), reportedCount(u.CacheRead), reportedCount(u.CacheWrite)}
	t.input, t.output = usage.Sum(t.input, counts[0]), usage.Sum(t.output, counts[1])
	t.cacheRead, t.cacheWrite = usage.Sum(t.cacheRead, counts[2]), usage.Sum(t.cacheWrite, counts[3])
	for i, c := range counts {
		t.partial[i] = t.partial[i] || c == nil
	}
}

type usageKey struct{ provider, model string }

func (s *Service) ensureUsageMark(ctx context.Context, rt Runtime, conversation, agentID int64) error {
	var mark sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT usage_mark FROM conversations WHERE id = ?`, conversation).Scan(&mark); err != nil || mark.Valid {
		return err
	}
	cursor, err := s.entryCursor(ctx, rt, agentID)
	if err != nil {
		return err
	}
	return s.startUsageMark(ctx, conversation, cursor)
}

func (s *Service) startUsageMark(ctx context.Context, conversation, cursor int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE conversations SET usage_mark = ? WHERE id = ? AND usage_mark IS NULL`, cursor, conversation)
	return err
}

func (s *Service) recordAgentUsage(ctx context.Context, rt Runtime, p Principal, engine string) error {
	return s.recordAgentUsageHeld(ctx, rt, p, engine, nil)
}

func (s *Service) recordAgentUsageHeld(ctx context.Context, rt Runtime, p Principal, engine string, held claim) error {
	for attempt := 0; attempt < 5; attempt++ {
		var mark sql.NullInt64
		if err := s.db.QueryRowContext(ctx, `SELECT usage_mark FROM conversations WHERE id = ?`, p.Conversation).Scan(&mark); err != nil {
			return err
		}
		if !mark.Valid {
			return nil
		}
		totals, top, err := s.collectAgentUsage(ctx, rt, p.AgentConversation, engine, mark.Int64)
		if err != nil {
			return err
		}
		if top <= mark.Int64 {
			return nil
		}
		claimed, err := s.claimAgentUsage(ctx, p, mark.Int64, top, totals, held)
		if err != nil || claimed {
			return err
		}
	}
	return nil
}

func (s *Service) claimAgentUsage(ctx context.Context, p Principal, mark, top int64, totals map[usageKey]usageTotals, held claim) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := stillHeld(ctx, tx, held); err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE conversations SET usage_mark = ? WHERE id = ? AND usage_mark = ?`, top, p.Conversation, mark)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	for key, count := range totals {
		funding, err := agentFunding(ctx, tx, key.provider)
		if err != nil {
			return false, err
		}
		entry := usage.Entry{
			User: p.User, Workspace: p.Workspace, Source: usage.SourceAgent, Engine: key.provider, Model: key.model, Funding: funding,
			CacheRead: count.cacheRead, CacheWrite: count.cacheWrite, Turns: count.turns, At: time.Now(),
			InputPartial: count.partial[0], OutputPartial: count.partial[1], CacheReadPartial: count.partial[2], CacheWritePartial: count.partial[3],
		}
		entry.Input, entry.InputUnreported = reportedOrNot(count.input)
		entry.Output, entry.OutputUnreported = reportedOrNot(count.output)
		if err := usage.RecordTx(ctx, tx, entry); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

type messageUsage struct {
	Input      json.RawMessage `json:"input"`
	Output     json.RawMessage `json:"output"`
	CacheRead  json.RawMessage `json:"cacheRead"`
	CacheWrite json.RawMessage `json:"cacheWrite"`
}

type usageMessage struct {
	Role     string        `json:"role"`
	Provider string        `json:"provider"`
	Model    string        `json:"model"`
	Usage    *messageUsage `json:"usage"`
}

func agentFunding(ctx context.Context, q providers.RowQuerier, provider string) (usage.Funding, error) {
	scope, err := providers.FundedBy(ctx, q, provider)
	if err != nil {
		return "", err
	}
	switch scope {
	case providers.ScopeWorkspace:
		return usage.FundingWorkspaceKey, nil
	case providers.ScopeUser:
		return usage.FundingPersonalProvider, nil
	}
	return "", nil
}

func reportedOrNot(n *int64) (int64, bool) {
	if n == nil {
		return 0, true
	}
	return *n, false
}

func reportedCount(raw json.RawMessage) *int64 {
	n, ok := count(raw)
	if !ok {
		return nil
	}
	return &n
}

func (m usageMessage) key(engine string) usageKey {
	name := m.Provider
	if name == "" {
		name = engine
	}
	model := m.Model
	if !usage.ValidModel(model) {
		model = ""
	}
	return usageKey{provider: name, model: model}
}

type usageEntry struct {
	ID    int64           `json:"id"`
	Kind  string          `json:"kind"`
	Data  json.RawMessage `json:"data"`
	Model []usageMessage  `json:"model"`
}

func (e usageEntry) sentOn(engine string) string {
	var data struct {
		Provider string `json:"provider"`
	}
	if e.Kind == "taskto.input" && json.Unmarshal(e.Data, &data) == nil && data.Provider != "" && len(data.Provider) <= maxProviderName {
		return data.Provider
	}
	return engine
}

func (s *Service) collectAgentUsage(ctx context.Context, rt Runtime, agentID int64, engine string, mark int64) (map[usageKey]usageTotals, int64, error) {
	var fresh []usageEntry
	top, before := int64(0), int64(0)
	for {
		raw, err := rt.Entries(ctx, agentID, before, maxPageEntries)
		if err != nil {
			return nil, 0, err
		}
		var page entryPage
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, 0, err
		}
		oldest := int64(0)
		for _, rawEntry := range page.Entries {
			var entry usageEntry
			if err := json.Unmarshal(rawEntry, &entry); err != nil {
				return nil, 0, err
			}
			if oldest == 0 || entry.ID < oldest {
				oldest = entry.ID
			}
			if entry.ID <= mark {
				continue
			}
			if entry.ID > top {
				top = entry.ID
			}
			fresh = append(fresh, entry)
		}
		if oldest == 0 || oldest <= mark || page.Before == nil || *page.Before <= 0 {
			break
		}
		if before != 0 && oldest >= before {
			return nil, 0, errors.New("the agent runtime's entries did not move back")
		}
		before = oldest
	}
	return totalsPerProvider(fresh, engine), top, nil
}

func totalsPerProvider(entries []usageEntry, engine string) map[usageKey]usageTotals {
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	totals := map[usageKey]usageTotals{}
	waiting, waitingOn := int64(0), ""
	unanswered := func() {
		if waiting > 0 && waitingOn != "" && len(waitingOn) <= maxProviderName {
			key := usageKey{provider: waitingOn}
			current := totals[key]
			current.turns += waiting
			current.partial = [4]bool{true, true, true, true}
			totals[key] = current
		}
	}
	for _, entry := range entries {
		for _, message := range entry.Model {
			if message.Role == "user" {
				unanswered()
				waiting, waitingOn = 1, entry.sentOn(engine)
			}
			if message.Role != "assistant" || message.Usage == nil {
				continue
			}
			key := message.key(engine)
			if key.provider == "" || len(key.provider) > maxProviderName || below(message.Usage.Input) || below(message.Usage.Output) {
				continue
			}
			current := totals[key]
			current.add(message.Usage)
			current.turns += waiting
			waiting = 0
			totals[key] = current
		}
	}
	unanswered()
	return totals
}

func (s *Service) OwnTranscript(ctx context.Context, workspace, user, id int64) (string, error) {
	return s.scopedTranscript(ctx, workspace, user, id, false)
}

func (s *Service) SharedTranscript(ctx context.Context, workspace, user, id int64) (string, error) {
	return s.scopedTranscript(ctx, workspace, user, id, true)
}

func (s *Service) scopedTranscript(ctx context.Context, workspace, user, id int64, shared bool) (string, error) {
	c, err := s.reach(ctx, workspace, user, id)
	if errors.Is(err, errNotFound) || (err == nil && (c.Owner.ID != user) != shared) {
		return "", ErrGone
	}
	if err != nil {
		return "", err
	}
	var text string
	if shared {
		text, err = s.readerTranscript(ctx, c)
	} else {
		text, err = s.Transcript(ctx, c.agentID)
	}
	if err != nil {
		return "", err
	}
	if err := s.stillSame(ctx, c); err != nil {
		if errors.Is(err, errNotFound) {
			return "", ErrGone
		}
		return "", err
	}
	if held, err := HoldsAccountContent(ctx, s.db, id); err != nil {
		return "", err
	} else if held {
		return "", ErrGone
	}
	return text, nil
}

func below(raw json.RawMessage) bool {
	n, ok := number(raw)
	return ok && n < 0
}

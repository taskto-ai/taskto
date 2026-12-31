package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

const (
	maxBatch           = 10
	maxWatched         = 32
	maxKeyLen          = 64
	maxDoneWhen        = 2048
	maxFolderLen       = 1024
	settlePoll         = 100 * time.Millisecond
	waitPoll           = time.Second
	itemSummaryRunes   = 160
	maxBatchesPerToken = 100
)

type BatchItem struct {
	Key       string   `json:"key"`
	Title     string   `json:"title"`
	Prompt    string   `json:"prompt"`
	Provider  string   `json:"provider"`
	Model     string   `json:"model"`
	Effort    string   `json:"effort"`
	DoneWhen  string   `json:"done_when"`
	Folder    string   `json:"folder"`
	Space     int64    `json:"space_id"`
	DependsOn []string `json:"depends_on"`
}

type AssistantChild struct {
	Key          string `json:"key,omitempty"`
	Conversation int64  `json:"conversation_id,omitempty"`
	State        string `json:"state"`
	DoneWhen     string `json:"done_when,omitempty"`
}

type batchRequest struct {
	Batch  string `json:"batch"`
	Title  string `json:"title"`
	Prompt string `json:"prompt"`
}

type batchRow struct {
	id, space, conversation int64
	key, state              string
	item                    BatchItem
}

func (s *Service) cleanBatch(ctx context.Context, a auth.AssistantClient, items []BatchItem) ([]BatchItem, error) {
	if len(items) == 0 || len(items) > maxBatch {
		return nil, ErrAssistantRequest
	}
	out := slices.Clone(items)
	keys := map[string]bool{}
	for i := range out {
		it := &out[i]
		title, ok := cleanTitle(it.Title)
		it.Key = strings.TrimSpace(it.Key)
		if !ok || it.Key == "" || len(it.Key) > maxKeyLen || !utf8.ValidString(it.Key) || keys[it.Key] {
			return nil, ErrAssistantRequest
		}
		keys[it.Key] = true
		if strings.TrimSpace(it.Prompt) == "" || len(it.Prompt) > 16<<10 || (it.Model == "") != (it.Provider == "") ||
			len(it.Model) > maxRefLen || len(it.Provider) > maxRefLen || isCLIProvider(it.Provider) ||
			it.Effort != "" && !validEffort(it.Effort) ||
			len(it.DoneWhen) > maxDoneWhen || !utf8.ValidString(it.DoneWhen) || it.Space < 0 ||
			len(it.Folder) > maxFolderLen || !utf8.ValidString(it.Folder) || it.Folder != "" && access.CheckName(it.Folder) != nil ||
			len(it.DependsOn) > maxBatch {
			return nil, ErrAssistantRequest
		}
		if err := s.assistantModel(ctx, a.User, a.Token.WorkspaceID, it.Provider, it.Model); err != nil {
			return nil, err
		}
		it.Title = title
		if it.Effort == "default" {
			it.Effort = ""
		}
	}
	for _, it := range out {
		for i, dep := range it.DependsOn {
			if dep == it.Key || !keys[dep] || slices.Contains(it.DependsOn[:i], dep) {
				return nil, ErrAssistantRequest
			}
		}
	}
	if cyclic(out) {
		return nil, ErrAssistantRequest
	}
	return out, nil
}

func cyclic(items []BatchItem) bool {
	waiting := map[string]int{}
	after := map[string][]string{}
	for _, it := range items {
		waiting[it.Key] = len(it.DependsOn)
		for _, dep := range it.DependsOn {
			after[dep] = append(after[dep], it.Key)
		}
	}
	var ready []string
	for _, it := range items {
		if len(it.DependsOn) == 0 {
			ready = append(ready, it.Key)
		}
	}
	seen := 0
	for len(ready) > 0 {
		key := ready[len(ready)-1]
		ready = ready[:len(ready)-1]
		seen++
		for _, next := range after[key] {
			if waiting[next]--; waiting[next] == 0 {
				ready = append(ready, next)
			}
		}
	}
	return seen != len(items)
}

func foldersOverlap(a, b string) bool {
	a, b = strings.ToLower(a)+"/", strings.ToLower(b)+"/"
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

func (s *Service) batchSpace(ctx context.Context, tx *sql.Tx, a auth.AssistantClient, space int64) (int64, error) {
	var private int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM spaces WHERE workspace_id=? AND owner_id=? AND kind='private'`, a.Token.WorkspaceID, a.User).Scan(&private); err != nil {
		return 0, err
	}
	if space == 0 || space == private {
		return private, nil
	}
	if s.childAccess == nil {
		return 0, ErrAssistantRequest
	}
	sp, err := s.childAccess.CheckTx(ctx, tx, a.User, space)
	if err != nil {
		return 0, err
	}
	if sp.WorkspaceID != a.Token.WorkspaceID || sp.ArchivedAt != nil || !sp.Access.Allows(access.Write) {
		return 0, access.ErrNotFound
	}
	return space, nil
}

func batchSummary(items []BatchItem) batchRequest {
	titles := make([]string, len(items))
	var prompt strings.Builder
	for i, it := range items {
		titles[i] = it.Title
		text := []rune(strings.Join(strings.Fields(it.Prompt), " "))
		if len(text) > itemSummaryRunes {
			text = append(text[:itemSummaryRunes], '…')
		}
		fmt.Fprintf(&prompt, "%d. [%s] %s", i+1, it.Key, string(text))
		if len(it.DependsOn) > 0 {
			fmt.Fprintf(&prompt, " (after %s)", strings.Join(it.DependsOn, ", "))
		}
		prompt.WriteString("\n")
	}
	return batchRequest{Batch: strconv.Itoa(len(items)), Title: strings.Join(titles, ", "), Prompt: strings.TrimSpace(prompt.String())}
}

func (s *Service) AssistantOpenBatch(ctx context.Context, a auth.AssistantClient, items []BatchItem) (AssistantResult, error) {
	g := a.Token.Assistant
	if g == nil || (g.Open != "ask" && g.Open != "automatic") {
		return AssistantResult{}, auth.ErrTokenInvalid
	}
	items, err := s.cleanBatch(ctx, a, items)
	if err != nil {
		return AssistantResult{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AssistantResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := a.Check(ctx, tx); err != nil {
		return AssistantResult{}, err
	}
	for i := range items {
		if items[i].Folder == "" {
			items[i].Space = 0
			continue
		}
		if items[i].Space, err = s.batchSpace(ctx, tx, a, items[i].Space); err != nil {
			return AssistantResult{}, err
		}
	}
	for i, x := range items {
		for _, y := range items[i+1:] {
			if x.Folder != "" && y.Folder != "" && x.Space == y.Space && foldersOverlap(x.Folder, y.Folder) {
				return AssistantResult{}, ErrAssistantRequest
			}
		}
	}
	t := a.Token
	if _, err := tx.ExecContext(ctx, `DELETE FROM assistant_starts WHERE token_id=? AND conversation_id IS NULL AND state='pending' AND expires_at<=strftime('%Y-%m-%dT%H:%M:%fZ','now')`, t.ID); err != nil {
		return AssistantResult{}, err
	}
	var stored int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM assistant_batches WHERE token_id=?`, t.ID).Scan(&stored); err != nil {
		return AssistantResult{}, err
	}
	if stored >= maxBatchesPerToken {
		return AssistantResult{}, ErrAssistantRequest
	}
	out := AssistantResult{State: "started"}
	state := "open"
	var start any
	if t.Assistant.Open == "ask" {
		queued, err := QueueAssistantRequest(ctx, tx, a, batchSummary(items))
		if err != nil {
			return AssistantResult{}, err
		}
		out, state, start = queued, "pending", queued.Request
	}
	var batch int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO assistant_batches(token_id,revision,start_id,state) VALUES(?,?,?,?) RETURNING id`, t.ID, t.ScopeRevision, start, state).Scan(&batch); err != nil {
		return AssistantResult{}, err
	}
	for _, it := range items {
		deps, err := json.Marshal(append([]string{}, it.DependsOn...))
		if err != nil {
			return AssistantResult{}, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO assistant_batch_items(batch_id,item_key,title,prompt,provider,model,effort,done_when,folder,space_id,depends_on,state)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,'queued')`, batch, it.Key, it.Title, it.Prompt, it.Provider, it.Model, it.Effort, it.DoneWhen, it.Folder, it.Space, string(deps))
		if err != nil {
			return AssistantResult{}, err
		}
	}
	if state == "open" {
		if err := recordManaged(ctx, tx, t, "open_conversations", len(items)); err != nil {
			return AssistantResult{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return AssistantResult{}, err
	}
	if state == "pending" {
		return out, nil
	}
	if err := s.advanceBatch(ctx, a, batch); err != nil {
		return AssistantResult{}, err
	}
	out.Conversations, err = s.batchReport(ctx, a, batch)
	return out, err
}

func recordManaged(ctx context.Context, tx *sql.Tx, t auth.Token, action string, n int) error {
	return audit.Record(ctx, tx, audit.Event{Workspace: t.WorkspaceID, Action: audit.AssistantConversationManaged, TargetType: audit.TargetAccessToken, Target: t.ID,
		Details: audit.Details{"action": action, "conversations": n}})
}

func (s *Service) acceptBatch(ctx context.Context, a auth.AssistantClient, request int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := a.Check(ctx, tx); err != nil {
		return err
	}
	t := a.Token
	res, err := tx.ExecContext(ctx, `UPDATE assistant_starts SET state='started',request=NULL WHERE id=? AND token_id=? AND revision=? AND state='pending'
 AND conversation_id IS NULL AND expires_at>strftime('%Y-%m-%dT%H:%M:%fZ','now')`, request, t.ID, t.ScopeRevision)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		if err == nil {
			err = sql.ErrNoRows
		}
		return err
	}
	var batch int64
	if err := tx.QueryRowContext(ctx, `UPDATE assistant_batches SET state='open',request_id=start_id,start_id=NULL WHERE start_id=? AND token_id=? AND revision=? AND state='pending' RETURNING id`, request, t.ID, t.ScopeRevision).Scan(&batch); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM assistant_batch_items WHERE batch_id=?`, batch).Scan(&n); err != nil {
		return err
	}
	err = audit.Record(ctx, tx, audit.Event{Workspace: t.WorkspaceID, Action: audit.AssistantRequestDecided, TargetType: audit.TargetAccessToken, Target: t.ID,
		Details: audit.Details{"accepted": true, "request_id": request, "conversations": n}})
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_ = s.advanceBatch(ctx, a, batch)
	return nil
}

func (s *Service) bindBatchItem(ctx context.Context, tx *sql.Tx, t auth.Token, item, conversation int64) error {
	res, err := tx.ExecContext(ctx, `UPDATE assistant_batch_items SET state='started',prompt='',conversation_id=? WHERE id=? AND state='queued'
 AND batch_id IN (SELECT id FROM assistant_batches WHERE token_id=? AND revision=? AND state='open')`, conversation, item, t.ID, t.ScopeRevision)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		if err == nil {
			err = auth.ErrTokenInvalid
		}
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO assistant_starts(token_id,revision,conversation_id,state) VALUES(?,?,?,'starting')`, t.ID, t.ScopeRevision, conversation)
	return err
}

func (s *Service) failBatchItem(ctx context.Context, item int64) {
	_, _ = s.db.ExecContext(context.WithoutCancel(ctx), `UPDATE assistant_batch_items SET state='failed',prompt='' WHERE id=?`, item)
}

func (s *Service) batchRows(ctx context.Context, a auth.AssistantClient, batch int64, open bool) ([]batchRow, error) {
	state := ""
	if open {
		state = " AND b.state='open'"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT i.id,i.item_key,i.title,i.prompt,i.provider,i.model,i.effort,i.done_when,i.folder,i.space_id,i.depends_on,i.state,coalesce(i.conversation_id,0)
 FROM assistant_batch_items i JOIN assistant_batches b ON b.id=i.batch_id WHERE b.id=? AND b.token_id=? AND b.revision=?`+state+` ORDER BY i.id`, batch, a.Token.ID, a.Token.ScopeRevision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []batchRow
	for rows.Next() {
		var r batchRow
		var deps string
		it := &r.item
		if err := rows.Scan(&r.id, &r.key, &it.Title, &it.Prompt, &it.Provider, &it.Model, &it.Effort, &it.DoneWhen, &it.Folder, &r.space, &deps, &r.state, &r.conversation); err != nil {
			return nil, err
		}
		it.Key = r.key
		if err := json.Unmarshal([]byte(deps), &it.DependsOn); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) settledState(ctx context.Context, a auth.AssistantClient, rt Runtime, id int64) (string, error) {
	p, sub, err := s.assistantScope(ctx, a, id, false, true)
	if err != nil {
		return "", err
	}
	st, err := submissionState(ctx, rt, p.AgentConversation, sub, settlePoll)
	if err != nil {
		return st, err
	}
	return s.questionState(ctx, a, id, st)
}

func (s *Service) stateBetweenTurns(ctx context.Context, a auth.AssistantClient, rt Runtime, id int64) (string, error) {
	unlock, err := s.lockOrigin(ctx, conversationLock(id))
	if err != nil {
		return "", err
	}
	defer unlock()
	return s.settledState(ctx, a, rt, id)
}

func (s *Service) prerequisiteState(ctx context.Context, a auth.AssistantClient, rt Runtime, id int64) (string, error) {
	st, err := s.stateBetweenTurns(ctx, a, rt, id)
	if !errors.Is(err, ErrGone) {
		return st, err
	}
	var controlled bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM assistant_starts WHERE conversation_id=? AND token_id=?)`, id, a.Token.ID).Scan(&controlled); err != nil {
		return "", err
	}
	if !controlled {
		return "gone", nil
	}
	return "", err
}

func (s *Service) advanceBatch(ctx context.Context, a auth.AssistantClient, batch int64) error {
	unlock, err := s.lockOrigin(ctx, "assistant-batch:"+strconv.FormatInt(batch, 10))
	if err != nil {
		return err
	}
	defer unlock()
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return err
	}
	for range maxBatch + 1 {
		rows, err := s.batchRows(ctx, a, batch, true)
		if err != nil {
			return err
		}
		byKey := map[string]*batchRow{}
		for i := range rows {
			byKey[rows[i].key] = &rows[i]
		}
		changed := false
		for i := range rows {
			r := &rows[i]
			if r.state != "queued" {
				continue
			}
			ready, dead := true, false
			for _, dep := range r.item.DependsOn {
				d := byKey[dep]
				switch d.state {
				case "failed":
					dead = true
				case "queued":
					ready = false
				default:
					st, err := s.prerequisiteState(ctx, a, rt, d.conversation)
					switch {
					case err != nil:
						return err
					case st == "running" || st == needsAnswer:
						ready = false
					case st != "done":
						dead = true
					}
				}
			}
			switch {
			case dead:
				s.failBatchItem(ctx, r.id)
				r.state, changed = "failed", true
			case ready:
				p := AssistantPrompt{Title: r.item.Title, Prompt: itemPrompt(*r), Provider: r.item.Provider, Model: r.item.Model, Effort: r.item.Effort}
				if _, err := s.startAssistant(ctx, a, p, 0, r.id); err != nil {
					if !s.itemQueued(ctx, r.id) {
						r.state, changed = "failed", true
						continue
					}
					return err
				}
				r.state, changed = "started", true
				if err := s.db.QueryRowContext(ctx, `SELECT coalesce(conversation_id,0) FROM assistant_batch_items WHERE id=?`, r.id).Scan(&r.conversation); err != nil {
					return err
				}
			}
		}
		if !changed {
			return nil
		}
	}
	return nil
}

func (s *Service) itemQueued(ctx context.Context, item int64) bool {
	var queued bool
	err := s.db.QueryRowContext(context.WithoutCancel(ctx), `SELECT state='queued' FROM assistant_batch_items WHERE id=?`, item).Scan(&queued)
	return err == nil && queued
}

func itemPrompt(r batchRow) string {
	p := r.item.Prompt
	if r.item.Folder != "" {
		p += fmt.Sprintf("\n\nKeep every file you write inside the folder %q of space %d.", r.item.Folder, r.space)
	}
	if r.item.DoneWhen != "" {
		p += "\n\nDone when: " + r.item.DoneWhen
	}
	return p
}

func (s *Service) batchReport(ctx context.Context, a auth.AssistantClient, batch int64) ([]AssistantChild, error) {
	rows, err := s.batchRows(ctx, a, batch, false)
	if err != nil {
		return nil, err
	}
	out := make([]AssistantChild, len(rows))
	for i, r := range rows {
		out[i] = AssistantChild{Key: r.key, Conversation: r.conversation, State: r.state, DoneWhen: r.item.DoneWhen}
	}
	return out, nil
}

func (s *Service) batchStatus(ctx context.Context, a auth.AssistantClient, request int64) ([]AssistantChild, error) {
	var batch int64
	var state string
	err := s.db.QueryRowContext(ctx, `SELECT id,state FROM assistant_batches WHERE request_id=? AND token_id=? AND revision=?`, request, a.Token.ID, a.Token.ScopeRevision).Scan(&batch, &state)
	if errors.Is(err, sql.ErrNoRows) || err == nil && state != "open" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := s.advanceBatch(ctx, a, batch); err != nil {
		return nil, err
	}
	return s.batchReport(ctx, a, batch)
}

func (s *Service) AssistantWaitMany(ctx context.Context, a auth.AssistantClient, ids []int64, first bool, seconds int) (AssistantResult, error) {
	g := a.Token.Assistant
	if g == nil || !g.Change && !a.Token.ReadConversations {
		return AssistantResult{}, auth.ErrTokenInvalid
	}
	if len(ids) == 0 || len(ids) > maxWatched || seconds < 0 || seconds > 20 {
		return AssistantResult{}, ErrAssistantRequest
	}
	for i, id := range ids {
		if id <= 0 || slices.Contains(ids[:i], id) {
			return AssistantResult{}, ErrAssistantRequest
		}
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return AssistantResult{}, err
	}
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	for {
		out, err := s.waitPass(ctx, a, rt, ids, first)
		if err != nil || out.State != "running" || !time.Now().Before(deadline) {
			return out, err
		}
		select {
		case <-ctx.Done():
			return AssistantResult{}, ctx.Err()
		case <-time.After(waitPoll):
		}
	}
}

func (s *Service) waitPass(ctx context.Context, a auth.AssistantClient, rt Runtime, ids []int64, first bool) (AssistantResult, error) {
	for _, id := range ids {
		if _, _, err := s.assistantScope(ctx, a, id, false, false); err != nil {
			return AssistantResult{}, err
		}
	}
	batches, err := s.batchesOf(ctx, a, ids)
	if err != nil {
		return AssistantResult{}, err
	}
	for _, b := range batches {
		if err := s.advanceBatch(ctx, a, b); err != nil {
			return AssistantResult{}, err
		}
	}
	watched := slices.Clone(ids)
	var rows []batchRow
	for _, b := range batches {
		more, err := s.batchRows(ctx, a, b, false)
		if err != nil {
			return AssistantResult{}, err
		}
		for _, r := range more {
			if r.conversation != 0 && !slices.Contains(watched, r.conversation) {
				watched = append(watched, r.conversation)
			}
		}
		rows = append(rows, more...)
	}
	out := AssistantResult{State: "running"}
	settledIDs, askingIDs, settledAll, asking, running := 0, 0, true, false, false
	for _, id := range watched {
		asked := slices.Contains(ids, id)
		st, err := s.settledState(ctx, a, rt, id)
		if err == nil && st == unanswered {
			st, err = s.stateBetweenTurns(ctx, a, rt, id)
		}
		if errors.Is(err, ErrGone) && !asked {
			st, err = "gone", nil
		}
		if err != nil {
			return AssistantResult{}, err
		}
		c := AssistantChild{Conversation: id, State: st}
		for _, r := range rows {
			if r.conversation == id {
				c.Key, c.DoneWhen = r.key, r.item.DoneWhen
			}
		}
		switch {
		case st == "running":
			settledAll, running = false, true
		case st == needsAnswer:
			settledAll, asking = false, true
			if asked {
				askingIDs++
			}
		case asked:
			settledIDs++
		}
		out.Conversations = append(out.Conversations, c)
	}
	for _, r := range rows {
		if r.conversation == 0 {
			settledAll = settledAll && r.state != "queued"
			out.Conversations = append(out.Conversations, AssistantChild{Key: r.key, State: r.state, DoneWhen: r.item.DoneWhen})
		}
	}
	switch {
	case first && settledIDs > 0 || !first && settledAll:
		out.State = "done"
	case first && askingIDs > 0 || !first && asking && !running:
		out.State = needsAnswer
	}
	return out, nil
}

func (s *Service) batchesOf(ctx context.Context, a auth.AssistantClient, ids []int64) ([]int64, error) {
	var out []int64
	for _, id := range ids {
		var b int64
		err := s.db.QueryRowContext(ctx, `SELECT i.batch_id FROM assistant_batch_items i JOIN assistant_batches b ON b.id=i.batch_id
 WHERE i.conversation_id=? AND b.token_id=?`, id, a.Token.ID).Scan(&b)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out, nil
}

func (s *Service) AssistantManage(ctx context.Context, a auth.AssistantClient, name string, id int64, title string) (AssistantResult, error) {
	g := a.Token.Assistant
	if g == nil || !g.Change {
		return AssistantResult{}, auth.ErrTokenInvalid
	}
	if id <= 0 || name != "rename_conversation" && name != "conclude_conversation" {
		return AssistantResult{}, ErrAssistantRequest
	}
	clean, ok := cleanTitle(title)
	if name == "rename_conversation" && (!ok || clean == "") {
		return AssistantResult{}, ErrAssistantRequest
	}
	release, err := s.gate.Use(ctx, id)
	if err != nil {
		return AssistantResult{}, err
	}
	defer release()
	unlock, err := s.lockOrigin(ctx, conversationLock(id))
	if err != nil {
		return AssistantResult{}, err
	}
	defer unlock()
	if _, _, err := s.assistantPrincipal(ctx, a, id, false); err != nil {
		return AssistantResult{}, err
	}
	out := AssistantResult{Conversation: id}
	if name == "conclude_conversation" {
		rt, err := s.startRuntime(ctx)
		if err != nil {
			return AssistantResult{}, err
		}
		st, err := s.settledState(ctx, a, rt, id)
		if err != nil {
			return AssistantResult{}, err
		}
		if st == "running" {
			return AssistantResult{}, ErrAssistantRequest
		}
	}
	cited, err := s.citesPrivateFiles(ctx, a.Token.WorkspaceID, a.User, clean)
	if err != nil {
		return AssistantResult{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AssistantResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := a.Check(ctx, tx); err != nil {
		return AssistantResult{}, err
	}
	t := a.Token
	if name == "rename_conversation" {
		out.State = "renamed"
		res, err := tx.ExecContext(ctx, `UPDATE conversations SET title=? WHERE id=? AND owner_id=? AND tools_held=1 AND archived_at IS NULL
 AND EXISTS(SELECT 1 FROM assistant_starts WHERE conversation_id=conversations.id AND token_id=? AND concluded=0)`, clean, id, a.User, t.ID)
		if err != nil {
			return AssistantResult{}, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return AssistantResult{}, ErrGone
		}
		if err := markCited(ctx, tx, id, cited); err != nil {
			return AssistantResult{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE assistant_batch_items SET title=? WHERE conversation_id=?`, clean, id); err != nil {
			return AssistantResult{}, err
		}
	} else {
		out.State = "concluded"
		res, err := tx.ExecContext(ctx, `UPDATE assistant_starts SET concluded=1,`+withdrawn+` WHERE conversation_id=? AND token_id=? AND state='started' AND concluded=0`, id, t.ID)
		if err != nil {
			return AssistantResult{}, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return AssistantResult{}, ErrGone
		}
	}
	if err := recordManaged(ctx, tx, t, name, 1); err != nil {
		return AssistantResult{}, err
	}
	return out, tx.Commit()
}

func conversationLock(id int64) string { return "assistant-conversation:" + strconv.FormatInt(id, 10) }

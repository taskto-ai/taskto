package conversations

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"sync"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/memory"
	"taskto.ai/taskto/internal/waiting"
)

const ownActiveChat = reachWhere + ` AND c.owner_id = ?1 AND c.archived_at IS NULL`

type QuestionChats func(ctx context.Context, user int64) ([]int64, error)

type askingChat struct {
	id, agent, shown int64
	title, created   string
	computer         string
	routine          string
	waitUntil        *time.Time
}

func (c askingChat) kind() string {
	if c.routine != "" {
		return waiting.KindRoutinePermission
	}
	return waiting.KindPermission
}

func (c askingChat) name() (title, created string) {
	if c.routine != "" {
		return c.routine, ""
	}
	return c.title, c.created
}

func (c askingChat) unread() waiting.Unread {
	target := waiting.Chat(c.shown)
	title, created := c.name()
	return waiting.Unread{Kind: c.kind(), Title: title, CreatedAt: created, Computer: c.computer, Target: &target}
}

func (c askingChat) item() waiting.Item {
	title, created := c.name()
	return waiting.Item{ID: waiting.ItemID(c.kind(), c.shown), Kind: c.kind(), Title: title, CreatedAt: created, Target: waiting.Chat(c.shown)}
}

func (s *Service) WaitingSources(asking QuestionChats) []waiting.Source {
	return []waiting.Source{
		{Kind: waiting.KindPermission, Read: func(ctx context.Context, workspace, user int64) (waiting.List, error) {
			return s.waitingPermissions(ctx, workspace, user, asking)
		}},
		{Kind: waiting.KindBrowser, Read: s.waitingBrowsers},
		{Kind: waiting.KindChildQuestion, Read: s.waitingChildQuestions},
		{Kind: waiting.KindSuggestion, Read: s.waitingSuggestions},
		memory.New(s.db).WaitingSource(),
	}
}

func (s *Service) askingChats(ctx context.Context, workspace, user int64, ids []int64) ([]askingChat, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.agent_id, coalesce(shown.id, c.id), coalesce(shown.title, c.title), coalesce(shown.created_at, c.created_at),
			CASE WHEN run.id IS NULL THEN '' ELSE job.title END, coalesce(run.wait_until, ''),
			coalesce((SELECT n.name FROM node_turns t JOIN nodes n ON n.id = t.node_id AND n.user_id = t.user_id
				WHERE t.conversation_id = c.id AND t.user_id = ?1 AND t.ended_at IS NULL ORDER BY t.started_at DESC LIMIT 1), '')
		`+reachFrom+`
		LEFT JOIN (SELECT c.id AS child, p.id AS id, p.title AS title, p.created_at AS created_at `+managedChild+` AND `+codingRoundRuns+` AND b.owner_id = ?1) shown ON shown.child = c.id
		LEFT JOIN routines job ON job.id = c.origin_routine_id AND job.owner_id = ?1 AND job.workspace_id = ?2
		LEFT JOIN routine_runs run ON run.routine_id = job.id AND run.conversation_id = c.id AND run.state = 'running'
		WHERE `+ownActiveChat+` AND c.id IN (SELECT value FROM json_each(?3)) ORDER BY c.id`, user, workspace, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []askingChat
	for rows.Next() {
		var c askingChat
		var until string
		if err := rows.Scan(&c.id, &c.agent, &c.shown, &c.title, &c.created, &c.routine, &until, &c.computer); err != nil {
			return nil, err
		}
		if until != "" {
			at, err := time.Parse(time.RFC3339, until)
			if err != nil {
				return nil, err
			}
			c.waitUntil = &at
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

type questionsOf struct {
	asked []cliworker.PermissionRequest
	whole bool
}

func (s *Service) questionsIn(ctx context.Context, user int64, chats []askingChat) map[int64]questionsOf {
	out := make(map[int64]questionsOf, len(chats))
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, listLiveWorkers)
	for _, c := range chats {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			asked, whole, err := s.questions.QuestionsRead(ctx, user, c.id)
			mu.Lock()
			defer mu.Unlock()
			out[c.id] = questionsOf{asked: asked, whole: whole && err == nil}
		})
	}
	wg.Wait()
	return out
}

func earlier(a, b *time.Time) *time.Time {
	if a == nil || b != nil && b.Before(*a) {
		return b
	}
	return a
}

func (s *Service) waitingPermissions(ctx context.Context, workspace, user int64, asking QuestionChats) (waiting.List, error) {
	if s.questions == nil || asking == nil {
		return waiting.List{}, nil
	}
	ids, err := asking(ctx, user)
	if err != nil {
		return waiting.List{}, err
	}
	askCtx, cancel := context.WithTimeout(ctx, s.listWait)
	defer cancel()
	var out waiting.List
	running, err := s.questions.RunningChats(askCtx, user)
	workerAway := err != nil
	if workerAway {
		slog.WarnContext(ctx, "waiting: the worker's turns could not be read", "err", err)
		out.Unread = append(out.Unread, waiting.Unread{Kind: waiting.KindPermission})
	}
	if ids = append(ids, running...); len(ids) == 0 {
		return out, nil
	}
	before, err := s.askingChats(ctx, workspace, user, ids)
	if err != nil {
		return waiting.List{}, err
	}
	read := s.questionsIn(askCtx, user, before)
	chats, err := s.askingChats(ctx, workspace, user, ids)
	if err != nil {
		return waiting.List{}, err
	}
	at := map[int64]int{}
	now := s.now()
	for _, c := range chats {
		found, ok := read[c.id]
		if !ok || !slices.ContainsFunc(before, func(b askingChat) bool { return b.id == c.id && b.agent == c.agent }) {
			continue
		}
		if !found.whole {
			if workerAway {
				c.computer = ""
			}
			out.Unread = append(out.Unread, c.unread())
		}
		for _, q := range found.asked {
			if q.ID == "" || q.ExpiresAt != nil && !q.ExpiresAt.After(now) {
				continue
			}
			i, known := at[c.shown]
			if !known {
				i = len(out.Items)
				at[c.shown] = i
				out.Items = append(out.Items, c.item())
			}
			since := plausibleAskedAt(q.AskedAt, now)
			item := &out.Items[i]
			item.Count++
			item.Since, item.Until = earlier(item.Since, &since), earlier(earlier(item.Until, q.ExpiresAt), c.waitUntil)
		}
	}
	return out, nil
}

type browserWait struct {
	chat, agent, run, since int64
	title, created          string
	wroteSince              bool
}

func (s *Service) browserWaits(ctx context.Context, workspace, user int64) ([]browserWait, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.agent_id, c.title, c.created_at, b.run_id, b.waiting_since,
			EXISTS (SELECT 1 FROM conversation_run_state r WHERE r.conversation_id = c.id AND r.watched = 1 AND r.marked_at >= b.waiting_since)
		`+reachFrom+` JOIN conversation_browser_waits b ON b.conversation_id = c.id
		WHERE `+ownActiveChat+` ORDER BY c.id, b.run_id`, user, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []browserWait
	for rows.Next() {
		var b browserWait
		if err := rows.Scan(&b.chat, &b.agent, &b.title, &b.created, &b.run, &b.since, &b.wroteSince); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Service) waitingBrowsers(ctx context.Context, workspace, user int64) (waiting.List, error) {
	waits, err := s.browserWaits(ctx, workspace, user)
	if err != nil || len(waits) == 0 {
		return waiting.List{}, err
	}
	type place struct{ chat, run int64 }
	over, unknown := map[place]bool{}, map[place]bool{}
	askCtx, cancel := context.WithTimeout(ctx, s.listWait)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, listLiveWorkers)
	for _, b := range waits {
		if !b.wroteSince {
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			stands, err := s.unanswered(askCtx, user, b.chat, b.agent, b.run)
			mu.Lock()
			defer mu.Unlock()
			over[place{b.chat, b.run}], unknown[place{b.chat, b.run}] = err == nil && !stands, err != nil
		})
	}
	wg.Wait()
	if len(over) > 0 {
		if waits, err = s.browserWaits(ctx, workspace, user); err != nil {
			return waiting.List{}, err
		}
	}
	var out waiting.List
	listed := map[int64]bool{}
	for _, b := range waits {
		p, target := place{b.chat, b.run}, waiting.Chat(b.chat)
		switch {
		case over[p] || listed[b.chat]:
			continue
		case unknown[p]:
			out.Unread = append(out.Unread, waiting.Unread{Kind: waiting.KindBrowser, Title: b.title, CreatedAt: b.created, Target: &target})
		default:
			out.Items = append(out.Items, waiting.Item{ID: waiting.ItemID(waiting.KindBrowser, b.chat), Kind: waiting.KindBrowser,
				Title: b.title, CreatedAt: b.created, Count: 1, Since: waiting.Milliseconds(b.since), Target: target})
		}
		listed[b.chat] = true
	}
	return out, nil
}

func (s *Service) countedInChats(ctx context.Context, kind, query string, user, workspace int64) (waiting.List, error) {
	rows, err := s.db.QueryContext(ctx, query, user, workspace)
	if err != nil {
		return waiting.List{}, err
	}
	defer rows.Close()
	var out waiting.List
	for rows.Next() {
		var id, since int64
		item := waiting.Item{Kind: kind}
		if err := rows.Scan(&id, &item.Title, &item.CreatedAt, &item.Count, &since); err != nil {
			return waiting.List{}, err
		}
		item.ID, item.Target, item.Since = waiting.ItemID(kind, id), waiting.Chat(id), waiting.Milliseconds(since)
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}

const knownSince = `CASE WHEN count(w.since) = count(*) THEN min(w.since) ELSE 0 END`

func (s *Service) waitingChildQuestions(ctx context.Context, workspace, user int64) (waiting.List, error) {
	return s.countedInChats(ctx, waiting.KindChildQuestion, `SELECT c.id, c.title, c.created_at, count(*), `+knownSince+`
		`+reachFrom+` JOIN (SELECT b.parent_id AS chat, b.asked_at AS since `+ownersChildQuestion+` AND b.owner_id = ?1 AND b.workspace_id = ?2) w ON w.chat = c.id
		WHERE `+ownActiveChat+` GROUP BY c.id ORDER BY c.id`, user, workspace)
}

func (s *Service) waitingSuggestions(ctx context.Context, workspace, user int64) (waiting.List, error) {
	return s.countedInChats(ctx, waiting.KindSuggestion, `SELECT c.id, c.title, c.created_at, count(*), `+knownSince+`
		`+reachFrom+` JOIN (SELECT g.conversation_id AS chat, g.created_at AS since FROM conversation_suggestions g
			JOIN conversation_members v ON v.conversation_id = g.conversation_id AND v.user_id = g.author_id AND v.role = 'viewer'
			JOIN memberships a ON a.user_id = g.author_id AND a.workspace_id = ?2
			JOIN users u ON u.id = g.author_id AND u.disabled_at IS NULL) w ON w.chat = c.id
		WHERE `+ownActiveChat+` GROUP BY c.id ORDER BY c.id`, user, workspace)
}

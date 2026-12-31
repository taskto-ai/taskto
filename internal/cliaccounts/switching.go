package cliaccounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

var ErrModelChanged = errors.New("the conversation's model changed")

type ModelWriter struct {
	Revision func(ctx context.Context, agentConversation int64) (int64, error)
	Set      func(ctx context.Context, agentConversation int64, provider, modelID string, expect int64) (int64, error)
	Read     func(ctx context.Context, agentConversation int64) (provider, modelID string, err error)
}

func (s *Service) SetModelWriter(w ModelWriter) { s.models = w }

const maxSwitches = 8

const limitedFor = time.Hour

func limitedUntil(cli cliworker.CLI, model string, limits []cliworker.Limit, limitsAt *string, now time.Time) (bool, time.Time) {
	limited, until := false, time.Time{}
	for _, l := range limits {
		if !l.ReachedFor(cli, model) {
			continue
		}
		switch {
		case l.ResetsAt != nil && l.ResetsAt.After(now):
			limited = true
			if l.ResetsAt.After(until) {
				until = *l.ResetsAt
			}
		case l.ResetsAt == nil && recentLimit(l, limitsAt, now):
			limited = true
		}
	}
	return limited, until
}

func recentLimit(l cliworker.Limit, at *string, now time.Time) bool {
	stamp := l.ObservedAt
	if stamp == "" && at != nil {
		stamp = *at
	}
	read, err := time.Parse(time.RFC3339Nano, stamp)
	return err == nil && !read.After(now) && now.Sub(read) < limitedFor
}

func parseLimits(raw sql.NullString) []cliworker.Limit {
	var out []cliworker.Limit
	if raw.Valid {
		if json.Unmarshal([]byte(raw.String), &out) != nil {
			return nil
		}
	}
	return out
}

func nullString(n sql.NullString) *string {
	if !n.Valid {
		return nil
	}
	return &n.String
}

func (c choice) modelFor(cli cliworker.CLI, model string) string {
	if c.shared != nil && c.shared.Model != "" {
		return c.shared.Model
	}
	if c.cli() == cli && model != "default" {
		return model
	}
	return ""
}

func (c choice) limitedFor(cli cliworker.CLI, model string, now time.Time) (bool, time.Time) {
	return c.limited(c.modelFor(cli, model), now)
}

func (c choice) limited(model string, now time.Time) (bool, time.Time) {
	if c.shared != nil {
		return limitedUntil(c.cli(), model, c.shared.Limits, c.shared.LimitsAt, now)
	}
	return limitedUntil(c.cli(), model, parseLimits(c.row.limits), nullString(c.row.limitsAt), now)
}

func (c choice) key() string {
	if c.shared != nil {
		return "s" + strconv.FormatInt(c.shared.ID, 10)
	}
	return "a" + strconv.FormatInt(c.row.id, 10)
}

func (c choice) cli() cliworker.CLI {
	if c.shared != nil {
		return c.shared.CLI
	}
	return c.row.ref.cli
}

func (c choice) title() string {
	if c.shared != nil {
		return c.shared.Name + " (" + c.shared.Label + ", this workspace's)"
	}
	return accountTitle(c.row)
}

func accountTitle(r row) string {
	switch {
	case r.label != "":
		return r.ref.cli.Name() + " (" + r.label + ")"
	case r.ref.number() > 1:
		return r.ref.cli.Name() + " (account " + strconv.Itoa(r.ref.number()) + ")"
	}
	return r.ref.cli.Name()
}

func (s *Service) switchingOn(ctx context.Context, user int64) (bool, error) {
	var on bool
	err := s.db.QueryRowContext(ctx, `SELECT coalesce((SELECT enabled FROM cli_switching WHERE user_id = ?), 0)`, user).Scan(&on)
	return on, err
}

type queueEntry struct {
	account, shared int64
	provider, model string
}

func (e queueEntry) isModel() bool { return e.provider != "" }

func (s *Service) queue(ctx context.Context, user int64) ([]queueEntry, error) {
	return queueIn(ctx, s.db, user)
}

func queueIn(ctx context.Context, q audit.Querier, user int64) ([]queueEntry, error) {
	rows, err := q.QueryContext(ctx, `SELECT coalesce(account_id, 0), coalesce(shared_account_id, 0), coalesce(provider, ''), coalesce(model_id, '') FROM cli_switch_queue
		WHERE user_id = ? ORDER BY position`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []queueEntry
	for rows.Next() {
		var e queueEntry
		if err := rows.Scan(&e.account, &e.shared, &e.provider, &e.model); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Service) byQueue(ctx context.Context, user int64, own []row, shared []sharedRow) error {
	q, err := s.queue(ctx, user)
	if err != nil || len(q) == 0 {
		return err
	}
	ownAt, sharedAt := map[int64]int{}, map[int64]int{}
	for i, e := range q {
		switch {
		case e.account != 0:
			ownAt[e.account] = i + 1
		case e.shared != 0:
			sharedAt[e.shared] = i + 1
		}
	}
	at := func(m map[int64]int, id int64) int {
		if p := m[id]; p > 0 {
			return p
		}
		return len(q) + 1
	}
	sort.SliceStable(own, func(i, j int) bool { return at(ownAt, own[i].id) < at(ownAt, own[j].id) })
	sort.SliceStable(shared, func(i, j int) bool { return at(sharedAt, shared[i].ID) < at(sharedAt, shared[j].ID) })
	return nil
}

func (s *Service) candidates(ctx context.Context, p conversations.Principal) ([]choice, error) {
	q, err := s.queue(ctx, p.User)
	if err != nil || len(q) == 0 {
		return nil, err
	}
	mode, err := s.modeOf(ctx, p.Workspace, p.User)
	if err != nil {
		return nil, err
	}
	unusable, _, err := s.sharedUnusable(ctx)
	if err != nil {
		return nil, err
	}
	var out []choice
	onServer := s.availability(ctx)
	for _, e := range q {
		switch {
		case e.account != 0 && mode.usesOwn():
			r, err := scanRow(s.db.QueryRowContext(ctx, `SELECT `+rowColumns+` FROM cli_accounts
				WHERE id = ? AND user_id = ? AND slot IS NOT NULL`, e.account, p.User))
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if r.state == Connected && r.ref.cli != cliworker.OpenCode && s.candidateOn(ctx, p, r, onServer) && s.consents(ctx, p, r.ref.cli) {
				out = append(out, choice{row: r})
			}
		case e.shared != 0 && mode.usesShared() && unusable == "":
			a, ok, err := s.sharedAccount(ctx, p.Workspace, e.shared)
			if err != nil {
				return nil, err
			}
			if !ok || !onServer.has(a.CLI) {
				continue
			}
			r, err := s.usageRow(ctx, p.User, a)
			if err != nil {
				return nil, err
			}
			out = append(out, choice{row: r, shared: &a})
		}
	}
	return out, nil
}

type startPlan struct {
	first      decision
	candidates []choice
	last       pin
	now        time.Time
	down       bool
	permit     func(c choice, cli cliworker.CLI, model string) bool
}

func (plan startPlan) permits(c choice, cli cliworker.CLI, model string) bool {
	return plan.permit == nil || plan.permit(c, cli, model)
}

func (plan startPlan) forModel(model string) decision {
	if len(plan.candidates) == 0 {
		return plan.first
	}
	c := plan.first.c
	cli := c.cli()
	for _, k := range plan.candidates {
		if plan.last.account != 0 && k.row.id == plan.last.account && k.cli() == cli && k.key() != c.key() && plan.permits(k, cli, model) {
			if limited, _ := k.limitedFor(cli, model, plan.now); !limited {
				return decision{c: k}
			}
		}
	}
	limited, until := c.limitedFor(cli, model, plan.now)
	if !limited && !plan.down {
		return plan.first
	}
	pickFrom := func(sameCLI bool) (choice, bool) {
		for _, k := range plan.candidates {
			if k.key() == c.key() || (sameCLI && k.cli() != cli) || !plan.permits(k, cli, model) {
				continue
			}
			if l, _ := k.limitedFor(cli, model, plan.now); !l {
				return k, true
			}
		}
		return choice{}, false
	}
	next, ok := pickFrom(true)
	if !ok {
		next, ok = pickFrom(false)
	}
	if !ok {
		return plan.first
	}
	why := fmt.Sprintf("%s is at its usage limit%s", c.title(), untilText(until))
	if !limited {
		why = c.title() + " is offline"
	}
	return decision{c: next, notice: fmt.Sprintf("%s: this turn runs on %s", why, next.title())}
}

func (s *Service) consents(ctx context.Context, p conversations.Principal, cli cliworker.CLI) bool {
	if !cli.NeedsContainer() {
		return true
	}
	perms, err := s.conversationPermissions(ctx, p.Conversation)
	return err == nil && perms == cliworker.AllowAll
}

func (s *Service) candidateOn(ctx context.Context, p conversations.Principal, r row, onServer *availability) bool {
	if r.node == 0 {
		return s.Usable(ctx) == nil && onServer.has(r.ref.cli)
	}
	return s.nodeOnline(r.node) && s.placeable(ctx, p.User, p.Workspace, r.node) && s.computerHas(ctx, p.User, r.node, r.ref.cli)
}

func (s *Service) nextChoice(ctx context.Context, p conversations.Principal, req turnRequest, tried map[string]bool) (choice, bool, error) {
	cands, err := s.candidates(ctx, p)
	if err != nil {
		return choice{}, false, err
	}
	now := time.Now()
	for _, k := range cands {
		if tried[k.key()] || !s.permits(ctx, p.User, p.Workspace, k, req.CLI, req.Model) {
			continue
		}
		if l, _ := k.limitedFor(req.CLI, req.Model, now); !l {
			return k, true, nil
		}
	}
	return choice{}, false, nil
}

func untilText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return " until " + t.UTC().Format("2006-01-02 15:04 UTC")
}

type QueueAccount struct {
	Limits        []cliworker.Limit `json:"limits,omitempty"`
	Connected     bool              `json:"connected,omitempty"`
	Kind          string            `json:"kind"`
	ID            string            `json:"id"`
	CLI           cliworker.CLI     `json:"cli"`
	Title         string            `json:"title"`
	Label         string            `json:"label,omitempty"`
	Number        int               `json:"number,omitempty"`
	Workspace     int64             `json:"workspace,omitempty"`
	WorkspaceName string            `json:"workspace_name,omitempty"`
	ModelID       string            `json:"model_id,omitempty"`
	Limited       bool              `json:"limited"`
	LimitedUntil  string            `json:"limited_until,omitempty"`
}

type SwitchingState struct {
	WaitForLimit bool           `json:"wait_for_limit"`
	Enabled      bool           `json:"enabled"`
	Queue        []QueueAccount `json:"queue" apitypes:"nonnull"`
	Available    []QueueAccount `json:"available" apitypes:"nonnull"`
}

func (s *Service) SwitchingRoutes(mux *http.ServeMux, a interface {
	RequireUser(http.Handler) http.Handler
},
) {
	mux.Handle("GET /api/me/cli-switching", a.RequireUser(http.HandlerFunc(s.handleSwitching)))
	mux.Handle("PUT /api/me/cli-switching", a.RequireUser(http.HandlerFunc(s.handleSetSwitching)))
}

type queueable struct {
	list   []QueueAccount
	own    map[string]int64
	byRow  map[int64]QueueAccount
	shared map[int64]QueueAccount
}

func (s *Service) available(ctx context.Context, user int64) (queueable, error) {
	now := time.Now()
	out := queueable{list: []QueueAccount{}, own: map[string]int64{}, byRow: map[int64]QueueAccount{}, shared: map[int64]QueueAccount{}}
	own, err := s.own(ctx, user, "")
	if err != nil {
		return out, err
	}
	for _, r := range own {
		q := QueueAccount{Kind: "own", ID: r.ref.handle(), CLI: r.ref.cli, Title: accountTitle(r), Label: r.label, Number: r.ref.number()}
		if r.state == Connected {
			q.Connected = true
			limits := parseLimits(r.limits)
			q.Limited, q.LimitedUntil = limitFields(limitedUntil(r.ref.cli, "", limits, nullString(r.limitsAt), now))
			for _, l := range limits {
				if l.ResetsAt != nil && !l.ResetsAt.After(now) || l.ResetsAt == nil && !recentLimit(l, nullString(r.limitsAt), now) {
					continue
				}
				if l.ObservedAt == "" {
					l.ObservedAt = r.limitsAt.String
				}
				l.Detail = ""
				q.Limits = append(q.Limits, l)
			}
		}
		out.list = append(out.list, q)
		out.own[q.ID], out.byRow[r.id] = r.id, q
	}
	rows, err := s.db.QueryContext(ctx, `SELECT a.id, a.workspace_id, a.cli, a.label, a.model, a.limits, a.limits_at, w.name
		FROM cli_shared_accounts a
		JOIN memberships m ON m.workspace_id = a.workspace_id AND m.user_id = ?
		JOIN workspaces w ON w.id = a.workspace_id ORDER BY a.cli, w.name, a.id`, user)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, ws int64
		var cli, label, model, wsName string
		var limits, limitsAt sql.NullString
		if err := rows.Scan(&id, &ws, &cli, &label, &model, &limits, &limitsAt, &wsName); err != nil {
			return out, err
		}
		c := cliworker.CLI(cli)
		q := QueueAccount{
			Kind: "shared", ID: strconv.FormatInt(id, 10), CLI: c, Workspace: ws, WorkspaceName: wsName,
			Title: c.Name() + " (" + label + ", " + wsName + ")", Label: label,
		}
		q.Limited, q.LimitedUntil = limitFields(limitedUntil(c, model, parseLimits(limits), nullString(limitsAt), now))
		out.list = append(out.list, q)
		out.shared[id] = q
	}
	return out, rows.Err()
}

func limitFields(limited bool, until time.Time) (bool, string) {
	if !limited || until.IsZero() {
		return limited, ""
	}
	return true, until.UTC().Format(time.RFC3339)
}

func (s *Service) handleSwitching(w http.ResponseWriter, r *http.Request) {
	out, err := s.state(r.Context(), caller(r))
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) state(ctx context.Context, user int64) (SwitchingState, error) {
	on, err := s.switchingOn(ctx, user)
	if err != nil {
		return SwitchingState{}, err
	}
	avail, err := s.available(ctx, user)
	if err != nil {
		return SwitchingState{}, err
	}
	q, err := s.queue(ctx, user)
	if err != nil {
		return SwitchingState{}, err
	}
	wait, err := conversations.WaitEnabled(ctx, s.db, user)
	if err != nil {
		return SwitchingState{}, err
	}
	out := SwitchingState{WaitForLimit: wait, Enabled: on, Queue: []QueueAccount{}, Available: avail.list}
	for _, e := range q {
		if e.isModel() {
			ok, err := s.modelQueueable(ctx, user, e.provider, e.model)
			if err != nil {
				return SwitchingState{}, err
			}
			if ok {
				out.Queue = append(out.Queue, QueueAccount{Kind: "model", ID: e.provider, ModelID: e.model, Title: e.model})
			}
		} else if a, ok := avail.byRow[e.account]; ok && e.account != 0 {
			out.Queue = append(out.Queue, a)
		} else if a, ok := avail.shared[e.shared]; ok && e.shared != 0 {
			out.Queue = append(out.Queue, a)
		}
	}
	return out, nil
}

const maxQueue = 32

func (s *Service) handleSetSwitching(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WaitForLimit *bool `json:"wait_for_limit"`
		Enabled      *bool `json:"enabled"`
		Queue        *[]struct {
			Account  string `json:"account"`
			Shared   int64  `json:"shared"`
			Provider string `json:"provider"`
			ModelID  string `json:"model_id"`
		} `json:"queue"`
	}
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	ctx, user := r.Context(), caller(r)
	var entries []queueEntry
	if req.Queue != nil {
		if len(*req.Queue) > maxQueue {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeQueueTooLong, fmt.Sprintf("queue: at most %d accounts", maxQueue), apierr.Params{"max": maxQueue})
			return
		}
		avail, err := s.available(ctx, user)
		if err != nil {
			serverError(w, r, err)
			return
		}
		seen := map[queueEntry]bool{}
		for _, q := range *req.Queue {
			var e queueEntry
			switch {
			case q.Provider != "" || q.ModelID != "":
				if q.Account != "" || q.Shared != 0 || q.Provider == "" || q.ModelID == "" {
					apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `queue: a model is {"provider": "<id>", "model_id": "<id>"} and nothing else`)
					return
				}
				ok, err := s.modelQueueable(ctx, user, q.Provider, q.ModelID)
				if err != nil {
					serverError(w, r, err)
					return
				}
				if !ok {
					apierr.Write(w, http.StatusNotFound, apierr.CodeQueueAccountNotFound, "queue: a model that isn't one of yours, or of your workspaces")
					return
				}
				e.provider, e.model = q.Provider, q.ModelID
			case q.Account != "" && q.Shared == 0:
				e.account = avail.own[q.Account]
			case q.Account == "" && q.Shared > 0:
				if _, ok := avail.shared[q.Shared]; ok {
					e.shared = q.Shared
				}
			default:
				apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `queue: each entry is {"account": "<handle>"} or {"shared": <id>}`)
				return
			}
			if e == (queueEntry{}) {
				apierr.Write(w, http.StatusNotFound, apierr.CodeQueueAccountNotFound, "queue: an account that isn't one of yours, or of your workspaces")
				return
			}
			if seen[e] {
				apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "queue: an account appears twice")
				return
			}
			seen[e] = true
			entries = append(entries, e)
		}
	}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		before, err := switchingIn(ctx, tx, user)
		if err != nil {
			return err
		}
		if req.WaitForLimit != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO cli_switching(user_id,wait_for_limit) VALUES(?,?)
 ON CONFLICT(user_id) DO UPDATE SET wait_for_limit=excluded.wait_for_limit`, user, *req.WaitForLimit); err != nil {
				return err
			}
		}
		if req.Enabled != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO cli_switching (user_id, enabled) VALUES (?, ?)
				ON CONFLICT (user_id) DO UPDATE SET enabled = excluded.enabled`, user, *req.Enabled); err != nil {
				return err
			}
		}
		if req.Queue == nil {
			return noteSwitching(ctx, tx, user, before)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cli_switch_queue WHERE user_id = ?`, user); err != nil {
			return err
		}
		for i, e := range entries {
			var account, shared, provider, model any
			switch {
			case e.isModel():
				provider, model = e.provider, e.model
			case e.account != 0:
				account = e.account
			default:
				shared = e.shared
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO cli_switch_queue (user_id, position, account_id, shared_account_id, provider, model_id)
				VALUES (?, ?, ?, ?, ?, ?)`, user, i+1, account, shared, provider, model); err != nil {
				return err
			}
		}
		return noteSwitching(ctx, tx, user, before)
	})
	if err != nil {
		serverError(w, r, err)
		return
	}
	s.handleSwitching(w, r)
}

type switching struct {
	enabled, wait bool
	queue         []queueEntry
}

func switchingIn(ctx context.Context, tx *sql.Tx, user int64) (switching, error) {
	var now switching
	err := tx.QueryRowContext(ctx, `SELECT enabled, wait_for_limit FROM cli_switching WHERE user_id = ?`, user).Scan(&now.enabled, &now.wait)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return now, err
	}
	now.queue, err = queueIn(ctx, tx, user)
	return now, err
}

func noteSwitching(ctx context.Context, tx *sql.Tx, user int64, before switching) error {
	after, err := switchingIn(ctx, tx, user)
	if err != nil {
		return err
	}
	fields := audit.Changed(map[string]bool{
		"enabled": before.enabled != after.enabled, "wait_for_limit": before.wait != after.wait, "accounts": !slices.Equal(before.queue, after.queue),
	})
	if len(fields) == 0 {
		return nil
	}
	return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.CLIAccountOrderChanged,
		TargetType: audit.TargetUser, Target: user, Details: audit.Details{"fields": fields}})
}

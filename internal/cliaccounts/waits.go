package cliaccounts

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

func (s *Service) SetLimitWaits(c *conversations.Service) { s.waits = c }

func (c choice) waitKey() string {
	if c.shared != nil {
		return "shared:" + strconv.FormatInt(c.shared.ID, 10) + ":" + c.shared.CreatedAt + ":" + strconv.FormatInt(c.shared.waitLogin, 10)
	}
	key := c.row.selection()
	if key != "" && c.row.waitLogin != 0 {
		key += "@" + strconv.FormatInt(c.row.waitLogin, 10)
	}
	return key
}

func (s *Service) waitChoice(ctx context.Context, p conversations.Principal, cli cliworker.CLI, key string) (choice, bool, error) {
	if !strings.HasPrefix(key, "shared:") {
		selection, _, _ := strings.Cut(key, "@")
		r, ok, err := s.selectedRow(ctx, p, cli, selection)
		c := choice{row: r}
		return c, ok && c.waitKey() == key, err
	}
	mode, err := s.modeOf(ctx, p.Workspace, p.User)
	if err != nil || !mode.usesShared() {
		return choice{}, false, err
	}
	if reason, _, err := s.sharedUnusable(ctx); err != nil || reason != "" || !s.availability(ctx).has(cli) {
		return choice{}, false, err
	}
	accounts, err := s.sharedAccounts(ctx, p.Workspace, cli)
	for _, a := range accounts {
		c := choice{shared: &a}
		if c.waitKey() == key {
			r, err := s.usageRow(ctx, p.User, a)
			c.row = r
			return c, err == nil, err
		}
	}
	return choice{}, false, err
}

func (s *Service) waitQueue(ctx context.Context, p conversations.Principal) ([]choice, error) {
	on, err := s.switchingOn(ctx, p.User)
	if !on || err != nil {
		return nil, err
	}
	return s.candidates(ctx, p)
}

func (c choice) waitReset(cli cliworker.CLI, model string, now time.Time) (bool, time.Time) {
	if c.cli() != cli {
		model = ""
	}
	limits, stamp := parseLimits(c.row.limits), nullString(c.row.limitsAt)
	if c.shared != nil {
		limits, stamp = c.shared.Limits, c.shared.LimitsAt
		if c.shared.Model != "" {
			model = c.shared.Model
		}
	}
	var reset time.Time
	for _, l := range limits {
		if !l.ReachedFor(c.cli(), model) {
			continue
		}
		var at time.Time
		if l.ResetsAt != nil {
			at = *l.ResetsAt
		} else if recentLimit(l, stamp, now) {
			observed := l.ObservedAt
			if observed == "" && stamp != nil {
				observed = *stamp
			}
			read, _ := time.Parse(time.RFC3339Nano, observed)
			at = read.Add(limitedFor)
		}
		if at.After(now) && at.After(reset) {
			reset = at
		}
	}
	return !reset.IsZero(), reset
}

func (s *Service) PlanLimit(ctx context.Context, w *conversations.LimitWait, now time.Time) (conversations.LimitPlan, error) {
	var plan conversations.LimitPlan
	cli := cliworker.CLI(strings.TrimPrefix(w.Model.Provider, cliProviderPrefix))
	source, ok, err := s.waitChoice(ctx, w.Principal, cli, w.Source)
	if err != nil || !ok || w.Model.Account != "" && w.Model.Account != source.row.selection() {
		return plan, err
	}
	var choices []choice
	if w.Model.Account == "" {
		queue, err := s.waitQueue(ctx, w.Principal)
		if err != nil {
			return plan, err
		}
		if w.Queue == nil {
			w.Queue = []string{}
			for _, c := range queue {
				w.Queue = append(w.Queue, c.waitKey())
			}
		}
		queue = slices.DeleteFunc(queue, func(c choice) bool {
			return !s.permits(ctx, w.User, w.Workspace, c, cli, w.Model.ModelID)
		})
		for _, c := range queue {
			if slices.Contains(w.Queue, c.waitKey()) {
				choices = append(choices, c)
			}
		}
	}
	for _, c := range append(choices, source) {
		model := w.Model.ModelID
		if c.cli() != cli {
			model = "default"
		}
		if !(decision{c: c}).allows(c.cli(), model) {
			continue
		}
		limited, until := c.waitReset(cli, w.Model.ModelID, now)
		if limited {
			if plan.At.IsZero() || until.Before(plan.At) {
				plan.At = until
			}
			continue
		}
		plan = conversations.LimitPlan{Account: c.waitKey(), Model: w.Model}
		if plan.Account != w.Source {
			plan.Account = "queue:" + plan.Account
		}
		if c.cli() != cli {
			plan.Model = agentrt.ModelRef{Provider: cliProviderPrefix + string(c.cli()), ModelID: "default"}
		}
		return plan, nil
	}
	return plan, nil
}

func (s *Service) resumeInfo(ctx context.Context, p conversations.Principal, id string) (string, int, error) {
	var key string
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT wait_account,wait_count FROM continue_attempts WHERE id=? AND conversation_id=? AND wait_count>0 AND state IN ('pending','admitted')`, id, p.Conversation).Scan(&key, &count)
	return key, count, err
}

func (s *Service) resumeDecision(ctx context.Context, p conversations.Principal, req turnRequest) (decision, error) {
	refused := decision{refusal: "the account for this scheduled reply is no longer available"}
	key, _, err := s.resumeInfo(ctx, p, req.ResumeAttempt)
	if errors.Is(err, sql.ErrNoRows) || !req.Pinned {
		return refused, nil
	}
	if err != nil {
		return decision{}, err
	}
	if on, err := conversations.WaitEnabled(ctx, s.db, p.User); !on || err != nil {
		return refused, err
	}
	if queued, ok := strings.CutPrefix(key, "queue:"); ok {
		queue, err := s.waitQueue(ctx, p)
		if err != nil || !slices.ContainsFunc(queue, func(c choice) bool { return c.waitKey() == queued }) {
			return refused, err
		}
		key = queued
	}
	c, ok, err := s.waitChoice(ctx, p, req.CLI, key)
	if !ok || err != nil || req.Account != "" && req.Account != c.row.selection() {
		return refused, err
	}
	return decision{c: c}, nil
}

func (s *Service) waitsEnabled(ctx context.Context, user int64) bool {
	if s.waits == nil {
		return false
	}
	on, err := conversations.WaitEnabled(ctx, s.db, user)
	return err == nil && on
}

func (s *Service) waitAfterLimit(ctx context.Context, p conversations.Principal, req turnRequest, c choice, rev int64) {
	if s.waits == nil || c.waitKey() == "" {
		return
	}
	w := conversations.LimitWait{Principal: p, Turn: req.Turn, Revision: rev, Source: c.waitKey(), Model: agentrt.ModelRef{Provider: cliProviderPrefix + string(c.cli()), ModelID: req.Model, Account: req.Account}}
	if c.cli() != req.CLI {
		w.Model.ModelID = "default"
	}
	if req.ResumeAttempt != "" {
		_, count, err := s.resumeInfo(ctx, p, req.ResumeAttempt)
		if err != nil {
			return
		}
		w.Count = count
	}
	if err := s.waits.WaitForLimit(ctx, w); err != nil && !errors.Is(err, conversations.ErrInactive) {
		slog.WarnContext(ctx, "scheduling a limited reply", "conversation", p.Conversation, "err", err)
	}
}

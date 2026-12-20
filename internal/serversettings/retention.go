package serversettings

import (
	"context"
	"database/sql"
	"math"
	"time"

	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auditretention"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/retention"
	"taskto.ai/taskto/internal/spaceretention"
)

const (
	UnitAuditEvents = "audit_events"
	UnitAppRecords  = "app_records"
	UnitAccounts    = "accounts"
	UnitSessions    = "sessions"
	UnitTokens      = "access_tokens"

	forever = time.Duration(math.MaxInt64)
	day     = 24 * time.Hour
)

type retentionRule struct {
	name       string
	unit       string
	keep       func(config.Config) time.Duration
	count      func(ctx context.Context, q retention.Counter, cutoff, now time.Time) (int64, error)
	effective  func(ctx context.Context, q retention.Querier, keep time.Duration, now time.Time) (int64, error)
	transition bool
	spaces     bool
	workspaces bool
}

func keepOrForever(d time.Duration) time.Duration {
	if d <= 0 {
		return forever
	}
	return d
}

func keepOrOff(d time.Duration) time.Duration {
	if d == forever {
		return 0
	}
	return d
}

var retentionRules = []retentionRule{
	{name: "audit_retention", unit: UnitAuditEvents, transition: true, workspaces: true,
		keep: func(c config.Config) time.Duration { return keepOrForever(c.AuditRetention()) },
		effective: func(ctx context.Context, q retention.Querier, keep time.Duration, now time.Time) (int64, error) {
			windows, err := retention.WorkspaceWindows(ctx, q)
			if err != nil {
				return 0, err
			}
			return audit.CountExpired(ctx, q, retention.ResolveWorkspaces(retention.Decision{Keep: keep}, windows, now))
		}},
	{name: "app_deleted_retention", unit: UnitAppRecords, transition: true, spaces: true,
		keep: func(c config.Config) time.Duration { return keepOrForever(c.AppDeletedRetention()) },
		effective: func(ctx context.Context, q retention.Querier, keep time.Duration, now time.Time) (int64, error) {
			windows, err := retention.SpaceWindows(ctx, q)
			if err != nil {
				return 0, err
			}
			return apps.CountDeletedBefore(ctx, q, retention.Resolve(retention.Decision{Keep: keep}, windows, now))
		}},
	{name: "account_deletion_days", unit: UnitAccounts,
		keep: func(c config.Config) time.Duration {
			if c.AccountDeletionDays == 0 {
				return 14 * day
			}
			return time.Duration(c.AccountDeletionDays) * day
		},
		count: func(context.Context, retention.Counter, time.Time, time.Time) (int64, error) { return 0, nil }},
	{name: "session_lifetime", unit: UnitSessions,
		keep:  func(c config.Config) time.Duration { return c.SessionLifetime() },
		count: auth.CountSessionsBefore},
	{name: "session_idle_timeout", unit: UnitSessions,
		keep:  func(c config.Config) time.Duration { return keepOrForever(c.SessionIdleTimeout()) },
		count: auth.CountSessionsIdleSince},
	{name: "access_token_max_days", unit: UnitTokens,
		keep:  func(c config.Config) time.Duration { return keepOrForever(c.AccessTokenMaxAge()) },
		count: auth.CountAccessTokensBefore},
}

type Removal struct {
	Setting string `json:"setting"`
	Unit    string `json:"unit"`
	Count   int64  `json:"count"`
}

type cut struct {
	rule   retentionRule
	before string
	after  string
	keep   time.Duration
	count  int64
	asOf   time.Time
}

func (s *Service) cuts(ctx context.Context, q retention.Querier, p plan) ([]cut, error) {
	byName := map[string]Descriptor{}
	for _, d := range s.descs {
		byName[d.Name] = d
	}
	now := s.now()
	var out []cut
	for _, r := range retentionRules {
		d, ok := byName[r.name]
		if !ok || r.keep(p.after.cfg) >= r.keep(p.before.cfg) {
			continue
		}
		keep := r.keep(p.after.cfg)
		var n int64
		var err error
		if r.effective != nil {
			n, err = r.effective(ctx, q, keep, now)
		} else {
			n, err = r.count(ctx, q, now.Add(-keep), now)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, cut{rule: r, before: effective(d, p.before.cfg), after: effective(d, p.after.cfg), keep: keep, count: n, asOf: now})
	}
	return out, nil
}

func (s *Service) checkReceipts(actor int64, cuts []cut, receipts []Receipt) error {
	for _, c := range cuts {
		held := false
		for _, r := range receipts {
			if r.Setting == c.rule.name && r.Count >= c.count && s.ReceiptHolds(actor, c.rule.name, c.before, c.after, r) {
				held = true
			}
		}
		if !held {
			return &Error{Setting: c.rule.name, Kind: KindReceipt, Count: c.count}
		}
	}
	return nil
}

func (s *Service) recordTransitions(ctx context.Context, q retention.Querier, cuts []cut) error {
	for _, c := range cuts {
		if !c.rule.transition {
			continue
		}
		if err := retention.Record(ctx, q, c.rule.name, c.asOf); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) clearSpaceWindows(ctx context.Context, tx *sql.Tx, actor int64, cuts []cut) error {
	for _, c := range cuts {
		if c.rule.spaces {
			if _, err := spaceretention.ClearNotShorter(ctx, tx, actor, c.keep, c.asOf); err != nil {
				return err
			}
		}
		if c.rule.workspaces {
			if _, err := auditretention.ClearNotShorter(ctx, tx, actor, c.keep, c.asOf); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) Policy(setting string) retention.Policy {
	var rule retentionRule
	for _, r := range retentionRules {
		if r.name == setting {
			rule = r
		}
	}
	pinned := false
	for _, d := range s.descs {
		if d.Name == setting {
			pinned = s.pinnedBy(d) != ""
		}
	}
	return func(ctx context.Context, q retention.Querier) (retention.Decision, error) {
		rows, err := s.loadRows(ctx, q)
		if err != nil {
			return retention.Decision{}, err
		}
		keep := rule.keep(s.build(rows).cfg)
		if keep == forever || pinned {
			return retention.Decision{Setting: setting, Keep: keepOrOff(keep)}, nil
		}
		asOf, revision, err := retention.Pending(ctx, q, setting)
		return retention.Decision{Setting: setting, Keep: keep, AsOf: asOf, Revision: revision}, err
	}
}

func (s *Service) GraceReader() retention.GraceReader {
	return func(ctx context.Context, q retention.Querier) (time.Duration, error) {
		rows, err := s.loadRows(ctx, q)
		if err != nil {
			return 0, err
		}
		return retentionRules[2].keep(s.build(rows).cfg), nil
	}
}

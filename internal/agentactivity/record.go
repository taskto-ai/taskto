package agentactivity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sync"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/toolapproval"
)

const (
	retentionDays = 400
	dayFormat     = "2006-01-02"
	maxNameLength = 128
	finalFlush    = 5 * time.Second

	kindTool   = "tool"
	kindDenial = "denial"

	kindApprovalAsked       = "approval_asked"
	kindApprovalAllowed     = "approval_allowed"
	kindApprovalDenied      = "approval_denied"
	kindApprovalExpired     = "approval_expired"
	kindApprovalUnavailable = "approval_unavailable"
	kindApprovalBusy        = "approval_busy"

	kindFilePrefix = "file_"
)

var (
	fileUses    = []string{"list", "search", "read", "send"}
	fileSources = []string{"google_drive", "microsoft_files"}
)

var errInvalid = errors.New("agentactivity: invalid counter")

type counterKey struct {
	user, workspace int64
	day, kind, name string
}

type Service struct {
	db       *sql.DB
	now      func() time.Time
	mu       sync.Mutex
	coalesce bool
	pending  map[counterKey]int64
}

func New(db *sql.DB) *Service { return &Service{db: db, now: time.Now} }

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

func (s *Service) Coalescing() *Service {
	s.coalesce = true
	s.pending = map[counterKey]int64{}
	return s
}

func (s *Service) ToolCall(ctx context.Context, workspace, user int64, tool string) error {
	if len(tool) < 1 || len(tool) > maxNameLength {
		return errInvalid
	}
	return s.count(ctx, workspace, user, kindTool, tool)
}

func (s *Service) Denial(ctx context.Context, workspace, user int64, rule agentpolicy.Reason) error {
	if !slices.Contains(agentpolicy.Reasons(), rule) {
		return errInvalid
	}
	return s.count(ctx, workspace, user, kindDenial, string(rule))
}

func (s *Service) ApprovalAsked(ctx context.Context, workspace, user int64, class string) error {
	return s.approval(ctx, workspace, user, kindApprovalAsked, class)
}

func (s *Service) ApprovalAllowed(ctx context.Context, workspace, user int64, class string) error {
	return s.approval(ctx, workspace, user, kindApprovalAllowed, class)
}

func (s *Service) ApprovalDenied(ctx context.Context, workspace, user int64, class string) error {
	return s.approval(ctx, workspace, user, kindApprovalDenied, class)
}

func (s *Service) ApprovalExpired(ctx context.Context, workspace, user int64, class string) error {
	return s.approval(ctx, workspace, user, kindApprovalExpired, class)
}

func (s *Service) ApprovalUnavailable(ctx context.Context, workspace, user int64, class string) error {
	return s.approval(ctx, workspace, user, kindApprovalUnavailable, class)
}

func (s *Service) ApprovalBusy(ctx context.Context, workspace, user int64, class string) error {
	return s.approval(ctx, workspace, user, kindApprovalBusy, class)
}

func (s *Service) CloudFile(ctx context.Context, workspace, user int64, use, source string) error {
	if !slices.Contains(fileUses, use) || !slices.Contains(fileSources, source) {
		return errInvalid
	}
	return s.count(ctx, workspace, user, kindFilePrefix+use, source)
}

func (s *Service) approval(ctx context.Context, workspace, user int64, kind, class string) error {
	if !slices.Contains(toolapproval.Classes(), class) {
		return errInvalid
	}
	return s.count(ctx, workspace, user, kind, class)
}

func (s *Service) count(ctx context.Context, workspace, user int64, kind, name string) error {
	if workspace < 1 || user < 1 {
		return errInvalid
	}
	key := counterKey{user: user, workspace: workspace, day: s.now().UTC().Format(dayFormat), kind: kind, name: name}
	if s.coalesce {
		s.mu.Lock()
		s.pending[key] = saturatingAdd(s.pending[key], 1)
		s.mu.Unlock()
		return nil
	}
	return s.write(ctx, map[counterKey]int64{key: 1})
}

func saturatingAdd(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func (s *Service) write(ctx context.Context, batch map[counterKey]int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for key, n := range batch {
		if _, err := tx.ExecContext(ctx, `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (user_id, workspace_id, day, kind, name) DO UPDATE SET count = CASE WHEN count > 9223372036854775807 - excluded.count THEN 9223372036854775807 ELSE count + excluded.count END`,
			key.user, key.workspace, key.day, key.kind, key.name, n); err != nil {
			return fmt.Errorf("count agent activity: %w", err)
		}
	}
	return tx.Commit()
}

func (s *Service) Flush(ctx context.Context) error {
	s.mu.Lock()
	if len(s.pending) == 0 {
		s.mu.Unlock()
		return nil
	}
	batch := s.pending
	s.pending = map[counterKey]int64{}
	s.mu.Unlock()
	if err := s.write(ctx, batch); err != nil {
		s.mu.Lock()
		for key, n := range batch {
			s.pending[key] = saturatingAdd(s.pending[key], n)
		}
		s.mu.Unlock()
		return err
	}
	return nil
}

func (s *Service) FlushEvery(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), finalFlush)
			defer cancel()
			if err := s.Flush(last); err != nil {
				slog.Error("agent activity: the last counters were not saved", "err", err)
			}
			return
		case <-t.C:
			if err := s.Flush(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("agent activity: saving counters", "err", err)
			}
		}
	}
}

const pruneBatch = 1000

func (s *Service) Sweep(ctx context.Context) (int64, error) {
	cutoff := s.now().UTC().AddDate(0, 0, -retentionDays).Format(dayFormat)
	var total int64
	for {
		res, err := s.db.ExecContext(ctx, `DELETE FROM agent_activity_daily WHERE (user_id, workspace_id, day, kind, name) IN
			(SELECT user_id, workspace_id, day, kind, name FROM agent_activity_daily WHERE day < ? LIMIT ?)`, cutoff, pruneBatch)
		if err != nil {
			return total, fmt.Errorf("prune agent activity: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, err
		}
		total += n
		if n < pruneBatch {
			return total, nil
		}
	}
}

func (s *Service) Retain(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		switch n, err := s.Sweep(ctx); {
		case err != nil && ctx.Err() == nil:
			slog.Warn("agent activity: removing old counters", "err", err)
		case n > 0:
			slog.Info("agent activity: removed counters past their retention", "counters", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

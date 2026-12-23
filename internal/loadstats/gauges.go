package loadstats

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

const gaugeTimeout = 3 * time.Second

type Queue struct {
	Pending          int64 `json:"pending"`
	Running          int64 `json:"running"`
	Overdue          int64 `json:"overdue"`
	OldestDueSeconds int64 `json:"oldest_due_seconds"`
	Truncated        bool  `json:"truncated"`
}

type JobQueue struct {
	Kind             string `json:"kind"`
	Pending          int64  `json:"pending"`
	Running          int64  `json:"running"`
	Overdue          int64  `json:"overdue"`
	OldestDueSeconds int64  `json:"oldest_due_seconds"`
}

type Queues struct {
	Jobs                []JobQueue `json:"jobs" apitypes:"nonnull"`
	JobsTruncated       bool       `json:"jobs_truncated"`
	AppEffects          Queue      `json:"app_effects"`
	IntegrationEvents   Queue      `json:"integration_events"`
	IntegrationMessages Queue      `json:"integration_messages"`
}

type Turns struct {
	Running int64 `json:"running"`
	Queued  int64 `json:"queued"`
}

type AgentTurns struct {
	Running int64
	Max     int64
}

type CLITurns struct {
	Running           int64 `json:"running"`
	Waiting           int64 `json:"waiting"`
	MaxTurns          int64 `json:"max_turns"`
	MaxTurnsPerPerson int64 `json:"max_turns_per_person"`
	BusiestPerson     int64 `json:"busiest_person"`
}

type Streams struct {
	Open         int64 `json:"open"`
	Topics       int64 `json:"topics"`
	Refused      int64 `json:"refused"`
	MaxPerPerson int64 `json:"max_per_person"`
}

type ConversationStreams struct {
	Open          int64 `json:"open"`
	BusiestPerson int64 `json:"busiest_person"`
	MaxPerPerson  int64 `json:"max_per_person"`
}

type Browsers struct {
	Running int64 `json:"running"`
	Max     int64 `json:"max"`
}

type Backup struct {
	Health                string   `json:"health"`
	IntervalSeconds       *int64   `json:"interval_seconds"`
	RetryWindowSeconds    *int64   `json:"retry_window_seconds"`
	LastSuccessAgeSeconds *int64   `json:"last_success_age_seconds"`
	DueInSeconds          *int64   `json:"due_in_seconds"`
	LastDurationSeconds   *float64 `json:"last_duration_seconds"`
	LastBytes             *int64   `json:"last_bytes"`
	LastAddedBytes        *int64   `json:"last_added_bytes"`
	WorstCaseLossSeconds  *int64   `json:"worst_case_loss_seconds"`
}

type HostSample struct {
	At            time.Time `json:"at"`
	CPUPercent    *float64  `json:"cpu_percent"`
	MemUsedBytes  uint64    `json:"mem_used_bytes"`
	MemTotalBytes uint64    `json:"mem_total_bytes"`
	Load1         float64   `json:"load1"`
}

type Host struct {
	Samples []HostSample `json:"samples" apitypes:"nonnull"`
}

type Gauges struct {
	Queues              *Queues              `json:"queues"`
	Turns               *Turns               `json:"turns"`
	CLITurns            *CLITurns            `json:"cli_turns"`
	Streams             *Streams             `json:"streams"`
	ConversationStreams *ConversationStreams `json:"conversation_streams"`
	Browsers            *Browsers            `json:"browsers"`
	Backup              *Backup              `json:"backup"`
	Host                *Host                `json:"host"`
}

type Sources struct {
	Queues              func(ctx context.Context, now time.Time) (Queues, error)
	Turns               func(ctx context.Context, now time.Time) (Turns, error)
	AgentTurns          func(ctx context.Context, now time.Time) (AgentTurns, error)
	CLITurns            func(ctx context.Context, now time.Time) (CLITurns, error)
	Streams             func(ctx context.Context, now time.Time) (Streams, error)
	ConversationStreams func(ctx context.Context, now time.Time) (ConversationStreams, error)
	Browsers            func(ctx context.Context, now time.Time) (Browsers, error)
	Backup              func(ctx context.Context, now time.Time) (Backup, error)
	Host                func(ctx context.Context, now time.Time) (Host, error)
}

func (s *Stats) SetSources(src Sources) {
	s.mu.Lock()
	s.sources = src
	s.mu.Unlock()
}

func read[T any](ctx context.Context, name string, now time.Time, source func(context.Context, time.Time) (T, error)) *T {
	if source == nil {
		return nil
	}
	v, err := source(ctx, now)
	if err != nil {
		slog.Warn("loadstats: a gauge is unavailable", "gauge", name, "err", err)
		return nil
	}
	return &v
}

func (s *Stats) Gauges(ctx context.Context) Gauges {
	s.mu.RLock()
	src := s.sources
	s.mu.RUnlock()
	ctx, cancel := context.WithTimeout(ctx, gaugeTimeout)
	defer cancel()
	now := s.now()
	var cli *CLITurns
	var browsers *Browsers
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		cli = read(ctx, "cli_turns", now, src.CLITurns)
	}()
	go func() {
		defer workers.Done()
		browsers = read(ctx, "browsers", now, src.Browsers)
	}()
	g := Gauges{
		Queues:              read(ctx, "queues", now, src.Queues),
		Turns:               read(ctx, "turns", now, src.Turns),
		Streams:             read(ctx, "streams", now, src.Streams),
		ConversationStreams: read(ctx, "conversation_streams", now, src.ConversationStreams),
		Backup:              read(ctx, "backup", now, src.Backup),
		Host:                read(ctx, "host", now, src.Host),
	}
	workers.Wait()
	g.CLITurns, g.Browsers = cli, browsers
	return g
}

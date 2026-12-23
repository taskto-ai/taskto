package loadstats

import (
	"context"
	"time"
)

const freshSample = 45 * time.Second

type SummaryTurns struct {
	Running int64  `json:"running"`
	Max     *int64 `json:"max"`
}

type SummaryCLITurns struct {
	Running int64 `json:"running"`
	Waiting int64 `json:"waiting"`
	Max     int64 `json:"max"`
}

type SummaryBrowsers struct {
	Running int64 `json:"running"`
	Max     int64 `json:"max"`
}

type Summary struct {
	At            time.Time        `json:"at"`
	CPUPercent    *float64         `json:"cpu_percent"`
	MemoryPercent *float64         `json:"memory_percent"`
	Load1         *float64         `json:"load1"`
	Turns         *SummaryTurns    `json:"turns"`
	CLITurns      *SummaryCLITurns `json:"cli_turns"`
	Browsers      *SummaryBrowsers `json:"browsers"`
	JobsOverdue   *int64           `json:"jobs_overdue"`
	Backup        *string          `json:"backup"`
}

func (s *Stats) Summary(ctx context.Context) Summary {
	s.mu.RLock()
	turns := s.sources.AgentTurns
	s.mu.RUnlock()
	g := s.Gauges(ctx)
	out := Summary{At: s.now().UTC()}
	out.sampled(g.Host)
	if t := read(ctx, "agent_turns", s.now(), turns); t != nil {
		out.Turns = &SummaryTurns{Running: t.Running}
		if t.Max > 0 {
			out.Turns.Max = &t.Max
		}
	}
	if t := g.CLITurns; t != nil {
		out.CLITurns = &SummaryCLITurns{Running: t.Running, Waiting: t.Waiting, Max: t.MaxTurns}
	}
	if b := g.Browsers; b != nil {
		out.Browsers = &SummaryBrowsers{Running: b.Running, Max: b.Max}
	}
	if q := g.Queues; q != nil {
		var overdue int64
		for _, jobs := range q.Jobs {
			overdue += jobs.Overdue
		}
		out.JobsOverdue = &overdue
	}
	if b := g.Backup; b != nil {
		out.Backup = &b.Health
	}
	return out
}

func (o *Summary) sampled(h *Host) {
	if h == nil || len(h.Samples) == 0 {
		return
	}
	last := h.Samples[len(h.Samples)-1]
	if o.At.Sub(last.At) > freshSample {
		return
	}
	o.CPUPercent, o.Load1 = last.CPUPercent, &last.Load1
	if last.MemTotalBytes > 0 {
		used := 100 * float64(last.MemUsedBytes) / float64(last.MemTotalBytes)
		o.MemoryPercent = &used
	}
}

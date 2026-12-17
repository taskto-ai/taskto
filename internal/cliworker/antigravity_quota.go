package cliworker

import (
	"io"
	"slices"
	"time"
)

const agyWeeklyWindow = "gemini-weekly"

const (
	AntigravityReportMaxAge = 10 * time.Minute
	agyResetTolerance       = 2 * time.Minute
)

type agyGroup string

const (
	agyUnknown agyGroup = ""
	agyGlobal  agyGroup = "global"
	agyGemini  agyGroup = "gemini"
)

var agyGeminiModels = []string{
	"gemini-4-hydrogen-medium", "gemini-4-hydrogen-low", "gemini-4-hydrogen-high", "gemini-4-hydrogen-xhigh",
	"gemini-4-carbon-medium", "gemini-4-carbon-low", "gemini-4-carbon-high",
	"gemini-4-neon-medium", "gemini-4-neon-low", "gemini-4-neon-high", "gemini-4-neon-xhigh",
}

func AntigravityModelSlugs() []string { return slices.Clone(agyGeminiModels) }

func agyModelGroup(slug string) agyGroup {
	if slices.Contains(agyGeminiModels, slug) {
		return agyGemini
	}
	return agyUnknown
}

type agyBucket struct {
	Fraction *float64   `json:"remaining_fraction"`
	Amount   *int64     `json:"remaining_amount"`
	Reset    *time.Time `json:"reset_time"`
	Seconds  *int64     `json:"reset_in_seconds"`
	Disabled bool       `json:"disabled"`
}

type AntigravityMeter struct {
	Limit     Limit
	Remaining *int64
}

func (m AntigravityMeter) copy() AntigravityMeter {
	if m.Limit.ResetsAt != nil {
		reset := *m.Limit.ResetsAt
		m.Limit.ResetsAt = &reset
	}
	if m.Limit.UsedPercent != nil {
		pct := *m.Limit.UsedPercent
		m.Limit.UsedPercent = &pct
	}
	if m.Remaining != nil {
		n := *m.Remaining
		m.Remaining = &n
	}
	return m
}

type agyWindow struct {
	group agyGroup
	meter AntigravityMeter
}

type AntigravityReport struct {
	account  AntigravityAccount
	observed time.Time
	windows  []agyWindow
}

func (a AntigravityAccount) StatusQuota(quota io.Reader, observed time.Time) (AntigravityReport, error) {
	var buckets map[string]agyBucket
	if !a.owner.Valid() || observed.IsZero() || DecodeStrict(quota, NodeMaxSmallReply, &buckets) != nil ||
		len(buckets) == 0 || len(buckets) > maxLimitsPerEvent {
		return AntigravityReport{}, errAntigravity
	}
	report := AntigravityReport{account: a, observed: observed}
	for id, b := range buckets {
		if id != agyWeeklyWindow || b.Disabled || b.Reset == nil || !b.Reset.After(observed) ||
			b.Reset.After(observed.Add(60*24*time.Hour)) || b.Seconds != nil && *b.Seconds < 0 ||
			(b.Fraction == nil) == (b.Amount == nil) || b.Seconds != nil && !agyResetsAgree(observed, *b.Reset, *b.Seconds) {
			return AntigravityReport{}, errAntigravity
		}
		l := Limit{Window: id, ResetsAt: b.Reset, ObservedAt: observed.UTC().Format(time.RFC3339Nano)}
		if b.Fraction != nil {
			if *b.Fraction < 0 || *b.Fraction > 1 {
				return AntigravityReport{}, errAntigravity
			}
			pct := (1 - *b.Fraction) * 100
			if pct == 100 && *b.Fraction > 0 {
				return AntigravityReport{}, errAntigravity
			}
			l.UsedPercent = &pct
		} else if *b.Amount < 0 || *b.Amount > 1<<53-1 {
			return AntigravityReport{}, errAntigravity
		} else if *b.Amount == 0 {
			l.Status = "rejected"
		}
		report.windows = append(report.windows, agyWindow{group: agyGemini, meter: AntigravityMeter{Limit: l, Remaining: b.Amount}})
	}
	return report, nil
}

func agyResetsAgree(observed, reset time.Time, seconds int64) bool {
	if seconds > int64(60*24*time.Hour/time.Second) {
		return false
	}
	gap := reset.Sub(observed.Add(time.Duration(seconds) * time.Second))
	return gap >= -agyResetTolerance && gap <= agyResetTolerance
}

type AntigravityQuota struct {
	Meters       []AntigravityMeter
	LimitedUntil time.Time
	Unknown      bool
}

func (r AntigravityReport) ForModel(a AntigravityAccount, model string, now time.Time) AntigravityQuota {
	return r.selectGroup(a, agyModelGroup(model), false, now)
}

func (r AntigravityReport) Summary(a AntigravityAccount, now time.Time) AntigravityQuota {
	return r.selectGroup(a, agyUnknown, true, now)
}

func (r AntigravityReport) selectGroup(a AntigravityAccount, group agyGroup, summary bool, now time.Time) AntigravityQuota {
	if !a.owner.Valid() || r.account != a || r.observed.IsZero() || now.Before(r.observed) || len(r.windows) == 0 {
		return AntigravityQuota{Unknown: true}
	}
	var out AntigravityQuota
	matched := false
	for _, w := range r.windows {
		if !summary && group != agyUnknown && w.group != agyGlobal && w.group != agyUnknown && w.group != group {
			continue
		}
		l := w.meter.Limit
		if w.group == agyUnknown || l.ResetsAt == nil || !l.ResetsAt.After(now) {
			out.Unknown = true
			continue
		}
		if w.group == group {
			matched = true
		}
		if summary || w.group == agyGlobal || w.group == group {
			out.Meters = append(out.Meters, w.meter.copy())
		}
		if summary && w.group != agyGlobal {
			continue
		}
		if (l.Status == "rejected" || l.UsedPercent != nil && *l.UsedPercent >= 100) && l.ResetsAt.After(out.LimitedUntil) {
			out.LimitedUntil = *l.ResetsAt
		}
	}
	if !summary && !matched {
		out.Unknown = true
	}
	slices.SortFunc(out.Meters, func(a, b AntigravityMeter) int { return a.Limit.ResetsAt.Compare(*b.Limit.ResetsAt) })
	return out
}

package datasource

import (
	"context"
	"math"
	"strings"
	"time"
)

const AIUsage Kind = "ai_usage"

const (
	aiUsageDays       = 30
	limitWarnPercent  = 80
	fiveHourMinutes   = 300
	weekMinutes       = 10080
	dayLayout         = "2006-01-02"
	seriesInput       = "input"
	seriesOutput      = "output"
	windowFiveHour    = "five_hour"
	windowWeekPrefix  = "seven_day"
	statusRejected    = "rejected"
	rejectedAsPercent = 100.0
)

type AIUsageDay struct {
	Day    string
	Input  int64
	Output int64
}

type AIUsageLimit struct {
	Window        string
	WindowMinutes int
	UsedPercent   *float64
	ResetsAt      *time.Time
	Rejected      bool
}

type AIUsageData struct {
	Days   []AIUsageDay
	Limits []AIUsageLimit
}

type AIUsageFunc func(ctx context.Context, workspaceID, userID int64, from, to time.Time) (AIUsageData, error)

func (s Sources) WithAIUsage(f AIUsageFunc) Sources {
	s.AIUsage = f
	return s
}

var aiUsageSpec = Spec{
	Scope: ScopeViewer,
	Outputs: map[string]string{
		"tokens_by_day":      "series",
		"tokens_today":       "number",
		"tokens_30_days":     "number",
		"limit_5h_percent":   "number",
		"limit_week_percent": "number",
		"limit_resets_at":    "text",
	},
}

type seriesPoint struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

type seriesLine struct {
	Key    string     `json:"key"`
	Label  string     `json:"label"`
	Values []*float64 `json:"values"`
}

type seriesData struct {
	X      []seriesPoint `json:"x"`
	Series []seriesLine  `json:"series"`
}

func (s Sources) clock() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s Sources) aiUsage(ctx context.Context, v Viewer) (map[string]any, error) {
	if s.AIUsage == nil {
		return nil, ErrUnavailable
	}
	now := s.clock()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	from := today.AddDate(0, 0, -(aiUsageDays - 1))
	data, err := s.AIUsage(ctx, v.WorkspaceID, v.UserID, from, today)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	tokensByDay(out, data.Days, from, today)
	limitValues(out, data.Limits, now)
	return out, nil
}

func tokensByDay(out map[string]any, days []AIUsageDay, from, today time.Time) {
	input := map[string]int64{}
	output := map[string]int64{}
	for _, d := range days {
		input[d.Day] += d.Input
		output[d.Day] += d.Output
	}
	chart := seriesData{
		X: make([]seriesPoint, 0, aiUsageDays),
		Series: []seriesLine{
			{Key: seriesInput, Label: seriesInput, Values: make([]*float64, 0, aiUsageDays)},
			{Key: seriesOutput, Label: seriesOutput, Values: make([]*float64, 0, aiUsageDays)},
		},
	}
	var total, todays int64
	for day := from; !day.After(today); day = day.AddDate(0, 0, 1) {
		key := day.Format(dayLayout)
		in, outTokens := input[key], output[key]
		chart.X = append(chart.X, seriesPoint{Key: key, Label: key})
		chart.Series[0].Values = append(chart.Series[0].Values, floatPtr(in))
		chart.Series[1].Values = append(chart.Series[1].Values, floatPtr(outTokens))
		total += in + outTokens
		if day.Equal(today) {
			todays = in + outTokens
		}
	}
	out["tokens_by_day"] = chart
	out["tokens_today"] = todays
	out["tokens_30_days"] = total
}

func floatPtr(n int64) *float64 {
	f := float64(n)
	return &f
}

func limitValues(out map[string]any, limits []AIUsageLimit, now time.Time) {
	var fiveHour, week *float64
	var resets *time.Time
	for _, l := range limits {
		isFive, isWeek := classify(l)
		if !isFive && !isWeek {
			continue
		}
		if l.ResetsAt == nil || !l.ResetsAt.After(now) {
			continue
		}
		percent, ok := percentOf(l)
		if !ok {
			continue
		}
		if isFive && (fiveHour == nil || percent > *fiveHour) {
			fiveHour = &percent
		}
		if isWeek && (week == nil || percent > *week) {
			week = &percent
		}
		if percent >= limitWarnPercent && (resets == nil || l.ResetsAt.Before(*resets)) {
			at := *l.ResetsAt
			resets = &at
		}
	}
	if fiveHour != nil {
		out["limit_5h_percent"] = tenthPercent(*fiveHour)
	}
	if week != nil {
		out["limit_week_percent"] = tenthPercent(*week)
	}
	if resets != nil {
		out["limit_resets_at"] = resets.UTC().Format(time.RFC3339)
	}
}

func classify(l AIUsageLimit) (fiveHour, week bool) {
	switch {
	case l.Window == windowFiveHour, l.WindowMinutes == fiveHourMinutes:
		return true, false
	case strings.HasPrefix(l.Window, windowWeekPrefix), l.WindowMinutes == weekMinutes:
		return false, true
	}
	return false, false
}

func percentOf(l AIUsageLimit) (float64, bool) {
	switch {
	case l.UsedPercent != nil && !math.IsNaN(*l.UsedPercent) && *l.UsedPercent >= 0:
		return *l.UsedPercent, true
	case l.Rejected:
		return rejectedAsPercent, true
	}
	return 0, false
}

func tenthPercent(p float64) float64 { return math.Round(p*10) / 10 }

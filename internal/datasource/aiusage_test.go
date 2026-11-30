package datasource

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

var usageNow = time.Date(2026, 11, 29, 15, 30, 0, 0, time.UTC)

func pct(f float64) *float64 { return &f }

func at(d time.Duration) *time.Time {
	t := usageNow.Add(d)
	return &t
}

type usageAsk struct {
	workspace, user int64
	from, to        time.Time
}

func usageSource(data AIUsageData, asked *usageAsk) Sources {
	return Sources{
		Now: func() time.Time { return usageNow },
		AIUsage: func(_ context.Context, workspaceID, userID int64, from, to time.Time) (AIUsageData, error) {
			if asked != nil {
				*asked = usageAsk{workspaceID, userID, from, to}
			}
			return data, nil
		},
	}
}

func readUsage(t *testing.T, s Sources, outputs ...string) map[string]any {
	t.Helper()
	if len(outputs) == 0 {
		for name := range aiUsageSpec.Outputs {
			outputs = append(outputs, name)
		}
	}
	got, err := s.Read(context.Background(), Viewer{UserID: 9, WorkspaceID: 7, Session: true}, AIUsage, outputs)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestTokensByDayCoversThirtyUTCDaysAndFillsGapsWithZero(t *testing.T) {
	var asked usageAsk
	got := readUsage(t, usageSource(AIUsageData{Days: []AIUsageDay{
		{Day: "2026-11-29", Input: 100, Output: 20},
		{Day: "2026-11-29", Input: 5, Output: 1},
		{Day: "2026-11-01", Input: 7, Output: 3},
		{Day: "2026-10-31", Input: 1000, Output: 1000},
	}}, &asked), "tokens_by_day", "tokens_today", "tokens_30_days")
	if asked.workspace != 7 || asked.user != 9 || asked.from.Format("2006-01-02") != "2026-10-31" || asked.to.Format("2006-01-02") != "2026-11-29" {
		t.Fatalf("asked %+v", asked)
	}
	chart := got["tokens_by_day"].(seriesData)
	if len(chart.X) != 30 || chart.X[0].Key != "2026-10-31" || chart.X[29].Key != "2026-11-29" {
		t.Fatalf("x = %v", chart.X)
	}
	if len(chart.Series) != 2 || chart.Series[0].Key != "input" || chart.Series[0].Label != "input" || chart.Series[1].Key != "output" || chart.Series[1].Label != "output" {
		t.Fatalf("series = %+v", chart.Series)
	}
	for i, line := range chart.Series {
		if len(line.Values) != 30 {
			t.Fatalf("series %d has %d values", i, len(line.Values))
		}
	}
	in, out := chart.Series[0].Values, chart.Series[1].Values
	if *in[29] != 105 || *out[29] != 21 || *in[1] != 7 || *out[1] != 3 || *in[0] != 1000 {
		t.Errorf("values: input %v output %v", *in[29], *out[29])
	}
	if *in[15] != 0 || *out[15] != 0 {
		t.Errorf("a day with no turns is %v and %v, not zero", *in[15], *out[15])
	}
	if got["tokens_today"] != int64(126) {
		t.Errorf("tokens_today = %v", got["tokens_today"])
	}
	if got["tokens_30_days"] != int64(126+10+2000) {
		t.Errorf("tokens_30_days = %v", got["tokens_30_days"])
	}
}

func TestAnEmptyHistoryIsThirtyZeroDays(t *testing.T) {
	got := readUsage(t, usageSource(AIUsageData{}, nil))
	chart := got["tokens_by_day"].(seriesData)
	if len(chart.X) != 30 || got["tokens_today"] != int64(0) || got["tokens_30_days"] != int64(0) {
		t.Fatalf("got %+v", got)
	}
	raw, err := json.Marshal(chart)
	if err != nil || strings.Contains(string(raw), "null") {
		t.Fatalf("chart json %s (%v)", raw, err)
	}
	for _, name := range []string{"limit_5h_percent", "limit_week_percent", "limit_resets_at"} {
		if _, present := got[name]; present {
			t.Errorf("%s present without limits", name)
		}
	}
}

func TestTheHighestPercentOfEachWindowWinsAcrossAccounts(t *testing.T) {
	got := readUsage(t, usageSource(AIUsageData{Limits: []AIUsageLimit{
		{Window: "five_hour", UsedPercent: pct(42), ResetsAt: at(time.Hour)},
		{Window: "primary", WindowMinutes: 300, UsedPercent: pct(61.26), ResetsAt: at(2 * time.Hour)},
		{Window: "seven_day", UsedPercent: pct(10), ResetsAt: at(24 * time.Hour)},
		{Window: "seven_day_opus", UsedPercent: pct(33.34), ResetsAt: at(24 * time.Hour)},
		{Window: "secondary", WindowMinutes: 10080, UsedPercent: pct(5), ResetsAt: at(24 * time.Hour)},
		{Window: "plan", UsedPercent: pct(99), ResetsAt: at(time.Hour)},
	}}, nil), "limit_5h_percent", "limit_week_percent", "limit_resets_at")
	if got["limit_5h_percent"] != 61.3 || got["limit_week_percent"] != 33.3 {
		t.Errorf("got %v", got)
	}
	if _, present := got["limit_resets_at"]; present {
		t.Errorf("a reset time without a window at 80%%: %v", got["limit_resets_at"])
	}
}

func TestResetsOnlyForWindowsAtEightyPercentAndTheEarliestWins(t *testing.T) {
	got := readUsage(t, usageSource(AIUsageData{Limits: []AIUsageLimit{
		{Window: "five_hour", UsedPercent: pct(79.9), ResetsAt: at(10 * time.Minute)},
		{Window: "five_hour", UsedPercent: pct(80), ResetsAt: at(3 * time.Hour)},
		{Window: "seven_day", UsedPercent: pct(95), ResetsAt: at(2 * time.Hour)},
		{Window: "seven_day_sonnet", UsedPercent: pct(90), ResetsAt: at(5 * time.Hour)},
	}}, nil), "limit_resets_at")
	if want := usageNow.Add(2 * time.Hour).Format(time.RFC3339); got["limit_resets_at"] != want {
		t.Fatalf("limit_resets_at = %v, want %v", got["limit_resets_at"], want)
	}
}

func TestAWindowThatAlreadyResetIsNotCounted(t *testing.T) {
	got := readUsage(t, usageSource(AIUsageData{Limits: []AIUsageLimit{
		{Window: "five_hour", UsedPercent: pct(97), ResetsAt: at(-time.Minute)},
		{Window: "seven_day", UsedPercent: pct(97), ResetsAt: at(0)},
		{Window: "five_hour", UsedPercent: pct(97)},
	}}, nil), "limit_5h_percent", "limit_week_percent", "limit_resets_at")
	if len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestARejectedWindowWithNoPercentIsFull(t *testing.T) {
	got := readUsage(t, usageSource(AIUsageData{Limits: []AIUsageLimit{
		{Window: "five_hour", Rejected: true, ResetsAt: at(time.Hour)},
		{Window: "seven_day", ResetsAt: at(time.Hour)},
	}}, nil), "limit_5h_percent", "limit_week_percent")
	if got["limit_5h_percent"] != 100.0 {
		t.Errorf("limit_5h_percent = %v", got["limit_5h_percent"])
	}
	if _, present := got["limit_week_percent"]; present {
		t.Errorf("a window with no percent and no rejection: %v", got["limit_week_percent"])
	}
}

func TestOnlyTheRequestedAIUsageValuesAreReturned(t *testing.T) {
	got := readUsage(t, usageSource(AIUsageData{Days: []AIUsageDay{{Day: "2026-11-29", Input: 1, Output: 2}}}, nil), "tokens_today")
	if len(got) != 1 || got["tokens_today"] != int64(3) {
		t.Fatalf("got %v", got)
	}
}

func TestAIUsageThatCannotBeReadIsUnavailable(t *testing.T) {
	v := Viewer{UserID: 9, WorkspaceID: 7, Session: true}
	if _, err := (Sources{}).Read(context.Background(), v, AIUsage, []string{"tokens_today"}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("no source wired: %v", err)
	}
	failing := Sources{AIUsage: func(context.Context, int64, int64, time.Time, time.Time) (AIUsageData, error) {
		return AIUsageData{}, errors.New("boom")
	}}
	if _, err := failing.Read(context.Background(), v, AIUsage, []string{"tokens_today"}); err == nil {
		t.Error("a failing source gave values")
	}
	if _, err := usageSource(AIUsageData{}, nil).Read(context.Background(), v, AIUsage, []string{"detail"}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("an unknown output: %v", err)
	}
}

func TestAIUsageIsAViewerKindWithNoFreeText(t *testing.T) {
	spec, ok := Lookup("ai_usage")
	if !ok || spec.Scope != ScopeViewer {
		t.Fatalf("spec = %+v", spec)
	}
	for name := range spec.Outputs {
		if strings.Contains(name, "detail") || strings.Contains(name, "label") || strings.Contains(name, "name") {
			t.Errorf("output %s could carry free text", name)
		}
	}
}

func TestAPercentThatCannotBeRoundedAndEncodedIsClampedOrDropped(t *testing.T) {
	huge, nan, inf, negative := 1e308, math.NaN(), math.Inf(1), -5.0
	for _, c := range []struct {
		name  string
		limit AIUsageLimit
		want  any
	}{
		{"huge", AIUsageLimit{Window: "five_hour", UsedPercent: &huge, ResetsAt: at(time.Hour)}, 100.0},
		{"infinite", AIUsageLimit{Window: "five_hour", UsedPercent: &inf, ResetsAt: at(time.Hour)}, nil},
		{"negative", AIUsageLimit{Window: "five_hour", UsedPercent: &negative, ResetsAt: at(time.Hour)}, 0.0},
		{"not a number", AIUsageLimit{Window: "five_hour", UsedPercent: &nan, ResetsAt: at(time.Hour)}, nil},
		{"not a number but rejected", AIUsageLimit{Window: "five_hour", UsedPercent: &nan, ResetsAt: at(time.Hour), Rejected: true}, 100.0},
	} {
		got := readUsage(t, usageSource(AIUsageData{Limits: []AIUsageLimit{c.limit}}, nil), "limit_5h_percent")
		if _, err := json.Marshal(got); err != nil {
			t.Errorf("%s: the values cannot be encoded: %v", c.name, err)
		}
		if got["limit_5h_percent"] != c.want {
			t.Errorf("%s: limit_5h_percent = %v, want %v", c.name, got["limit_5h_percent"], c.want)
		}
	}
}

func TestAViewerWithAnAccessTokenGetsTokenCountsAndNoLimits(t *testing.T) {
	s := usageSource(AIUsageData{
		Days:   []AIUsageDay{{Day: "2026-11-29", Input: 4, Output: 1}},
		Limits: []AIUsageLimit{{Window: "five_hour", UsedPercent: pct(95), ResetsAt: at(time.Hour)}},
	}, nil)
	outputs := []string{"tokens_today", "limit_5h_percent", "limit_week_percent", "limit_resets_at"}
	got, err := s.Read(context.Background(), Viewer{UserID: 9, WorkspaceID: 7}, AIUsage, outputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["tokens_today"] != int64(5) {
		t.Errorf("a token's values = %v", got)
	}
	got, err = s.Read(context.Background(), Viewer{UserID: 9, WorkspaceID: 7, Session: true}, AIUsage, outputs)
	if err != nil {
		t.Fatal(err)
	}
	if got["limit_5h_percent"] != 95.0 {
		t.Errorf("a session's values = %v", got)
	}
}

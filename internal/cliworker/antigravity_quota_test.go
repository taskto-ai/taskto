package cliworker

import (
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

const agyQuotaFixture = `{
        "gemini-weekly": {
            "remaining_fraction": 0.9378,
            "reset_time": "2026-07-06T07:50:32Z",
            "reset_in_seconds": 560580
        }
    }`

var agyReset = time.Date(2026, 7, 6, 7, 50, 32, 0, time.UTC)
var agyObserved = agyReset.Add(-560580 * time.Second)

func TestAntigravityReportedQuota(t *testing.T) {
	a, s := agyTestAccount(t)
	report, err := a.StatusQuota(strings.NewReader(agyQuotaFixture), agyObserved)
	if err != nil {
		t.Fatal(err)
	}
	s.Model = agyModel
	models := agyFixture(t, "models.txt")
	for _, slug := range []string{agyModel, "gemini-4-carbon-high", "gemini-4-neon-xhigh"} {
		q := report.ForModel(a, slug, agyObserved)
		if q.Unknown || !q.LimitedUntil.IsZero() || len(q.Meters) != 1 {
			t.Fatalf("%s: %+v", slug, q)
		}
		l := q.Meters[0].Limit
		if l.Window != "gemini-weekly" || !l.ResetsAt.Equal(agyReset) || l.ObservedAt != agyObserved.Format(time.RFC3339Nano) || l.UsedPercent == nil ||
			math.Abs(*l.UsedPercent-6.22) > 0.000001 || q.Meters[0].Remaining != nil {
			t.Fatalf("meter %+v", q.Meters[0])
		}
	}
	if _, err := a.Turn(s, agyCatalog(t, a, models), report, agyObserved); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"", "default", "gemini-pro-orchestrator", "gemini-pro-orchestrator-neon", "gemini-4-hydrogen", "gemini-3.8-flash-medium"} {
		bad := s
		bad.Model = slug
		q := report.ForModel(a, slug, agyObserved)
		if !q.Unknown || len(q.Meters) != 0 {
			t.Errorf("%s: %+v", slug, q)
		}
		if _, err := a.Turn(bad, agyCatalog(t, a, models), report, agyObserved); err == nil {
			t.Errorf("allowed %s", slug)
		}
	}
	for _, now := range []time.Time{agyObserved.Add(-time.Second), agyReset, agyReset.Add(time.Minute)} {
		q := report.ForModel(a, s.Model, now)
		if !q.Unknown || len(q.Meters) != 0 || !q.LimitedUntil.IsZero() {
			t.Fatalf("stale or future meter: %+v", q)
		}
		if _, err := a.Turn(s, agyCatalog(t, a, models), report, now); err == nil {
			t.Fatal("stale or future report allowed a turn")
		}
	}
}

func TestAntigravityCountAndFraction(t *testing.T) {
	a, _ := agyTestAccount(t)
	for _, test := range []struct {
		value   string
		limited bool
		count   bool
	}{
		{`"remaining_amount": 0`, true, true},
		{`"remaining_amount": 1`, false, true},
		{`"remaining_fraction": 0`, true, false},
		{`"remaining_fraction": 1`, false, false},
	} {
		raw := strings.Replace(agyQuotaFixture, `"remaining_fraction": 0.9378`, test.value, 1)
		report, err := a.StatusQuota(strings.NewReader(raw), agyObserved)
		if err != nil {
			t.Fatal(err)
		}
		q := report.ForModel(a, agyModel, agyObserved)
		if q.Unknown || len(q.Meters) != 1 || q.LimitedUntil.Equal(agyReset) != test.limited {
			t.Fatalf("%s: %+v", test.value, q)
		}
		m := q.Meters[0]
		if (m.Remaining != nil) != test.count || (m.Limit.UsedPercent == nil) != test.count || test.count && (*m.Remaining == 0) != test.limited {
			t.Fatalf("%s: %+v", test.value, m)
		}
		summary := report.Summary(a, agyObserved)
		if !summary.LimitedUntil.IsZero() || summary.Unknown || len(summary.Meters) != 1 {
			t.Fatalf("group became global: %+v", summary)
		}
	}
}

func TestAntigravityQuotaFailsClosed(t *testing.T) {
	a, _ := agyTestAccount(t)
	for _, bad := range []string{
		`{}`, `null`, agyQuotaFixture + agyQuotaFixture,
		`{"quota":` + agyQuotaFixture + `}`,
		strings.Replace(agyQuotaFixture, "gemini-weekly", "unknown", 1),
		strings.Replace(agyQuotaFixture, `"remaining_fraction": 0.9378,`, "", 1),
		strings.Replace(agyQuotaFixture, `"reset_time"`, `"disabled":true,"reset_time"`, 1),
		strings.Replace(agyQuotaFixture, `"reset_time"`, `"remaining_amount":0,"reset_time"`, 1),
		strings.Replace(agyQuotaFixture, `"reset_time"`, `"remaining_fraction":0,"reset_time"`, 1),
		strings.Replace(agyQuotaFixture, "0.9378", "1.2", 1),
		strings.Replace(agyQuotaFixture, "0.9378", "-1", 1),
		strings.Replace(agyQuotaFixture, "0.9378", "null", 1),
		strings.Replace(agyQuotaFixture, `"remaining_fraction": 0.9378`, `"remaining_amount":-1`, 1),
		strings.Replace(agyQuotaFixture, `"remaining_fraction": 0.9378`, `"remaining_amount":0.5`, 1),
		strings.Replace(agyQuotaFixture, `"2026-07-06T07:50:32Z"`, "null", 1),
		strings.Replace(agyQuotaFixture, "2026-07", "2025-07", 1),
		strings.Replace(agyQuotaFixture, "2026-07", "2027-07", 1),
	} {
		r, err := a.StatusQuota(strings.NewReader(bad), agyObserved)
		if err == nil || !r.ForModel(a, agyModel, agyObserved).Unknown {
			t.Errorf("accepted %s", bad)
		}
	}
}

func agyCatalog(t *testing.T, a AntigravityAccount, text string) AntigravityCatalog {
	t.Helper()
	c, err := a.Catalog(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAntigravityResetFieldsMustAgree(t *testing.T) {
	a, s := agyTestAccount(t)
	s.Model = agyModel
	models := agyFixture(t, "models.txt")
	for _, seconds := range []string{"1", "560580000", "560000", "-5"} {
		raw := strings.Replace(agyQuotaFixture, "560580", seconds, 1)
		report, err := a.StatusQuota(strings.NewReader(raw), agyObserved)
		if err == nil {
			t.Errorf("accepted %s", seconds)
			if _, err := a.Turn(s, agyCatalog(t, a, models), report, agyObserved.Add(time.Minute)); err == nil {
				t.Errorf("authorized %s", seconds)
			}
		}
	}
	for _, delta := range []int{-90, 90} {
		raw := strings.Replace(agyQuotaFixture, "560580", strconv.Itoa(560580+delta), 1)
		if _, err := a.StatusQuota(strings.NewReader(raw), agyObserved); err != nil {
			t.Errorf("rounding %d: %v", delta, err)
		}
	}
}

func TestAntigravityOldPositiveBalanceDoesNotAuthorize(t *testing.T) {
	a, s := agyTestAccount(t)
	s.Model = agyModel
	models := agyFixture(t, "models.txt")
	for _, value := range []string{`"remaining_amount": 1`, `"remaining_fraction": 0.9`} {
		raw := strings.Replace(agyQuotaFixture, `"remaining_fraction": 0.9378`, value, 1)
		report, err := a.StatusQuota(strings.NewReader(raw), agyObserved)
		if err != nil {
			t.Fatal(err)
		}
		at := agyObserved.Add(AntigravityReportMaxAge)
		if _, err := a.Turn(s, agyCatalog(t, a, models), report, at); err != nil {
			t.Fatal(err)
		}
		for _, age := range []time.Duration{AntigravityReportMaxAge + time.Second, 6 * 24 * time.Hour} {
			if _, err := a.Turn(s, agyCatalog(t, a, models), report, agyObserved.Add(age)); err == nil {
				t.Errorf("%s authorized at age %v", value, age)
			}
		}
	}
}

func TestAntigravityGlobalAndTwoIndependentGroups(t *testing.T) {
	a, _ := agyTestAccount(t)
	global := agyObserved.Add(time.Hour)
	first := agyObserved.Add(2 * time.Hour)
	second := agyObserved.Add(3 * time.Hour)
	const other agyGroup = "other"
	limited := func(g agyGroup, reset time.Time) agyWindow {
		return agyWindow{group: g, meter: AntigravityMeter{Limit: Limit{Status: "rejected", ResetsAt: &reset}}}
	}
	r := AntigravityReport{account: a, observed: agyObserved, windows: []agyWindow{
		limited(agyGemini, first), limited(other, second), limited(agyGlobal, global),
	}}
	check := func(q AntigravityQuota, until time.Time, meters int, unknown bool) {
		t.Helper()
		if !q.LimitedUntil.Equal(until) || len(q.Meters) != meters || q.Unknown != unknown {
			t.Fatalf("got %+v, want %v %d %v", q, until, meters, unknown)
		}
	}
	check(r.Summary(a, agyObserved), global, 3, false)
	check(r.ForModel(a, agyModel, agyObserved), first, 2, false)
	check(r.selectGroup(a, other, false, agyObserved), second, 2, false)
	check(r.ForModel(a, "default", agyObserved), second, 1, true)
	r.windows[0].meter.Limit.Status = ""
	check(r.ForModel(a, agyModel, agyObserved), global, 2, false)
	r.windows = r.windows[:2]
	check(r.ForModel(a, agyModel, agyObserved), time.Time{}, 1, false)
	check(r.selectGroup(a, other, false, agyObserved), second, 1, false)
	check(r.Summary(a, agyObserved), time.Time{}, 2, false)
	r.windows[1].group = agyUnknown
	check(r.ForModel(a, agyModel, agyObserved), time.Time{}, 1, true)
}

func TestAntigravityHandoffRechecksAccountModelAndConsent(t *testing.T) {
	a, s := agyTestAccount(t)
	s.Model = agyModel
	models := agyFixture(t, "models.txt")
	next, err := NewAntigravityAccount(s.Account(), "2", Layout{Root: t.TempDir()}.Home(1))
	if err != nil {
		t.Fatal(err)
	}
	limited, err := a.StatusQuota(strings.NewReader(strings.Replace(agyQuotaFixture, "0.9378", "0", 1)), agyObserved)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := next.StatusQuota(strings.NewReader(agyQuotaFixture), agyObserved)
	if err != nil {
		t.Fatal(err)
	}
	try := func(a AntigravityAccount, report AntigravityReport, ok bool) {
		t.Helper()
		_, err := a.Turn(s, agyCatalog(t, a, models), report, agyObserved)
		if (err == nil) != ok {
			t.Fatalf("slot %s: %v", s.Slot, err)
		}
	}
	view := limited.Summary(a, agyObserved)
	*view.Meters[0].Limit.UsedPercent = 0
	*view.Meters[0].Limit.ResetsAt = agyObserved
	try(a, limited, false)
	if !limited.ForModel(a, agyModel, agyObserved).LimitedUntil.Equal(agyReset) {
		t.Fatal("a meter changed the report")
	}
	try(a, fresh, false)
	foreign := agyCatalog(t, a, "gemini-4-neon-low extra\n")
	if _, err := next.Turn(TurnSpec{}, foreign, fresh, agyObserved); err == nil {
		t.Fatal("foreign catalog accepted")
	}
	s.Slot = "2"
	s.Model = agyModel
	if _, err := next.Turn(s, agyCatalog(t, a, models), fresh, agyObserved); err == nil {
		t.Fatal("another slot's catalog authorized the model")
	}
	try(next, limited, false)
	try(next, fresh, true)
	s.Permissions = Ask
	try(next, fresh, false)
	s.Permissions = AllowAll
	s.Model = "default"
	try(next, fresh, false)
}

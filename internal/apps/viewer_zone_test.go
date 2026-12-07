package apps

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

var eveningInNewYork = time.Date(2026, 12, 7, 0, 35, 0, 0, time.UTC)

func TestACalendarIsTheViewersDateAndNotUTCs(t *testing.T) {
	pinClock(t, eveningInNewYork)
	cases := []struct {
		zone, day, month string
	}{
		{"UTC", "2026-12-07", "2026-12"},
		{"America/New_York", "2026-12-06", "2026-12"},
		{"Pacific/Auckland", "2026-12-07", "2026-12"},
		{"Pacific/Kiritimati", "2026-12-07", "2026-12"},
		{"Pacific/Pago_Pago", "2026-12-06", "2026-12"},
	}
	for _, c := range cases {
		cal := CalendarIn(zoneNamed(c.zone))
		if cal.Day() != c.day || cal.Month() != c.month {
			t.Errorf("%s: day %s month %s, want %s %s", c.zone, cal.Day(), cal.Month(), c.day, c.month)
		}
	}
	pinClock(t, time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC))
	if got := CalendarIn(zoneNamed("America/New_York")).Month(); got != "2026-11" {
		t.Errorf("month of the evening before the 1st = %s", got)
	}
}

func TestAZoneNameThatIsNotAZoneMeansUTC(t *testing.T) {
	for _, name := range []string{"", "Local", "Not/AZone", "../etc/passwd", "/etc/localtime", strings.Repeat("A", 65), "America/New_York\n", "UTC+5"} {
		if got := zoneNamed(name); got != time.UTC {
			t.Errorf("%q = %v", name, got)
		}
	}
	if got := zoneNamed("America/New_York"); got.String() != "America/New_York" {
		t.Errorf("a real zone = %v", got)
	}
}

func TestTheZoneCacheStopsGrowingAtItsBound(t *testing.T) {
	zonesMu.Lock()
	was := zones
	zones = map[string]*time.Location{}
	for i := 0; i < maxCachedZones; i++ {
		zones[strings.Repeat("x", i+1)] = time.UTC
	}
	zonesMu.Unlock()
	t.Cleanup(func() {
		zonesMu.Lock()
		zones = was
		zonesMu.Unlock()
	})
	zoneNamed("Europe/Lisbon")
	zonesMu.Lock()
	defer zonesMu.Unlock()
	if len(zones) != maxCachedZones {
		t.Fatalf("cache holds %d zones", len(zones))
	}
}

func dataAt(t *testing.T, msgs []map[string]any, path string) any {
	t.Helper()
	for _, m := range msgs {
		update, _ := m["updateDataModel"].(map[string]any)
		if update == nil {
			continue
		}
		if update["path"] == path {
			return update["value"]
		}
		if update["path"] == "/" {
			if value, _ := update["value"].(map[string]any); value != nil {
				if found, ok := value[strings.TrimPrefix(path, "/")]; ok {
					return found
				}
			}
		}
	}
	t.Fatalf("no data at %s in %v", path, msgs)
	return nil
}

func lastBucket(t *testing.T, series any) (key string, count float64) {
	t.Helper()
	data, _ := series.(map[string]any)
	x, _ := data["x"].([]any)
	lines, _ := data["series"].([]any)
	if len(x) == 0 || len(lines) == 0 {
		t.Fatalf("series: %v", series)
	}
	key, _ = x[len(x)-1].(map[string]any)["key"].(string)
	values, _ := lines[0].(map[string]any)["values"].([]any)
	count, _ = values[len(values)-1].(float64)
	return key, count
}

func TestADailyReportOnTheViewersTodayCountsWhileUTCIsOnTheNextDay(t *testing.T) {
	pinClock(t, eveningInNewYork)
	w := newWorld(t)
	s := w.crew()
	a := w.publish(w.alice, s, w.mustInstall(w.alice, s, "daily-report", nil))
	newYork := map[string]string{TimeZoneHeader: "America/New_York"}
	add := w.bob.doWith(newYork, http.MethodPost, appPath(s, a.ID, "/actions"),
		action(a, "add_report", map[string]any{"author": "Bob", "day": "2026-12-06", "done": "Work"}))
	expect(t, add, http.StatusOK)
	answered := decode[[]map[string]any](t, add)
	if got := dataAt(t, answered, "/reports_today"); got != "1" {
		t.Errorf("the action's answer counts %v reports today", got)
	}
	if rows, _ := dataAt(t, answered, "/"+TodayItemsKey).([]any); len(rows) != 1 {
		t.Errorf("the action's answer lists %d reports today", len(rows))
	}
	if key, count := lastBucket(t, dataAt(t, answered, "/reports_by_day")); key != "2026-12-06" || count != 1 {
		t.Errorf("the action's answer ends the chart at %s with %v", key, count)
	}

	surface := func(headers map[string]string, query string) []map[string]any {
		t.Helper()
		rec := w.bob.doWith(headers, http.MethodGet, appPath(s, a.ID, "/surface"+query), nil)
		expect(t, rec, http.StatusOK)
		return decode[[]map[string]any](t, rec)
	}

	for _, c := range []struct {
		name    string
		headers map[string]string
		today   string
		listed  int
		last    string
		count   float64
	}{
		{"the viewer's zone", newYork, "1", 1, "2026-12-06", 1},
		{"no zone sent", nil, "0", 0, "2026-12-07", 0},
		{"a name that is not a zone", map[string]string{TimeZoneHeader: "Not/AZone"}, "0", 0, "2026-12-07", 0},
		{"a zone east of UTC", map[string]string{TimeZoneHeader: "Pacific/Auckland"}, "0", 0, "2026-12-07", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			msgs := surface(c.headers, "")
			if got := dataAt(t, msgs, "/reports_today"); got != c.today {
				t.Errorf("reports today = %v, want %s", got, c.today)
			}
			if rows, _ := dataAt(t, msgs, "/"+TodayItemsKey).([]any); len(rows) != c.listed {
				t.Errorf("today's list has %d rows, want %d", len(rows), c.listed)
			}
			if key, count := lastBucket(t, dataAt(t, msgs, "/reports_by_day")); key != c.last || count != c.count {
				t.Errorf("chart ends at %s with %v, want %s with %v", key, count, c.last, c.count)
			}
		})
	}

	t.Run("the screen a pin opens", func(t *testing.T) {
		if got := dataAt(t, surface(newYork, "?screen=today"), "/reports_today"); got != "1" {
			t.Errorf("reports today = %v", got)
		}
	})

	t.Run("Home's widget", func(t *testing.T) {
		for _, c := range []struct {
			headers map[string]string
			want    string
		}{{newYork, "1"}, {nil, "0"}} {
			rec := w.bob.doWith(c.headers, http.MethodGet, appPath(s, a.ID, "/surface?widget=reports"), nil)
			expect(t, rec, http.StatusOK)
			if got := dataAt(t, decode[[]map[string]any](t, rec), "/reports_today"); got != c.want {
				t.Errorf("zone %v: the widget shows %v, want %s", c.headers, got, c.want)
			}
		}
		rec := w.bob.doWith(newYork, http.MethodGet, appPath(s, a.ID, "/surface?widget=today"), nil)
		expect(t, rec, http.StatusOK)
		if rows, _ := dataAt(t, decode[[]map[string]any](t, rec), "/"+TodayItemsKey).([]any); len(rows) != 1 {
			t.Errorf("the screen widget lists %d reports today", len(rows))
		}
	})

	t.Run("the offline download", func(t *testing.T) {
		for _, c := range []struct {
			headers map[string]string
			want    string
		}{{newYork, "1"}, {nil, "0"}} {
			rec := w.bob.doWith(c.headers, http.MethodGet, appPath(s, a.ID, "/offline"), nil)
			expect(t, rec, http.StatusOK)
			download := decode[struct {
				Messages []map[string]any `json:"messages"`
			}](t, rec)
			if got := dataAt(t, download.Messages, "/reports_today"); got != c.want {
				t.Errorf("zone %v: the download counts %v, want %s", c.headers, got, c.want)
			}
		}
	})

	t.Run("the draft's preview", func(t *testing.T) {
		rows := []PreviewRow{{ID: 1, Revision: 1, Data: map[string]any{"day": "2026-12-06", "author": "Bob", "done": "Work"}}}
		for _, c := range []struct {
			headers map[string]string
			want    string
		}{{newYork, "1"}, {nil, "0"}} {
			rec := w.alice.doWith(c.headers, http.MethodPost, appPath(s, a.ID, "/preview"), PreviewRequest{Rows: rows})
			expect(t, rec, http.StatusOK)
			reply := decode[struct {
				Messages []map[string]any `json:"messages"`
			}](t, rec)
			if got := dataAt(t, reply.Messages, "/reports_today"); got != c.want {
				t.Errorf("zone %v: the preview counts %v, want %s", c.headers, got, c.want)
			}
		}
	})

	t.Run("the draft's simulated action", func(t *testing.T) {
		rows := []PreviewRow{{ID: 1, Revision: 1, Data: map[string]any{"day": "2026-12-05", "author": "Bob", "done": "Work"}}}
		save := action(a, "add_report", map[string]any{"author": "Bob", "day": "2026-12-06", "done": "More"})
		for _, c := range []struct {
			headers map[string]string
			want    string
		}{{newYork, "1"}, {nil, "0"}} {
			rec := w.alice.doWith(c.headers, http.MethodPost, appPath(s, a.ID, "/preview"), PreviewRequest{Rows: rows, Action: &save})
			expect(t, rec, http.StatusOK)
			reply := decode[struct {
				Messages []map[string]any `json:"messages"`
			}](t, rec)
			if got := dataAt(t, reply.Messages, "/reports_today"); got != c.want {
				t.Errorf("zone %v: the simulated action's answer counts %v, want %s", c.headers, got, c.want)
			}
		}
	})
}

func TestAMonthlySummaryUsesTheViewersMonth(t *testing.T) {
	pinClock(t, time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC))
	c := Collection{Fields: []Field{{Name: "on", Type: TypeDate}}}
	rows := []Row{
		{Data: map[string]any{"on": "2026-11-30"}},
		{Data: map[string]any{"on": "2026-11-12"}},
		{Data: map[string]any{"on": "2026-12-01"}},
	}
	summary := Summary{Kind: "count", MonthOf: "on"}
	if got := summarize(summary, c, rows, CalendarIn(zoneNamed("America/New_York"))); got != "2" {
		t.Errorf("New York is still in November: %s rows", got)
	}
	if got := summarize(summary, c, rows, CalendarIn(time.UTC)); got != "1" {
		t.Errorf("UTC is in December: %s rows", got)
	}
}

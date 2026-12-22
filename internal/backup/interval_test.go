package backup

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func newHourlyScheduler(t *testing.T, start time.Time) (*Scheduler, *fakeClock, *fakeRunner) {
	t.Helper()
	s, clock, runner := newTestScheduler(t, start)
	s.Schedule = ScheduleEvery(time.Hour)
	s.Schedule.At, s.Schedule.CheckTimeout = 3*time.Hour+15*time.Minute, time.Minute
	return s, clock, runner
}

func runUntil(t *testing.T, s *Scheduler, runner *fakeRunner, backups int, during func(n int)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner.onBackup = func() {
		if during != nil {
			during(len(runner.backups))
		}
		if len(runner.backups) >= backups {
			cancel()
		}
	}
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
}

func wantTimes(t *testing.T, got []time.Time, want ...string) {
	t.Helper()
	times := make([]time.Time, len(want))
	for i, w := range want {
		times[i] = at(w)
	}
	if !slices.EqualFunc(got, times, time.Time.Equal) {
		t.Fatalf("backups at %v, want %v", got, times)
	}
}

func TestWithNoIntervalTheScheduleAndItsStatusAreTheNightlyOnes(t *testing.T) {
	want := Schedule{Retries: 6, RetryEvery: time.Hour, Timeout: 4 * time.Hour}
	for _, every := range []time.Duration{0, 24 * time.Hour} {
		if got := ScheduleEvery(every); got != want {
			t.Errorf("ScheduleEvery(%s) = %+v, want %+v", every, got, want)
		}
	}
	s, _, _ := newTestScheduler(t, at("2026-03-10T03:15:00Z"))
	st, err := s.Attempt(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.NextAttempt.Equal(at("2026-03-11T03:15:00Z")) || !st.DueBy.Equal(at("2026-03-11T10:15:00Z")) || st.Interval() != 24*time.Hour {
		t.Fatalf("status %+v", st)
	}
	raw, err := os.ReadFile(StatusPath(s.DataDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"every_seconds"`, `"last_success_started"`} {
		if strings.Contains(string(raw), field) {
			t.Errorf("a nightly status has %s: %s", field, raw)
		}
	}
}

func TestTheDefaultsOfAnIntervalFitIt(t *testing.T) {
	for _, c := range []struct {
		every, retryEvery, timeout time.Duration
	}{
		{time.Hour, 5 * time.Minute, 2 * time.Hour},
		{90 * time.Minute, 450 * time.Second, 3 * time.Hour},
		{2 * time.Hour, 10 * time.Minute, 4 * time.Hour},
		{6 * time.Hour, 30 * time.Minute, 4 * time.Hour},
		{12 * time.Hour, time.Hour, 4 * time.Hour},
	} {
		got := ScheduleEvery(c.every)
		if want := (Schedule{Every: c.every, Retries: 3, RetryEvery: c.retryEvery, Timeout: c.timeout}); got != want {
			t.Errorf("ScheduleEvery(%s) = %+v, want %+v", c.every, got, want)
		}
		got.CheckTimeout = time.Minute
		if err := got.Validate(); err != nil {
			t.Errorf("the defaults for %s are refused: %v", c.every, err)
		}
	}
}

func TestAnIntervalThatDoesNotWorkIsRefusedWithItsReason(t *testing.T) {
	for _, c := range []struct {
		name   string
		every  time.Duration
		change func(*Schedule)
		want   string
	}{
		{"too short", 59 * time.Minute, nil, "the shortest interval is 1h0m0s"},
		{"seconds", 10 * time.Second, nil, "the shortest interval is 1h0m0s"},
		{"negative", -time.Hour, nil, "the shortest interval is 1h0m0s"},
		{"longer than a day", 48 * time.Hour, nil, "must divide a day evenly"},
		{"slots that move from day to day", 5 * time.Hour, nil, "must divide a day evenly"},
		{"a night's retries in an hour", time.Hour, func(s *Schedule) { s.Retries, s.RetryEvery = 6, time.Hour }, "6 retries 1h0m0s apart"},
		{"retries that reach the next backup", time.Hour, func(s *Schedule) { s.Retries = 11 }, "must end within 50m0s"},
	} {
		s := ScheduleEvery(c.every)
		s.CheckTimeout = time.Minute
		if c.change != nil {
			c.change(&s)
		}
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	longest := ScheduleEvery(time.Hour)
	longest.CheckTimeout, longest.Retries = time.Minute, 10
	if err := longest.Validate(); err != nil {
		t.Errorf("retries that end within the hour are refused: %v", err)
	}
}

func TestHourlyBackupsStartOnTheHourlySlotAndAreOnTime(t *testing.T) {
	s, clock, runner := newHourlyScheduler(t, at("2026-03-10T22:40:00Z"))
	if err := writeStatus(s.DataDir, Status{LastSuccess: at("2026-03-10T22:20:00Z")}); err != nil {
		t.Fatal(err)
	}
	runUntil(t, s, runner, 3, func(int) {
		if got := readStatus(t, s.DataDir).Health(clock.now()); got != HealthOK {
			t.Errorf("health at %s = %s, want ok", clock.now(), got)
		}
	})
	wantTimes(t, runner.backups, "2026-03-10T23:15:00Z", "2026-03-11T00:15:00Z", "2026-03-11T01:15:00Z")
	st := readStatus(t, s.DataDir)
	if st.EverySeconds != 3600 || st.At != "03:15" || st.Retries != 3 || st.RetryEverySeconds != 300 {
		t.Fatalf("settings in the status: %+v", st)
	}
	if !st.LastSuccessStarted.Equal(at("2026-03-11T01:15:00Z")) || !st.LastSuccess.Equal(at("2026-03-11T01:20:00Z")) {
		t.Fatalf("the last success ran from %v to %v", st.LastSuccessStarted, st.LastSuccess)
	}
	if !st.NextAttempt.Equal(at("2026-03-11T02:15:00Z")) || !st.DueBy.Equal(at("2026-03-11T03:30:00Z")) {
		t.Fatalf("next %v, due by %v", st.NextAttempt, st.DueBy)
	}
}

func TestAMissedHourlyBackupIsLateWithinHours(t *testing.T) {
	s, clock, runner := newHourlyScheduler(t, at("2026-03-10T10:15:00Z"))
	if _, err := s.Attempt(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := readStatus(t, s.DataDir).Health(at("2026-03-10T12:30:00Z")); got != HealthOK {
		t.Fatalf("health with the schedule stopped, at due_by = %s, want ok", got)
	}
	if got := readStatus(t, s.DataDir).Health(at("2026-03-10T12:30:01Z")); got != HealthLate {
		t.Fatalf("health with the schedule stopped, 2h15m after the last slot = %s, want late", got)
	}

	runner.unreached = true
	clock.t = at("2026-03-10T11:15:00Z")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.sleep = func(ctx context.Context, d time.Duration) error {
		if len(runner.checks) >= 9 {
			cancel()
		}
		return clock.sleep(ctx, d)
	}
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	wantTimes(t, runner.checks, "2026-03-10T10:15:00Z",
		"2026-03-10T11:15:00Z", "2026-03-10T11:20:00Z", "2026-03-10T11:25:00Z", "2026-03-10T11:30:00Z",
		"2026-03-10T12:15:00Z", "2026-03-10T12:20:00Z", "2026-03-10T12:25:00Z", "2026-03-10T12:30:00Z")
	st := readStatus(t, s.DataDir)
	if !st.DueBy.Equal(at("2026-03-10T12:30:00Z")) || !st.LastSuccess.Equal(at("2026-03-10T10:20:00Z")) {
		t.Fatalf("failures moved the deadline or the last success: %+v", st)
	}
	if !st.NextAttempt.Equal(at("2026-03-10T13:15:00Z")) || st.Failures != 4 {
		t.Fatalf("after the hour's retries: next %v, %d failures", st.NextAttempt, st.Failures)
	}
	if got := st.Health(at("2026-03-10T12:30:00Z")); got != HealthFailing {
		t.Fatalf("health before due_by = %s, want failing", got)
	}
	if got := st.Health(at("2026-03-10T12:31:00Z")); got != HealthLate {
		t.Fatalf("health after due_by = %s, want late", got)
	}
}

func TestAFailedHourlyBackupIsRetriedWithinItsHour(t *testing.T) {
	s, clock, runner := newHourlyScheduler(t, at("2026-03-10T10:15:00Z"))
	runner.failing = 2
	runUntil(t, s, runner, 4, nil)
	wantTimes(t, runner.backups, "2026-03-10T10:15:00Z", "2026-03-10T10:25:00Z", "2026-03-10T10:35:00Z", "2026-03-10T11:15:00Z")
	if st := readStatus(t, s.DataDir); st.Failures != 0 || st.Health(clock.now()) != HealthOK {
		t.Fatalf("status %+v", st)
	}
}

func TestABackupThatOutlastsTheIntervalDelaysTheNextAndNeverOverlapsIt(t *testing.T) {
	s, clock, runner := newHourlyScheduler(t, at("2026-03-10T10:15:00Z"))
	var ends []time.Time
	runUntil(t, s, runner, 4, func(n int) {
		if n == 1 {
			clock.t = clock.t.Add(75 * time.Minute)
		}
		ends = append(ends, clock.t.Add(5*time.Minute))
	})
	wantTimes(t, runner.backups, "2026-03-10T10:15:00Z", "2026-03-10T11:35:00Z", "2026-03-10T12:15:00Z", "2026-03-10T13:15:00Z")
	for i, start := range runner.backups[1:] {
		if start.Before(ends[i]) {
			t.Fatalf("backup %d started at %v, before the one before it ended at %v", i+2, start, ends[i])
		}
	}
}

func TestARestartInsideTheIntervalNeitherRepeatsNorForgets(t *testing.T) {
	restarted := func(s *Scheduler, runner *fakeRunner, clock *fakeClock, now string) *Scheduler {
		clock.t = at(now)
		runner.backups = nil
		return &Scheduler{DataDir: s.DataDir, Schedule: s.Schedule, Runner: runner, Log: quiet, now: clock.now, sleep: clock.sleep}
	}
	first := at("2026-03-10T10:15:00Z")

	s, clock, runner := newHourlyScheduler(t, first)
	if _, err := s.Attempt(context.Background()); err != nil {
		t.Fatal(err)
	}
	runUntil(t, restarted(s, runner, clock, "2026-03-10T10:40:00Z"), runner, 1, nil)
	wantTimes(t, runner.backups, "2026-03-10T11:15:00Z")

	s, clock, runner = newHourlyScheduler(t, first)
	runner.failing = 1
	if _, err := s.Attempt(context.Background()); err == nil {
		t.Fatal("the attempt succeeded")
	}
	runUntil(t, restarted(s, runner, clock, "2026-03-10T10:21:00Z"), runner, 1, nil)
	wantTimes(t, runner.backups, "2026-03-10T10:25:00Z")

	s, clock, runner = newHourlyScheduler(t, first)
	runner.onBackup = func() { panic("killed") }
	func() {
		defer func() { _ = recover() }()
		_, _ = s.Attempt(context.Background())
	}()
	runUntil(t, restarted(s, runner, clock, "2026-03-10T10:16:00Z"), runner, 1, nil)
	wantTimes(t, runner.backups, "2026-03-10T10:20:00Z")

	s, clock, runner = newHourlyScheduler(t, first)
	if _, err := s.Attempt(context.Background()); err != nil {
		t.Fatal(err)
	}
	runUntil(t, restarted(s, runner, clock, "2026-03-10T14:40:00Z"), runner, 2, nil)
	wantTimes(t, runner.backups, "2026-03-10T14:40:00Z", "2026-03-10T15:15:00Z")
}

func TestChangingBetweenNightlyAndHourlyFollowsTheNewSetting(t *testing.T) {
	nightly, clock, runner := newTestScheduler(t, at("2026-03-10T03:15:00Z"))
	if _, err := nightly.Attempt(context.Background()); err != nil {
		t.Fatal(err)
	}
	clock.t = at("2026-03-10T12:00:00Z")
	hourly := &Scheduler{DataDir: nightly.DataDir, Schedule: ScheduleEvery(time.Hour), Runner: runner, Log: quiet, now: clock.now, sleep: clock.sleep}
	hourly.Schedule.At, hourly.Schedule.CheckTimeout = nightly.Schedule.At, time.Minute
	runner.backups = nil
	runUntil(t, hourly, runner, 2, nil)
	wantTimes(t, runner.backups, "2026-03-10T12:00:00Z", "2026-03-10T12:15:00Z")

	clock.t = at("2026-03-10T12:30:00Z")
	runner.backups = nil
	runUntil(t, nightly, runner, 1, nil)
	wantTimes(t, runner.backups, "2026-03-11T03:15:00Z")
	if st := readStatus(t, nightly.DataDir); st.EverySeconds != 0 || !st.LastSuccessStarted.IsZero() || !st.DueBy.Equal(at("2026-03-12T09:15:00Z").Add(time.Hour)) {
		t.Fatalf("status after going back to nightly: %+v", st)
	}
}

func TestANightlyScheduleTakesAnHourlyBackupThatRanAcrossItsTimeAsTheNights(t *testing.T) {
	st := Status{LastSuccessStarted: at("2026-03-10T03:10:00Z"), LastSuccess: at("2026-03-10T03:20:00Z")}
	now := at("2026-03-10T03:30:00Z")
	if got, want := testSchedule().next(st, now), at("2026-03-11T03:15:00Z"); !got.Equal(want) {
		t.Fatalf("nightly: next = %v, want %v", got, want)
	}
	hourly := ScheduleEvery(time.Hour)
	hourly.At = testSchedule().At
	if got := hourly.next(st, now); !got.Equal(now) {
		t.Fatalf("hourly: next = %v, want now, since the backup began before its slot", got)
	}
}

func TestAStatusCoversWhatWasSavedBeforeItsLastSuccessBegan(t *testing.T) {
	asked := at("2026-03-10T10:00:00Z")
	for _, c := range []struct {
		name string
		st   Status
		want bool
	}{
		{"nothing yet", Status{}, false},
		{"nightly, began after", Status{LastAttempt: asked.Add(time.Minute), LastSuccess: asked.Add(time.Hour)}, true},
		{"nightly, began before", Status{LastAttempt: asked.Add(-time.Minute), LastSuccess: asked.Add(time.Hour)}, false},
		{"nightly, a newer one running", Status{LastAttempt: asked.Add(3 * time.Hour), LastSuccess: asked.Add(time.Hour)}, false},
		{"hourly, a newer one running", Status{LastSuccessStarted: asked.Add(time.Minute), LastAttempt: asked.Add(3 * time.Hour), LastSuccess: asked.Add(time.Hour)}, true},
		{"hourly, began before and ended after", Status{LastSuccessStarted: asked.Add(-time.Minute), LastAttempt: asked.Add(3 * time.Hour), LastSuccess: asked.Add(time.Hour)}, false},
	} {
		if got := c.st.CoversSince(asked); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

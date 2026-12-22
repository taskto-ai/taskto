package loadgauges

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/hostmetrics"
	"taskto.ai/taskto/internal/loadstats"
)

func TestBackupGaugesDeriveTheWorstCaseLossWindowFromTheStatus(t *testing.T) {
	duration, size, added := 90.0, int64(5<<20), int64(1<<20)
	st := backup.Status{
		Retries: 4, RetryEverySeconds: 1800,
		LastSuccess:         now.Add(-6 * time.Hour),
		DueBy:               now.Add(19 * time.Hour),
		LastDurationSeconds: &duration, LastBytes: &size, LastAddedBytes: &added,
	}
	got := FromStatus(st, now)
	if got.Health != "ok" || *got.IntervalSeconds != 86400 || *got.RetryWindowSeconds != 7200 {
		t.Fatalf("%+v", got)
	}
	if *got.LastSuccessAgeSeconds != 6*3600 || *got.DueInSeconds != 19*3600 {
		t.Fatalf("age %d due %d", *got.LastSuccessAgeSeconds, *got.DueInSeconds)
	}
	if want := int64(25*3600 + 90); *got.WorstCaseLossSeconds != want {
		t.Fatalf("worst case %d, want %d", *got.WorstCaseLossSeconds, want)
	}
	if *got.LastDurationSeconds != 90 || *got.LastBytes != size || *got.LastAddedBytes != added {
		t.Fatalf("%+v", got)
	}
}

func TestBackupGaugesOfAnHourlyScheduleHaveItsIntervalAndItsLoss(t *testing.T) {
	duration := 30.0
	got := FromStatus(backup.Status{
		EverySeconds: 3600, Retries: 3, RetryEverySeconds: 300,
		LastSuccess: now, DueBy: now.Add(2*time.Hour + 14*time.Minute + 30*time.Second), LastDurationSeconds: &duration,
	}, now.Add(20*time.Minute))
	if got.Health != "ok" || *got.IntervalSeconds != 3600 || *got.RetryWindowSeconds != 900 {
		t.Fatalf("%+v", got)
	}
	if want := int64((2*time.Hour + 15*time.Minute) / time.Second); *got.WorstCaseLossSeconds != want {
		t.Fatalf("worst case %d, want %d", *got.WorstCaseLossSeconds, want)
	}
}

func TestBackupGaugesLeaveWhatIsUnknownNullAndCallALateOneLate(t *testing.T) {
	got := FromStatus(backup.Status{DueBy: now.Add(-time.Hour), LastSuccess: now.Add(-48 * time.Hour)}, now)
	if got.Health != "late" || *got.DueInSeconds != -3600 {
		t.Fatalf("%+v", got)
	}
	if got.LastDurationSeconds != nil || got.LastBytes != nil || got.LastAddedBytes != nil {
		t.Fatalf("figures the schedule never recorded are not null: %+v", got)
	}
	never := FromStatus(backup.Status{}, now)
	if never.LastSuccessAgeSeconds != nil || never.DueInSeconds != nil || never.WorstCaseLossSeconds != nil {
		t.Fatalf("%+v", never)
	}
}

func TestBackupWorstCaseLossWindowOfALateBackupGrowsWithTheClock(t *testing.T) {
	duration := 90.0
	st := backup.Status{
		LastSuccess:         now.Add(-48 * time.Hour),
		DueBy:               now.Add(-time.Hour),
		LastDurationSeconds: &duration,
	}
	got := FromStatus(st, now)
	if want := int64(48*3600 + 90); *got.WorstCaseLossSeconds != want {
		t.Fatalf("worst case %d, want %d", *got.WorstCaseLossSeconds, want)
	}
	later := FromStatus(st, now.Add(5*time.Hour))
	if want := int64(53*3600 + 90); *later.WorstCaseLossSeconds != want {
		t.Fatalf("worst case %d, want %d", *later.WorstCaseLossSeconds, want)
	}
	if *later.WorstCaseLossSeconds <= *got.WorstCaseLossSeconds {
		t.Fatal("a late backup's window did not grow")
	}
}

func TestBackupWorstCaseLossWindowOfAnOnTimeBackupIsFixedUntilItIsDue(t *testing.T) {
	st := backup.Status{LastSuccess: now.Add(-6 * time.Hour), DueBy: now.Add(19 * time.Hour)}
	early := FromStatus(st, now)
	nearly := FromStatus(st, now.Add(18*time.Hour))
	atDue := FromStatus(st, st.DueBy)
	for _, got := range []loadstats.Backup{early, nearly, atDue} {
		if *got.WorstCaseLossSeconds != 25*3600 {
			t.Fatalf("worst case %d, want %d", *got.WorstCaseLossSeconds, 25*3600)
		}
	}
}

func TestBackupWorstCaseLossWindowIsALowerBoundWhenTheLastDurationIsUnknown(t *testing.T) {
	late := FromStatus(backup.Status{LastSuccess: now.Add(-30 * time.Hour), DueBy: now.Add(-time.Minute)}, now)
	if late.LastDurationSeconds != nil || *late.WorstCaseLossSeconds != 30*3600 {
		t.Fatalf("%+v", late)
	}
	onTime := FromStatus(backup.Status{LastSuccess: now.Add(-6 * time.Hour), DueBy: now.Add(19 * time.Hour)}, now)
	if onTime.LastDurationSeconds != nil || *onTime.WorstCaseLossSeconds != 25*3600 {
		t.Fatalf("%+v", onTime)
	}
}

func TestBackupWorstCaseLossWindowIsNullWithoutASuccessOrASchedule(t *testing.T) {
	if got := FromStatus(backup.Status{DueBy: now.Add(-time.Hour)}, now); got.WorstCaseLossSeconds != nil {
		t.Fatalf("a window with no success: %+v", got)
	}
	if got := FromStatus(backup.Status{LastSuccess: now.Add(-time.Hour)}, now); got.WorstCaseLossSeconds != nil {
		t.Fatalf("a window with no due time: %+v", got)
	}
	dir := t.TempDir()
	got, err := Backup(dir)(context.Background(), now)
	if err != nil || got.WorstCaseLossSeconds != nil {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestBackupGaugeWithNoScheduleIsNoneAndAnUnreadableStatusIsAnError(t *testing.T) {
	dir := t.TempDir()
	got, err := Backup(dir)(context.Background(), now)
	if err != nil || got.Health != "none" || got.LastSuccessAgeSeconds != nil || got.IntervalSeconds != nil || got.RetryWindowSeconds != nil {
		t.Fatalf("%+v %v", got, err)
	}
	if err := os.MkdirAll(filepath.Join(dir, backup.StatusDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup.StatusPath(dir), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Backup(dir)(context.Background(), now); err == nil {
		t.Fatal("an unreadable status was answered as a figure")
	}
}

func TestHostGaugeCarriesNumbersOnlyAndAFailingSamplerIsAnError(t *testing.T) {
	snapshot := func(context.Context) (hostmetrics.Snapshot, error) {
		return hostmetrics.Snapshot{History: []hostmetrics.Sample{
			{At: now, MemUsedBytes: 4, MemTotalBytes: 8, Load1: 0.5, HasCPU: true, CPUPercent: 12.5},
			{At: now.Add(15 * time.Second), MemUsedBytes: 5, MemTotalBytes: 8, Load1: 0.7},
		}}, nil
	}
	got, err := Host(snapshot)(context.Background(), now)
	if err != nil || len(got.Samples) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if got.Samples[0].CPUPercent == nil || *got.Samples[0].CPUPercent != 12.5 || got.Samples[1].CPUPercent != nil {
		t.Fatalf("cpu = %+v", got.Samples)
	}
	failing := func(context.Context) (hostmetrics.Snapshot, error) {
		return hostmetrics.Snapshot{}, hostmetrics.ErrNotStarted
	}
	if _, err := Host(failing)(context.Background(), now); !errors.Is(err, hostmetrics.ErrNotStarted) {
		t.Fatalf("err = %v", err)
	}
	if _, err := Host(nil)(context.Background(), now); err == nil {
		t.Fatal("a missing sampler answered")
	}
	empty := func(context.Context) (hostmetrics.Snapshot, error) { return hostmetrics.Snapshot{}, nil }
	if got, _ := Host(empty)(context.Background(), now); got.Samples == nil {
		t.Fatal("an empty series is a null list")
	}
}

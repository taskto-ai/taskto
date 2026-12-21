package capacity

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/hostreport"
)

type fakeDrill struct {
	outcome hostreport.DrillOutcome
	asked   []time.Time
}

func (f *fakeDrill) ReadDrill(_ context.Context, now time.Time) hostreport.DrillOutcome {
	f.asked = append(f.asked, now)
	return f.outcome
}

var drilledAt = time.Date(2026, 12, 9, 3, 0, 0, 0, time.UTC)

func passedDrill() *hostreport.Drill {
	return &hostreport.Drill{
		Collected:          drilledAt,
		Result:             hostreport.DrillPassed,
		SnapshotAgeSeconds: ptr(3600),
		FetchMS:            ptr(1000),
		RestoreMS:          ptr(30000),
		VerifyMS:           ptr(4000),
		HealthyMS:          ptr(9000),
		Bytes:              ptr(5000),
	}
}

func drillOf(source DrillSource) RestoreDrill {
	return New(nil, nil, nil, func() time.Time { return noon }).WithRestoreDrill(source).Report(context.Background(), 1).Host.RestoreDrill
}

func TestACurrentDrillShowsItsTimeResultTotalDurationAndSize(t *testing.T) {
	f := &fakeDrill{outcome: hostreport.DrillOutcome{State: hostreport.StateCurrent, Drill: passedDrill()}}
	got := drillOf(f)
	if len(f.asked) != 1 || !f.asked[0].Equal(noon) || f.asked[0].Location() != time.UTC {
		t.Fatalf("asked %v", f.asked)
	}
	if got.State != hostreport.StateCurrent || got.CollectedAt == nil || !got.CollectedAt.Equal(drilledAt) {
		t.Fatalf("%+v", got)
	}
	if got.Result == nil || *got.Result != hostreport.DrillPassed || got.DurationMS == nil || *got.DurationMS != 44000 {
		t.Fatalf("%+v", got)
	}
	if got.SnapshotAgeSeconds == nil || *got.SnapshotAgeSeconds != 3600 || got.Bytes == nil || *got.Bytes != 5000 {
		t.Fatalf("%+v", got)
	}
}

func TestAStaleDrillKeepsItsFiguresAndSaysStale(t *testing.T) {
	f := &fakeDrill{outcome: hostreport.DrillOutcome{State: hostreport.StateStale, Drill: passedDrill()}}
	got := drillOf(f)
	if got.State != hostreport.StateStale || got.Result == nil || got.CollectedAt == nil {
		t.Fatalf("%+v", got)
	}
}

func TestAFailedDrillWithNoStepReachedHasNoDurationAndNoSize(t *testing.T) {
	f := &fakeDrill{outcome: hostreport.DrillOutcome{State: hostreport.StateCurrent, Drill: &hostreport.Drill{Collected: drilledAt, Result: hostreport.DrillNoSnapshot}}}
	got := drillOf(f)
	if got.Result == nil || *got.Result != hostreport.DrillNoSnapshot || got.DurationMS != nil || got.Bytes != nil || got.SnapshotAgeSeconds != nil {
		t.Fatalf("a figure was invented: %+v", got)
	}
}

func TestADrillThatIsMissingInvalidOrUnavailableShowsNoFigure(t *testing.T) {
	for _, state := range []hostreport.State{hostreport.StateMissing, hostreport.StateInvalid, hostreport.StateUnavailable} {
		got := drillOf(&fakeDrill{outcome: hostreport.DrillOutcome{State: state, Drill: passedDrill()}})
		if got.State != state || got.CollectedAt != nil || got.Result != nil || got.DurationMS != nil || got.Bytes != nil {
			t.Errorf("%s: %+v", state, got)
		}
	}
}

func TestACurrentDrillWithNoContentIsInvalidAndNoSourceIsMissing(t *testing.T) {
	if got := drillOf(&fakeDrill{outcome: hostreport.DrillOutcome{State: hostreport.StateCurrent}}); got.State != hostreport.StateInvalid {
		t.Errorf("%+v", got)
	}
	if got := drillOf(nil); got.State != hostreport.StateMissing {
		t.Errorf("%+v", got)
	}
	if got := New(nil, nil, nil, nil).Report(context.Background(), 1).Host.RestoreDrill; got.State != hostreport.StateMissing {
		t.Errorf("a service built without a drill: %+v", got)
	}
}

func TestTheDrillsReplyHoldsNoTextButItsClosedResultAndNumbers(t *testing.T) {
	got := drillOf(&fakeDrill{outcome: hostreport.DrillOutcome{State: hostreport.StateCurrent, Drill: passedDrill()}})
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"state", "collected_at", "result", "duration_ms", "snapshot_age_seconds", "bytes"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("%s is not in the reply", key)
		}
	}
	if len(fields) != 6 {
		t.Errorf("the reply has more than the documented fields: %s", raw)
	}
	if strings.Contains(string(raw), "/") {
		t.Errorf("a path-like text reached the reply: %s", raw)
	}
}

func TestADrillDoesNotChangeWhatTheHostReportShows(t *testing.T) {
	f := &fakeHost{result: currentReport([2]int64{500, 1000})}
	d := &fakeDrill{outcome: hostreport.DrillOutcome{State: hostreport.StateInvalid}}
	got := New(nil, nil, f, func() time.Time { return noon }).WithRestoreDrill(d).Report(context.Background(), 1).Host
	if got.Report.State != hostreport.StateCurrent || got.UpdateArchives.State != StateMeasured || got.RestoreDrill.State != hostreport.StateInvalid {
		t.Fatalf("%+v", got)
	}
	bad := New(nil, nil, &fakeHost{result: hostreport.Result{State: hostreport.StateInvalid}}, func() time.Time { return noon }).
		WithRestoreDrill(&fakeDrill{outcome: hostreport.DrillOutcome{State: hostreport.StateCurrent, Drill: passedDrill()}}).
		Report(context.Background(), 1).Host
	if bad.Report.State != hostreport.StateInvalid || bad.RestoreDrill.State != hostreport.StateCurrent {
		t.Fatalf("%+v", bad)
	}
}

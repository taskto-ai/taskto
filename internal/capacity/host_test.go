package capacity

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/hostmetrics"
	"taskto.ai/taskto/internal/hostreport"
)

type fakeHost struct {
	result hostreport.Result
	asked  []time.Time
}

func (f *fakeHost) Read(_ context.Context, now time.Time) hostreport.Result {
	f.asked = append(f.asked, now)
	return f.result
}

var collectedAt = time.Date(2026, 12, 10, 11, 50, 0, 0, time.UTC)

func ptr(n int64) *int64 { return &n }

func currentReport(availableOfTotal [2]int64) hostreport.Result {
	return hostreport.Result{State: hostreport.StateCurrent, Report: &hostreport.Report{
		Collected:         collectedAt,
		Archives:          &hostreport.Archives{Count: 3, Bytes: 3000, PartialCount: 1, PartialBytes: 70},
		ArchiveFilesystem: &hostreport.Filesystem{TotalBytes: availableOfTotal[1], AvailableBytes: availableOfTotal[0]},
		DockerImagesBytes: ptr(4186),
	}}
}

func hostOf(result hostreport.Result) (Host, *fakeHost) {
	f := &fakeHost{result: result}
	return New(nil, nil, f, func() time.Time { return noon }).Report(context.Background(), 1).Host, f
}

func TestACurrentHostReportFillsEveryFigureWithItsOwnTime(t *testing.T) {
	got, f := hostOf(currentReport([2]int64{500, 1000}))
	if len(f.asked) != 1 || !f.asked[0].Equal(noon) || f.asked[0].Location() != time.UTC {
		t.Fatalf("asked %v", f.asked)
	}
	if got.Report.State != hostreport.StateCurrent || got.Report.CollectedAt == nil || !got.Report.CollectedAt.Equal(collectedAt) {
		t.Fatalf("%+v", got.Report)
	}
	check := func(name string, fig Figure, bytes int64, count *int64) {
		t.Helper()
		if fig.State != StateMeasured || fig.Bytes == nil || *fig.Bytes != bytes || fig.MeasuredAt == nil || !fig.MeasuredAt.Equal(collectedAt) {
			t.Errorf("%s: %+v", name, fig)
		}
		if (count == nil) != (fig.Count == nil) || (count != nil && *count != *fig.Count) {
			t.Errorf("%s: count %v", name, fig.Count)
		}
	}
	check("archives", got.UpdateArchives, 3000, ptr(3))
	check("unfinished", got.UnfinishedArchives, 70, ptr(1))
	check("total", got.ArchiveFilesystem.Total, 1000, nil)
	check("available", got.ArchiveFilesystem.Available, 500, nil)
	check("images", got.Images, 4186, nil)
	if got.ArchiveFilesystem.LowSpace {
		t.Error("half the space available warned")
	}
	if got.BackupHost.State != StateNotMeasured {
		t.Errorf("the backup host was claimed: %+v", got.BackupHost)
	}
}

func TestTheArchiveFilesystemWarnsAtTenPercentOfItsOwnTotal(t *testing.T) {
	for name, c := range map[string]struct {
		avail, total int64
		low          bool
	}{
		"above":   {101, 1000, false},
		"exactly": {100, 1000, true},
		"below":   {1, 1000, true},
		"none":    {0, 1000, true},
		"large":   {math.MaxInt64 / 20, math.MaxInt64 / 2, true},
		"largest": {1<<53 - 1, 1<<53 - 1, false},
	} {
		got, _ := hostOf(currentReport([2]int64{c.avail, c.total}))
		if got.ArchiveFilesystem.LowSpace != c.low {
			t.Errorf("%s: low_space %v", name, got.ArchiveFilesystem.LowSpace)
		}
	}
}

func TestTheArchiveWarningIgnoresTheDataFilesystem(t *testing.T) {
	d := fakeDisk(func(context.Context) (hostmetrics.Disk, error) {
		return hostmetrics.Disk{TotalBytes: 1000, UsedBytes: 995, FreeBytes: 5, AvailableBytes: 5, HasAvailable: true}, nil
	})
	f := &fakeHost{result: currentReport([2]int64{900, 1000})}
	got := New(d, nil, f, nil).Report(context.Background(), 1)
	if !got.Filesystem.LowSpace || got.Host.ArchiveFilesystem.LowSpace {
		t.Fatalf("data %v, archives %v", got.Filesystem.LowSpace, got.Host.ArchiveFilesystem.LowSpace)
	}
}

func TestAStaleReportIsLabelledStaleWithItsTimeAndNeverWarns(t *testing.T) {
	r := currentReport([2]int64{1, 1000})
	r.State = hostreport.StateStale
	got, _ := hostOf(r)
	if got.Report.State != hostreport.StateStale || got.Report.CollectedAt == nil || !got.Report.CollectedAt.Equal(collectedAt) {
		t.Fatalf("%+v", got.Report)
	}
	for name, fig := range map[string]Figure{"archives": got.UpdateArchives, "unfinished": got.UnfinishedArchives, "total": got.ArchiveFilesystem.Total, "available": got.ArchiveFilesystem.Available, "images": got.Images} {
		if fig.State != StateStale || fig.Bytes == nil || fig.MeasuredAt == nil || !fig.MeasuredAt.Equal(collectedAt) {
			t.Errorf("%s: an old value that is not marked old: %+v", name, fig)
		}
	}
	if got.ArchiveFilesystem.LowSpace {
		t.Error("an old value raised a warning as if it were current")
	}
}

func TestMissingInvalidAndUnavailableReportsAreThreeDifferentThings(t *testing.T) {
	for name, c := range map[string]struct {
		in      hostreport.Result
		state   hostreport.State
		figures State
	}{
		"missing":                   {hostreport.Result{State: hostreport.StateMissing}, hostreport.StateMissing, StateNotMeasured},
		"invalid":                   {hostreport.Result{State: hostreport.StateInvalid}, hostreport.StateInvalid, StateUnavailable},
		"unavailable":               {hostreport.Result{State: hostreport.StateUnavailable}, hostreport.StateUnavailable, StateUnavailable},
		"a state that is not known": {hostreport.Result{State: "weird"}, hostreport.StateUnavailable, StateUnavailable},
		"current without a report":  {hostreport.Result{State: hostreport.StateCurrent}, hostreport.StateInvalid, StateUnavailable},
		"stale without a report":    {hostreport.Result{State: hostreport.StateStale}, hostreport.StateInvalid, StateUnavailable},
	} {
		got, _ := hostOf(c.in)
		if got.Report.State != c.state || got.Report.CollectedAt != nil {
			t.Errorf("%s: %+v", name, got.Report)
		}
		for fname, fig := range map[string]Figure{"archives": got.UpdateArchives, "unfinished": got.UnfinishedArchives, "total": got.ArchiveFilesystem.Total, "available": got.ArchiveFilesystem.Available, "images": got.Images} {
			if fig.State != c.figures || fig.Bytes != nil || fig.Count != nil || fig.MeasuredAt != nil {
				t.Errorf("%s: %s %+v", name, fname, fig)
			}
		}
		if got.ArchiveFilesystem.LowSpace || got.BackupHost.State != StateNotMeasured {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestPartsAReportLeftOutAreUnavailableAndNeverZero(t *testing.T) {
	got, _ := hostOf(hostreport.Result{State: hostreport.StateCurrent, Report: &hostreport.Report{Collected: collectedAt}})
	if got.Report.State != hostreport.StateCurrent {
		t.Fatalf("%+v", got.Report)
	}
	for name, fig := range map[string]Figure{"archives": got.UpdateArchives, "unfinished": got.UnfinishedArchives, "total": got.ArchiveFilesystem.Total, "available": got.ArchiveFilesystem.Available, "images": got.Images} {
		if fig.State != StateUnavailable || fig.Bytes != nil || fig.Count != nil {
			t.Errorf("%s: %+v", name, fig)
		}
	}
}

func TestWithoutAHostSourceEveryHostFigureIsNotMeasured(t *testing.T) {
	got := New(nil, nil, nil, nil).Report(context.Background(), 1).Host
	if got.Report.State != hostreport.StateMissing {
		t.Fatalf("%+v", got.Report)
	}
	for name, fig := range map[string]Figure{"archives": got.UpdateArchives, "unfinished": got.UnfinishedArchives, "total": got.ArchiveFilesystem.Total, "available": got.ArchiveFilesystem.Available, "images": got.Images, "backup": got.BackupHost} {
		if fig.State != StateNotMeasured || fig.Bytes != nil || fig.Count != nil || fig.MeasuredAt != nil {
			t.Errorf("%s: %+v", name, fig)
		}
	}
}

func TestTheHostReplyCarriesOnlyTypedFiguresAndNoText(t *testing.T) {
	got, _ := hostOf(currentReport([2]int64{500, 1000}))
	body, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]any
	if err := json.Unmarshal(body, &tree); err != nil {
		t.Fatal(err)
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, child := range v {
				walk(path+"."+k, child)
			}
		case string:
			allowed := map[string]bool{
				"current": true, "measured": true, "not_measured": true, "missing": true,
			}
			if !allowed[v] && !strings.HasSuffix(path, "collected_at") && !strings.HasSuffix(path, "measured_at") {
				t.Errorf("text at %s: %q", path, v)
			}
		}
	}
	walk("host", tree)
}

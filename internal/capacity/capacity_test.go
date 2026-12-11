package capacity

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"taskto.ai/taskto/internal/hostmetrics"
	"taskto.ai/taskto/internal/quota"
)

type fakeTotals struct {
	totals quota.Totals
	asked  []int64
	after  func()
}

func (f *fakeTotals) WorkspaceTotals(_ context.Context, ws int64) quota.Totals {
	f.asked = append(f.asked, ws)
	if f.after != nil {
		f.after()
	}
	return f.totals
}

type fakeDisk func(context.Context) (hostmetrics.Disk, error)

func (f fakeDisk) Disk(ctx context.Context) (hostmetrics.Disk, error) { return f(ctx) }

var noon = time.Date(2026, 12, 10, 12, 0, 0, 0, time.FixedZone("far", 5*3600))

func TestEachCategoryOfTheLibraryIsUnavailableOnItsOwnFailure(t *testing.T) {
	boom := errors.New("boom")
	type states struct{ versioned, unversioned, photos, total State }
	for name, c := range map[string]struct {
		totals quota.Totals
		want   states
	}{
		"all counted":        {quota.Totals{Versioned: 1, Unversioned: 2, Attachments: 3}, states{StateMeasured, StateMeasured, StateMeasured, StateMeasured}},
		"versioned fails":    {quota.Totals{Unversioned: 2, Attachments: 3, VersionedErr: boom}, states{StateUnavailable, StateMeasured, StateMeasured, StateUnavailable}},
		"unversioned fails":  {quota.Totals{Versioned: 1, Attachments: 3, UnversionedErr: boom}, states{StateMeasured, StateUnavailable, StateMeasured, StateUnavailable}},
		"photos fail":        {quota.Totals{Versioned: 1, Unversioned: 2, AttachmentsErr: boom}, states{StateMeasured, StateMeasured, StateUnavailable, StateUnavailable}},
		"all fail":           {quota.Totals{VersionedErr: boom, UnversionedErr: boom, AttachmentsErr: boom}, states{StateUnavailable, StateUnavailable, StateUnavailable, StateUnavailable}},
		"a total too large":  {quota.Totals{Versioned: math.MaxInt64, Unversioned: 1}, states{StateMeasured, StateMeasured, StateMeasured, StateUnavailable}},
		"a negative counter": {quota.Totals{Versioned: -1, Unversioned: 1}, states{StateUnavailable, StateMeasured, StateMeasured, StateUnavailable}},
	} {
		files := &fakeTotals{totals: c.totals}
		got := New(nil, files, nil, func() time.Time { return noon }).Report(context.Background(), 7).Library
		have := states{got.Versioned.State, got.Unversioned.State, got.Photos.State, got.Total.State}
		if have != c.want {
			t.Errorf("%s: %+v", name, got)
		}
		for _, f := range []Figure{got.Versioned, got.Unversioned, got.Photos, got.Total} {
			if (f.State == StateMeasured) != (f.Bytes != nil && f.MeasuredAt != nil) {
				t.Errorf("%s: figure %+v", name, f)
			}
			if f.Bytes != nil && *f.Bytes < 0 {
				t.Errorf("%s: a negative figure was published as measured: %+v", name, f)
			}
		}
		if len(files.asked) != 1 || files.asked[0] != 7 {
			t.Errorf("%s: asked for %v", name, files.asked)
		}
	}
}

func TestACanceledRequestPublishesNoFigureOfTheLibrary(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	files := &fakeTotals{totals: quota.Totals{Versioned: 1, Unversioned: 2, Attachments: 3}, after: cancel}
	got := New(nil, files, nil, nil).Report(ctx, 1).Library
	for _, f := range []Figure{got.Versioned, got.Unversioned, got.Photos, got.Total} {
		if f.State != StateUnavailable {
			t.Fatalf("a figure of a canceled request: %+v", got)
		}
	}
}

func TestADiskThatFailsWithOtherwiseValidFiguresHasNoFigureAtAll(t *testing.T) {
	d := fakeDisk(func(context.Context) (hostmetrics.Disk, error) {
		return hostmetrics.Disk{TotalBytes: 1000, UsedBytes: 600, FreeBytes: 400, AvailableBytes: 300, HasAvailable: true}, errors.New("read failed")
	})
	got := New(d, nil, nil, nil).Report(context.Background(), 1).Filesystem
	for name, f := range map[string]Figure{"total": got.Total, "used": got.Used, "free": got.Free, "available": got.Available} {
		if f.State != StateUnavailable || f.Bytes != nil || f.MeasuredAt != nil {
			t.Errorf("%s: %+v", name, f)
		}
	}
	if got.LowSpace {
		t.Error("warned on a disk that was not measured")
	}
}

func TestTheMeasurementTimeIsTheServersClockInUTC(t *testing.T) {
	d := fakeDisk(func(context.Context) (hostmetrics.Disk, error) {
		return hostmetrics.Disk{TotalBytes: 10, UsedBytes: 5, FreeBytes: 5, AvailableBytes: 5, HasAvailable: true}, nil
	})
	got := New(d, nil, nil, func() time.Time { return noon }).Report(context.Background(), 1).Filesystem.Total
	if got.MeasuredAt == nil || !got.MeasuredAt.Equal(noon) || got.MeasuredAt.Location() != time.UTC {
		t.Fatalf("%+v", got)
	}
}

func TestTheWarningLineIsTenPercentOfTheTotalForAnySize(t *testing.T) {
	for _, c := range []struct {
		avail, total uint64
		low          bool
	}{
		{0, 1, true}, {1, 10, true}, {2, 10, false}, {3, 39, true}, {4, 39, false}, {4, 40, true}, {5, 40, false},
		{math.MaxInt64 / 10, math.MaxInt64, true}, {math.MaxInt64/10 + 1, math.MaxInt64, false},
	} {
		if got := atOrBelowPercent(c.avail, c.total, WarningPercent); got != c.low {
			t.Errorf("%d of %d: %v", c.avail, c.total, got)
		}
	}
}

func TestTheDiskIsReadWithALimitedWait(t *testing.T) {
	var limit time.Duration
	d := fakeDisk(func(ctx context.Context) (hostmetrics.Disk, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Error("no deadline")
		}
		limit = time.Until(deadline)
		return hostmetrics.Disk{}, context.DeadlineExceeded
	})
	got := New(d, nil, nil, nil).Report(context.Background(), 1).Filesystem
	if got.Total.State != StateUnavailable || limit <= 0 || limit > readLimit {
		t.Fatalf("%+v within %v", got, limit)
	}
}

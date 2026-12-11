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
}

func (f *fakeTotals) WorkspaceTotals(_ context.Context, ws int64) quota.Totals {
	f.asked = append(f.asked, ws)
	return f.totals
}

type fakeDisk func(context.Context) (hostmetrics.Disk, error)

func (f fakeDisk) Disk(ctx context.Context) (hostmetrics.Disk, error) { return f(ctx) }

var noon = time.Date(2026, 12, 10, 12, 0, 0, 0, time.FixedZone("far", 5*3600))

func TestEachCategoryOfTheLibraryIsUnavailableOnItsOwnFailure(t *testing.T) {
	boom := errors.New("boom")
	for name, c := range map[string]struct {
		totals                   quota.Totals
		versioned, photos, total State
	}{
		"all counted":     {quota.Totals{Versioned: 1, Unversioned: 2, Attachments: 3}, StateMeasured, StateMeasured, StateMeasured},
		"documents fail":  {quota.Totals{Attachments: 3, KnowledgeErr: boom}, StateUnavailable, StateMeasured, StateUnavailable},
		"photos fail":     {quota.Totals{Versioned: 1, AttachmentsErr: boom}, StateMeasured, StateUnavailable, StateUnavailable},
		"both fail":       {quota.Totals{KnowledgeErr: boom, AttachmentsErr: boom}, StateUnavailable, StateUnavailable, StateUnavailable},
		"a sum too large": {quota.Totals{Versioned: math.MaxInt64, Unversioned: 1}, StateMeasured, StateMeasured, StateUnavailable},
	} {
		files := &fakeTotals{totals: c.totals}
		got := New(nil, files, func() time.Time { return noon }).Report(context.Background(), 7).Library
		if got.Versioned.State != c.versioned || got.Photos.State != c.photos || got.Total.State != c.total {
			t.Errorf("%s: %+v", name, got)
		}
		for _, f := range []Figure{got.Versioned, got.Unversioned, got.Photos, got.Total} {
			if (f.State == StateMeasured) != (f.Bytes != nil && f.MeasuredAt != nil) {
				t.Errorf("%s: figure %+v", name, f)
			}
		}
		if len(files.asked) != 1 || files.asked[0] != 7 {
			t.Errorf("%s: asked for %v", name, files.asked)
		}
	}
}

func TestTheMeasurementTimeIsTheServersClockInUTC(t *testing.T) {
	d := fakeDisk(func(context.Context) (hostmetrics.Disk, error) {
		return hostmetrics.Disk{TotalBytes: 10, UsedBytes: 5, FreeBytes: 5, AvailableBytes: 5, HasAvailable: true}, nil
	})
	got := New(d, nil, func() time.Time { return noon }).Report(context.Background(), 1).Filesystem.Total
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
	got := New(d, nil, nil).Report(context.Background(), 1).Filesystem
	if got.Total.State != StateUnavailable || limit <= 0 || limit > readLimit {
		t.Fatalf("%+v within %v", got, limit)
	}
}

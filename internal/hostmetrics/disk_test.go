package hostmetrics

import (
	"context"
	"errors"
	"math"
	"testing"
)

func TestAvailableSpaceIsWhatTheServerMayUseNotWhatIsFree(t *testing.T) {
	d, err := diskOf(1000, 300, 120, 4096)
	if err != nil {
		t.Fatal(err)
	}
	want := Disk{TotalBytes: 1000 * 4096, UsedBytes: 700 * 4096, FreeBytes: 300 * 4096, AvailableBytes: 120 * 4096, HasAvailable: true}
	if d != want {
		t.Fatalf("disk %+v, want %+v", d, want)
	}
}

func TestAnAvailableSpaceLargerThanTheFreeSpaceIsNotKnown(t *testing.T) {
	d, err := diskOf(1000, 300, 301, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if d.HasAvailable || d.AvailableBytes != 0 || d.UsedBytes != 700*4096 {
		t.Fatalf("disk %+v", d)
	}
}

func TestADiskThatCannotBeCountedIsRefused(t *testing.T) {
	for name, c := range map[string][4]uint64{
		"no blocks":         {0, 0, 0, 4096},
		"no block size":     {10, 5, 5, 0},
		"more free":         {10, 11, 5, 4096},
		"too many bytes":    {math.MaxInt64/4096 + 1, 0, 0, 4096},
		"overflowing sizes": {math.MaxUint64, 0, 0, 2},
	} {
		if _, err := diskOf(c[0], c[1], c[2], c[3]); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: error %v", name, err)
		}
	}
}

func TestTheSamplerReadsTheDiskWithoutStarting(t *testing.T) {
	var nilSampler *Sampler
	if _, err := nilSampler.Disk(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("nil sampler: %v", err)
	}
	if _, err := New(Options{}).Disk(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("no directory: %v", err)
	}
	want := Disk{TotalBytes: 100, FreeBytes: 40, AvailableBytes: 30, UsedBytes: 60, HasAvailable: true}
	s := New(Options{Dir: "data", Disk: func(dir string) (Disk, error) {
		if dir != "data" {
			t.Errorf("read %q", dir)
		}
		return want, nil
	}})
	got, err := s.Disk(context.Background())
	if err != nil || got != want {
		t.Fatalf("disk %+v, %v", got, err)
	}
	if s.Active() {
		t.Fatal("reading the disk started the sampler")
	}
}

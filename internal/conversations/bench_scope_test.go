package conversations

import (
	"flag"
	"os"
	"testing"
	"time"
)

func TestPercentileIsTheNearestRank(t *testing.T) {
	ms := func(n ...int) []time.Duration {
		out := make([]time.Duration, len(n))
		for i, v := range n {
			out[i] = time.Duration(v) * time.Millisecond
		}
		return out
	}
	hundred := make([]int, 100)
	for i := range hundred {
		hundred[i] = i + 1
	}
	for _, tc := range []struct {
		name   string
		sorted []time.Duration
		p      float64
		want   time.Duration
	}{
		{"empty", nil, 50, 0},
		{"one value", ms(7), 99, 7 * time.Millisecond},
		{"median of four", ms(1, 2, 3, 4), 50, 2 * time.Millisecond},
		{"median of five", ms(1, 2, 3, 4, 5), 50, 3 * time.Millisecond},
		{"p99 of a hundred", ms(hundred...), 99, 99 * time.Millisecond},
		{"p100 is the largest", ms(1, 2, 3), 100, 3 * time.Millisecond},
		{"p0 is the smallest", ms(1, 2, 3), 0, time.Millisecond},
		{"p99 of ten is the largest", ms(1, 2, 3, 4, 5, 6, 7, 8, 9, 10), 99, 10 * time.Millisecond},
	} {
		if got := benchPercentile(tc.sorted, tc.p); got != tc.want {
			t.Errorf("%s: percentile(%v, %v) = %v, want %v", tc.name, tc.sorted, tc.p, got, tc.want)
		}
	}
}

func TestTheBenchmarksLeaveNothingOutsideTheirTempDir(t *testing.T) {
	f := flag.Lookup("test.benchtime")
	if f == nil {
		t.Skip("the test binary has no benchtime flag")
	}
	previous := f.Value.String()
	if err := f.Value.Set("1x"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Value.Set(previous) })
	sizes, messages := benchSizes, benchMessages
	benchSizes, benchMessages = []int{100}, []int{10}
	t.Cleanup(func() { benchSizes, benchMessages = sizes, messages })
	cwd, tmp := t.TempDir(), t.TempDir()
	t.Chdir(cwd)
	t.Setenv("TMPDIR", tmp)
	for name, bm := range map[string]struct {
		fn     func(*testing.B)
		leaves int64
	}{
		"list":       {BenchmarkList, 2},
		"append":     {BenchmarkAppend, 2},
		"transcript": {BenchmarkTranscript, 1},
	} {
		benchLeaves.Store(0)
		testing.Benchmark(bm.fn)
		if got := benchLeaves.Load(); got != bm.leaves {
			t.Fatalf("Benchmark %s completed %d of its %d sub-benchmarks", name, got, bm.leaves)
		}
	}
	for _, dir := range []string{cwd, tmp} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			t.Errorf("the benchmarks left %s in %s", e.Name(), dir)
		}
	}
}

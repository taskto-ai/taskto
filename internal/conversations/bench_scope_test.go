package conversations

import (
	"flag"
	"os"
	"testing"
)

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
	for name, fn := range map[string]func(*testing.B){"list": BenchmarkList, "append": BenchmarkAppend, "transcript": BenchmarkTranscript} {
		if testing.Benchmark(fn).N == 0 {
			t.Fatalf("Benchmark %s did not run", name)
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

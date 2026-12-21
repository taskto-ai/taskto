package search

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
	ladders, builds, base := ladder, buildLadder, benchBaseFiles
	ladder, buildLadder, benchBaseFiles = ladder[:1], buildLadder[:1], 20
	t.Cleanup(func() { ladder, buildLadder, benchBaseFiles = ladders, builds, base })
	cwd, tmp := t.TempDir(), t.TempDir()
	t.Chdir(cwd)
	t.Setenv("TMPDIR", tmp)
	benchmarks := map[string]func(*testing.B){
		"full text": BenchmarkFullText, "nearest": BenchmarkNearest, "index build": BenchmarkIndexBuild, "catch up": BenchmarkCatchUp,
	}
	for name, fn := range benchmarks {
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

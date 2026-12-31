package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const fakeRaceTests = `#!/bin/sh
case "$*" in
"-test.timeout=7m -test.run=^TestA") first ;;
"-test.timeout=7m -test.skip=^TestA") second ;;
*) echo "unexpected arguments: $*"; exit 9 ;;
esac
`

func buildRaceTests(t *testing.T) string {
	t.Helper()
	runner := filepath.Join(t.TempDir(), "race-tests")
	build := exec.Command("go", "build", "-o", runner, filepath.Join("..", "..", ".github", "scripts", "race-tests.go"))
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building race-tests.go: %v\n%s", err, out)
	}
	return runner
}

func runRaceTests(t *testing.T, runner, first, second string) (string, string, bool) {
	t.Helper()
	dir := t.TempDir()
	program := filepath.Join(dir, "fake.test")
	noise := "noise() { i=0; while [ $i -lt 300 ]; do echo \"2026/12/31 INFO noise $1 $i\"; i=$((i+1)); done; }\n"
	script := strings.Replace(fakeRaceTests, "\n", "\n"+noise+"first() {\n"+first+"\n}\nsecond() {\n"+second+"\n}\n", 1)
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(runner, "-split", "^TestA", "-timeout", "7m", program, dir).CombinedOutput()
	if failed := new(exec.ExitError); err != nil && !errors.As(err, &failed) {
		t.Fatal(err)
	}
	log, summary, found := strings.Cut(string(out), "==================== summary")
	if !found {
		t.Fatalf("no summary in:\n%s", out)
	}
	return log, summary, err == nil
}

func TestEachRaceProcessLeavesOutTheTestsOfTheOnesBeforeIt(t *testing.T) {
	t.Parallel()
	runner := buildRaceTests(t)
	dir := t.TempDir()
	program := filepath.Join(dir, "fake.test")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho \"ran $*\"\necho PASS\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(runner, "-split", "^TestA[A-R]", "-split", "^TestA", "-timeout", "7m", program, dir).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		"ran -test.timeout=7m -test.run=^TestA[A-R]\n",
		"ran -test.timeout=7m -test.run=^TestA -test.skip=^TestA[A-R]\n",
		"ran -test.timeout=7m -test.skip=^TestA[A-R]|^TestA\n",
		"tests matching ^TestA[A-R]: passed\nother tests matching ^TestA: passed\nevery other test: passed\n",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the output doesn't have %q:\n%s", want, out)
		}
	}
	for _, args := range [][]string{{program, dir}, {"-split", "", program, dir}} {
		if out, err := exec.Command(runner, args...).CombinedOutput(); err == nil {
			t.Errorf("%q ran:\n%s", args, out)
		}
	}
}

func TestTheRaceJobsEndWithTheFailedTestsAndTheDataRaces(t *testing.T) {
	t.Parallel()
	runner := buildRaceTests(t)
	const healthy = "noise ok; echo PASS"
	const race = `echo "=================="
echo "WARNING: DATA RACE"
echo "Read at 0x01 by goroutine 7:"
echo "      /src/shared.go:12 +0x1"
echo "=================="`
	for _, tc := range []struct {
		name, first, second string
		passed              bool
		want, not           []string
	}{
		{
			name: "both pass", first: healthy, second: healthy, passed: true,
			want: []string{"tests matching ^TestA: passed", "every other test: passed", "data races: 0"},
			not:  []string{"failed: "},
		},
		{
			name:   "a failed test and its subtest",
			first:  `noise a; echo "--- FAIL: TestAlpha (0.01s)"; echo "    --- FAIL: TestAlpha/inner (0.00s)"; echo "2026/12/31 INFO between"; echo "        alpha_test.go:9: wrong"; noise b; echo FAIL; exit 1`,
			second: healthy,
			want:   []string{"===== FAIL: TestAlpha (0.01s) =====\n    --- FAIL: TestAlpha/inner (0.00s)\n        alpha_test.go:9: wrong\n", "failed: TestAlpha (0.01s)", "tests matching ^TestA: exit status 1"},
			not:    []string{"INFO"},
		},
		{
			name:   "a data race after a failed test",
			first:  healthy,
			second: `echo "--- FAIL: TestBeta (0.01s)"; echo "    beta_test.go:3: wrong"` + "\n" + race + "\nnoise c; echo FAIL; exit 1",
			want: []string{
				"===== FAIL: TestBeta (0.01s) =====\n    beta_test.go:3: wrong\n\n",
				"data race 1 of 1, every other test =====\nWARNING: DATA RACE\nRead at 0x01 by goroutine 7:\n      /src/shared.go:12 +0x1\n", "data races: 1",
			},
		},
		{
			name: "a data race outside every test", first: race + "\necho PASS; exit 66", second: healthy,
			want: []string{"/src/shared.go:12", "data races: 1", "tests matching ^TestA: exit status 66"},
		},
		{
			name: "a time limit", first: healthy,
			second: `noise d; echo "panic: test timed out after 7m0s"; printf '\trunning tests:\n\t\tTestSlow (6m59s)\n\ngoroutine 1 [running]:\n'; noise e; exit 2`,
			want:   []string{"panic: test timed out after 7m0s\n\trunning tests:\n\t\tTestSlow (6m59s)\n", "more lines are in the log above", "failed: every other test: stopped before its tests ended: panic: test timed out after 7m0s, TestSlow (6m59s)"},
			not:    []string{"INFO noise d"},
		},
		{
			name: "a process that ends without a word", first: `noise f; kill -9 $$`, second: healthy,
			want: []string{"tests matching ^TestA: stopped before its tests ended: signal: killed =====", "INFO noise f 299"},
			not:  []string{"INFO noise f 200\n"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			log, summary, passed := runRaceTests(t, runner, tc.first, tc.second)
			if passed != tc.passed {
				t.Errorf("passed = %v, want %v", passed, tc.passed)
			}
			for _, want := range tc.want {
				if !strings.Contains(summary, want) {
					t.Errorf("the summary doesn't have %q:\n%s", want, summary)
				}
			}
			for _, not := range tc.not {
				if strings.Contains(summary, not) {
					t.Errorf("the summary has %q:\n%s", not, summary)
				}
			}
			if !strings.Contains(log, "INFO noise") {
				t.Error("the log of the processes isn't passed on")
			}
		})
	}
}

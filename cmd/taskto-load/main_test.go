package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/loadtest"
)

func TestSearchOnlyFlagsAreRefusedWithoutSearch(t *testing.T) {
	for _, args := range [][]string{{"-large"}, {"-search-catchup=50"}, {"-large", "-search-catchup=50"}, {"-search-rungs=1000"}} {
		err := run(args)
		if err == nil || !strings.Contains(err.Error(), "only for -search") {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestSearchCatchUpIsBoundedWithSearch(t *testing.T) {
	err := run([]string{"-search", "-search-catchup=100001"})
	if err == nil || !strings.Contains(err.Error(), "-search-catchup") {
		t.Fatalf("%v", err)
	}
}

func TestSearchRungsAreCheckedBeforeAnythingStarts(t *testing.T) {
	for args, want := range map[string]string{
		"-search-rungs=abc":      "-search-rungs",
		"-search-rungs=1000,0":   "-search-rungs",
		"-search-rungs=50":       "first rung",
		"-search-rungs=2000,900": "rise",
	} {
		err := run([]string{"-search", args})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", args, err)
		}
	}
	err := run([]string{"-search", "-large", "-search-rungs=1000"})
	if err == nil || !strings.Contains(err.Error(), "the ladder twice") {
		t.Errorf("-large with -search-rungs: %v", err)
	}
}

func TestParseRungs(t *testing.T) {
	got, err := parseRungs("1000, 5000")
	if err != nil || !slices.Equal(got, []int{1000, 5000}) {
		t.Fatalf("%v %v", got, err)
	}
}

func TestTheSmokeLimitsFileIsValid(t *testing.T) {
	limits, err := loadtest.ReadLimits("smoke-limits.json")
	if err != nil {
		t.Fatal(err)
	}
	if !limits.Provisional {
		t.Error("the smoke limits are provisional until the first nightly runs set them")
	}
	if !limits.RequireStreams {
		t.Error("the smoke limits no longer require the streams check")
	}
	if !slices.Equal(limits.RequiredRestarts, []string{"term", "kill"}) {
		t.Errorf("the smoke limits require restarts %v, want term and kill", limits.RequiredRestarts)
	}
	for _, name := range []string{"documents_mix", "chat", "search_ladder"} {
		if !slices.Contains(limits.RequiredScenarios, name) {
			t.Errorf("the smoke limits do not require %s", name)
		}
	}
}

func writeJSON(t *testing.T, name string, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCheckPassesAndFailsOnTheResultsFile(t *testing.T) {
	rate := 0.5
	limits := writeJSON(t, "limits.json", loadtest.Limits{
		Format: loadtest.LimitsFormat, RequiredScenarios: []string{"documents_mix"}, RequiredRestarts: []string{"term"}, MaxErrorRate: &rate,
		MaxP99US: map[string]int64{"documents_mix/read": 1000},
	})
	results := func(p99 int64, violations int64) string {
		return writeJSON(t, "results.json", loadtest.Results{
			Format: loadtest.ResultsFormat, Server: loadtest.ServerResult{Started: true},
			Isolation: loadtest.IsolationResult{Attempts: 4, Denied: 4, Violations: violations},
			Scenarios: []loadtest.ScenarioResult{{Name: "documents_mix", Levels: []loadtest.LevelResult{
				{Clients: 1, Ops: map[string]loadtest.OpStats{"read": {Count: 10, P99US: p99}}},
			}}},
		})
	}
	if err := run([]string{"check", "-limits", limits, "-results", results(900, 0)}); err != nil {
		t.Fatalf("a run inside the limits: %v", err)
	}
	if err := run([]string{"check", "-limits", limits, "-results", results(1100, 0)}); err == nil || !strings.Contains(err.Error(), "1 limits broken") {
		t.Fatalf("a slow run: %v", err)
	}
	if err := run([]string{"check", "-limits", limits, "-results", results(900, 1)}); err == nil {
		t.Fatal("a probe that succeeded passed")
	}
	if err := run([]string{"check", "-limits", limits, "-results", filepath.Join(t.TempDir(), "none.json")}); err == nil {
		t.Fatal("a missing results file passed")
	}
	if err := run([]string{"check", "-limits", filepath.Join(t.TempDir(), "none.json"), "-results", results(900, 0)}); err == nil {
		t.Fatal("a missing limits file passed")
	}
}

func TestCLICapsRefusesTheSearchLadderAndItsRungs(t *testing.T) {
	for _, args := range [][]string{
		{"-scenario", "cli_caps", "-search"},
		{"-scenario", "cli_caps", "-search", "-search-rungs=1000"},
		{"-scenario", "cli_caps", "-search-rungs=1000"},
	} {
		if err := run(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
}

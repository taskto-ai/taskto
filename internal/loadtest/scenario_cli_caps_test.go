package loadtest

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func capsConfig(mutate func(*Config)) Config {
	profile, _ := LookupProfile("small")
	cfg := Config{Profile: profile, Scenario: ScenarioCLICaps, DisposableHost: true, AgentEntry: "/agent/index.js"}
	mutate(&cfg)
	return cfg
}

func TestCLICapsNeedsWhatItRunsOn(t *testing.T) {
	smoke, _ := LookupProfile("smoke")
	for name, cfg := range map[string]Config{
		"a target":            capsConfig(func(c *Config) { c.URL = "http://127.0.0.1:1" }),
		"no agent":            capsConfig(func(c *Config) { c.AgentEntry = "" }),
		"too few users":       capsConfig(func(c *Config) { c.Profile = smoke }),
		"its own worker flag": capsConfig(func(c *Config) { c.ServerFlags = []string{"-cli-workers=container"} }),
		"its own agent flag":  capsConfig(func(c *Config) { c.ServerFlags = []string{"-agent"} }),
		"another scenario":    capsConfig(func(c *Config) { c.Scenario = "other" }),
	} {
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := capsConfig(func(*Config) {}).Validate(); err != nil {
		t.Fatal(err)
	}
	documents := capsConfig(func(c *Config) { c.Scenario = ScenarioDocuments })
	if err := documents.Validate(); err == nil {
		t.Fatal("the disposable-host flag was accepted for the documents scenario")
	}
}

func TestCLICapsWithoutDisposableHostStartsNothing(t *testing.T) {
	cfg := capsConfig(func(c *Config) { c.DisposableHost, c.AgentEntry, c.Bin = false, "", "/does/not/exist" })
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	results, err := Run(context.Background(), cfg, &log)
	if results != nil || err != nil {
		t.Fatalf("results %v, err %v", results, err)
	}
	if !strings.Contains(log.String(), "skipping cli_caps") || !strings.Contains(log.String(), "-disposable-host") {
		t.Fatalf("log %q", log.String())
	}
}

func TestCLICapsServerFlagsAreRecordedByNameOnly(t *testing.T) {
	cfg := capsConfig(func(c *Config) { c.ServerFlags = []string{"-unsafe-privileged-agents"} })
	flags := cfg.cliCapsServerFlags()
	if len(cfg.ServerFlags) != 1 {
		t.Fatal("the scenario's flags were added to the caller's list")
	}
	names := serverSettings(flags)
	for _, want := range []string{"-agent", "-agent-entry", "-cli-workers", "-unsafe-privileged-agents"} {
		found := false
		for _, name := range names {
			found = found || name == want
		}
		if !found {
			t.Errorf("%s is not in %v", want, names)
		}
	}
	for _, name := range names {
		if strings.ContainsAny(name, "/=") {
			t.Errorf("a value reached the settings: %q", name)
		}
	}
}

func TestReadGaugeTakesThePeakOfEveryTurn(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"peak-1-1": "3 1", "peak-2-1": "8 3", "peak-3-1": "5 2", "run-aa-1": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	running, perAccount, err := readGauge(dir)
	if err != nil || running != 8 || perAccount != 3 {
		t.Fatalf("running %d, per account %d, err %v", running, perAccount, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "peak-4-1"), []byte("many"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readGauge(dir); err == nil {
		t.Fatal("a malformed gauge file was accepted")
	}
}

func TestCLICapsResultFailsWhenTheCapsBreakOrAreNeverReached(t *testing.T) {
	good := CLICapsResult{Turns: 80, Accepted: 78, Refused: 2, Completed: 78, PeakRunning: 8, PeakPerAccount: 3, MaxRunning: 8, MaxPerAccount: 3}
	if err := good.Err(); err != nil {
		t.Fatal(err)
	}
	failed := good
	failed.Failed, failed.Completed = 1, 77
	if err := failed.Err(); err != nil {
		t.Fatalf("a turn that ended with an error in its conversation was called lost: %v", err)
	}
	for name, mutate := range map[string]func(*CLICapsResult){
		"a ninth turn":         func(r *CLICapsResult) { r.PeakRunning = 9 },
		"a fourth on one user": func(r *CLICapsResult) { r.PeakPerAccount = 4 },
		"a lost turn":          func(r *CLICapsResult) { r.Lost, r.Completed = 1, 77 },
		"a turn not counted":   func(r *CLICapsResult) { r.Refused = 1 },
		"caps never reached":   func(r *CLICapsResult) { r.PeakRunning = 5 },
		"nothing completed":    func(r *CLICapsResult) { r.Completed, r.Lost = 0, 78 },
	} {
		r := good
		mutate(&r)
		if r.Err() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCLICapsResultsHoldCountsOnly(t *testing.T) {
	caps := CLICapsResult{Users: 20, Turns: 80, RefusedCodes: map[string]int{CleanCode("bob@example.com refused"): 2}}
	raw, err := json.Marshal(ScenarioResult{Name: ScenarioCLICaps, CLICaps: &caps})
	if err != nil {
		t.Fatal(err)
	}
	for _, free := range []string{"@", "bob", "example"} {
		if strings.Contains(string(raw), free) {
			t.Fatalf("%q reached the results: %s", free, raw)
		}
	}
}

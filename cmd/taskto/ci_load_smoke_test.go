package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestLoadSmokeWorkflowIsNightlyAdvisoryAndReadOnly(t *testing.T) {
	t.Parallel()
	text := readRepoFile(t, ".github/workflows/load-smoke.yml")
	for _, want := range []string{
		"name: Load smoke",
		"  schedule:",
		"  workflow_dispatch:",
		"runs-on: ubuntu-24.04",
		"timeout-minutes:",
		"permissions:\n  contents: read\n",
		"retention-days: 30",
		"make load LOAD_ARGS=",
		"-profile smoke",
		"-chat ",
		"-search ",
		"taskto-load check",
		"cmd/taskto-load/smoke-limits.json",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("load-smoke.yml lacks %q", want)
		}
	}
	for _, banned := range []string{"self-hosted", "issues:", "pull-requests:", "id-token", "secrets.", "contents: write", "gh issue", "gh api"} {
		if strings.Contains(text, banned) {
			t.Errorf("load-smoke.yml contains %q: the smoke run is advisory, reads the repository only and opens nothing", banned)
		}
	}
	for _, trigger := range []string{"pull_request", "pull_request_target", "push", "merge_group", "workflow_run", "issues"} {
		if regexp.MustCompile(`(?m)^  ` + trigger + `:`).MatchString(text) {
			t.Errorf("load-smoke.yml is triggered by %s: it must only be scheduled or started by hand, so it can never block a merge", trigger)
		}
	}
	if got := strings.Count(text, "permissions:"); got != 1 {
		t.Errorf("load-smoke.yml has %d permissions blocks, want the one workflow-level contents: read", got)
	}
}

func TestLoadSmokeWorkflowRunsEveryRestartTheLimitsRequire(t *testing.T) {
	t.Parallel()
	var limits struct {
		RequiredRestarts []string `json:"required_restarts"`
	}
	if err := json.Unmarshal([]byte(readRepoFile(t, "cmd/taskto-load/smoke-limits.json")), &limits); err != nil {
		t.Fatal(err)
	}
	want := "-chat-restart " + strings.Join(limits.RequiredRestarts, ",")
	if len(limits.RequiredRestarts) == 0 || !strings.Contains(readRepoFile(t, ".github/workflows/load-smoke.yml"), want) {
		t.Errorf("load-smoke.yml does not pass %q, so a run could not meet the limits' required restarts", want)
	}
}

func TestLoadSmokeWorkflowRunsTheRestoreScenarioAndChecksItsLimits(t *testing.T) {
	t.Parallel()
	text := readRepoFile(t, ".github/workflows/load-smoke.yml")
	for _, want := range []string{
		"name: Install restic",
		"sha256sum -c -",
		"make load-recovery LOAD_ARGS=",
		"-out bin/load/results-recovery.json",
		"-recovery bin/load/results-recovery.json",
		"bin/load/results-recovery.json\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("load-smoke.yml lacks %q", want)
		}
	}
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	for _, pin := range regexp.MustCompile(`restic_sha=[0-9a-f]{64}`).FindAllString(text, -1) {
		if !strings.Contains(ci, pin) {
			t.Errorf("load-smoke.yml pins %q, which ci.yml does not: bump them together", pin)
		}
	}
	if !strings.Contains(text, "restic/releases/download/v0.19.1/") || !strings.Contains(ci, "restic/releases/download/v0.19.1/") {
		t.Error("load-smoke.yml and ci.yml do not download the same restic version")
	}
	var limits struct {
		Recovery *struct{} `json:"recovery"`
	}
	if err := json.Unmarshal([]byte(readRepoFile(t, "cmd/taskto-load/smoke-limits.json")), &limits); err != nil || limits.Recovery == nil {
		t.Errorf("smoke-limits.json has no recovery bounds: %v", err)
	}
}

func TestLoadSmokeWorkflowPinsEveryActionByCommit(t *testing.T) {
	t.Parallel()
	pinned := regexp.MustCompile(`^\s*-?\s*uses: [\w./-]+@[0-9a-f]{40} # v\d+\.\d+\.\d+$`)
	uses := 0
	for _, line := range strings.Split(readRepoFile(t, ".github/workflows/load-smoke.yml"), "\n") {
		if !strings.Contains(line, "uses:") || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		uses++
		if !pinned.MatchString(line) {
			t.Errorf("an action is not pinned by commit with its tag in the comment: %q", line)
		}
	}
	if uses == 0 {
		t.Error("load-smoke.yml uses no action")
	}
}

func TestLoadSmokeWorkflowUsesTheSameActionPinsAsCI(t *testing.T) {
	t.Parallel()
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	use := regexp.MustCompile(`uses: ([\w./-]+@[0-9a-f]{40} # v\d+\.\d+\.\d+)`)
	for _, m := range use.FindAllStringSubmatch(readRepoFile(t, ".github/workflows/load-smoke.yml"), -1) {
		if !strings.Contains(ci, m[1]) {
			t.Errorf("load-smoke.yml pins %q, which ci.yml does not: bump them together", m[1])
		}
	}
}

func TestNoWorkflowRunsOnASelfHostedRunner(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob(filepath.Join("..", "..", ".github", "workflows", "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows found: %v", err)
	}
	runner := regexp.MustCompile(`(?m)^\s*runs-on:.*self-hosted`)
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if runner.Match(raw) {
			t.Errorf("%s runs on a self-hosted runner: fork pull requests would run there", file)
		}
	}
}

func TestLoadSmokeIsNotPartOfTheGateOrTheReleaseChecks(t *testing.T) {
	t.Parallel()
	for _, file := range []string{".github/workflows/ci.yml", ".github/workflows/release.yml", "deploy/taskto-update.sh"} {
		if strings.Contains(readRepoFile(t, file), "load-smoke") {
			t.Errorf("%s reads the smoke load, which is advisory and must never block a merge, a release or an update", file)
		}
	}
}

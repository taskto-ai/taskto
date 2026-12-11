package main

import (
	"os/exec"
	"strings"
	"testing"
)

func workflowJobLines(t *testing.T, workflow, id string) []string {
	t.Helper()
	lines := strings.Split(readRepoFile(t, workflow), "\n")
	for i, l := range lines {
		if l != "  "+id+":" {
			continue
		}
		var job []string
		for _, l := range lines[i+1:] {
			if l != "" && !strings.HasPrefix(l, "    ") {
				break
			}
			job = append(job, l)
		}
		return job
	}
	t.Fatalf("%s has no job %q", workflow, id)
	return nil
}

func TestGoGateStaysTheRequiredCheckOverEveryGoJob(t *testing.T) {
	t.Parallel()
	const workflow = ".github/workflows/ci.yml"
	has := func(job []string, line string) bool {
		for _, l := range job {
			if l == line {
				return true
			}
		}
		return false
	}
	gate := workflowJobLines(t, workflow, "go-gate")
	for _, want := range []string{
		"    name: Go (test, build)",
		"    needs: [go, go-rest, go-race]",
		"    if: ${{ always() }}",
	} {
		if !has(gate, want) {
			t.Errorf("the go-gate job doesn't have the line %q", want)
		}
	}
	if !has(workflowJobLines(t, workflow, "go"), "    name: Go tests (test, build)") {
		t.Error("the go job isn't named Go tests (test, build)")
	}
	if !has(workflowJobLines(t, workflow, "go-rest"), "    name: Go tests (rest)") {
		t.Error("the go-rest job isn't named Go tests (rest)")
	}
	if !has(workflowJobLines(t, workflow, "go-race"), "      - name: go test -race (CLI accounts)") {
		t.Error("the go-race job doesn't run the CLI accounts race step")
	}
}

func TestGoGateFailsUnlessEveryGoJobSucceeded(t *testing.T) {
	needTools(t, "bash")
	script := workflowStep(t, ".github/workflows/ci.yml", "Every Go job passed")
	results := []string{"success", "failure", "cancelled", "skipped"}
	for _, first := range results {
		for _, second := range results {
			for _, third := range results {
				joined := first + " " + second + " " + third
				cmd := exec.Command("bash", "-e", "-c", script)
				cmd.Env = append(cmd.Environ(), "RESULTS="+joined)
				err := cmd.Run()
				if passed := err == nil; passed != (joined == "success success success") {
					t.Errorf("the gate's step with the results %q passed = %v", joined, passed)
				}
			}
		}
	}
}

func TestTheTwoGoTestJobsSplitThePackagesByOnePattern(t *testing.T) {
	t.Parallel()
	const workflow = ".github/workflows/ci.yml"
	pattern := func(job string) string {
		for _, l := range workflowJobLines(t, workflow, job) {
			if strings.HasPrefix(l, "      SLOW_GO_PACKAGES: ") {
				return l
			}
		}
		t.Fatalf("the %s job has no SLOW_GO_PACKAGES", job)
		return ""
	}
	if pattern("go") != pattern("go-rest") {
		t.Error("the go and go-rest jobs split the packages by different patterns")
	}
	joined := strings.Join(workflowJobLines(t, workflow, "go"), "\n")
	if !strings.Contains(joined, `grep -E "$SLOW_GO_PACKAGES"`) {
		t.Error("the go job doesn't run the packages the pattern matches")
	}
	joined = strings.Join(workflowJobLines(t, workflow, "go-rest"), "\n")
	if !strings.Contains(joined, `grep -vE "$SLOW_GO_PACKAGES"`) {
		t.Error("the go-rest job doesn't run the packages the pattern doesn't match")
	}
}

func TestSupersededMainRunsAreCancelledButNothingAReleaseNeedsIs(t *testing.T) {
	t.Parallel()
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	for _, want := range []string{
		"  group: ci-${{ (github.event_name == 'pull_request' || github.event_name == 'push') && github.ref || github.run_id }}\n",
		"  cancel-in-progress: ${{ github.event_name == 'pull_request' || github.event_name == 'push' }}\n",
	} {
		if !strings.Contains(ci, "\nconcurrency:\n") || !strings.Contains(ci, "\n"+want) {
			t.Errorf("ci.yml doesn't have the line %q", want)
		}
	}
	if strings.Contains(ci, "merge_group' && github.ref") {
		t.Error("ci.yml groups the merge queue's runs by branch, so a queue entry could be cancelled")
	}
	release := readRepoFile(t, ".github/workflows/release.yml")
	if !strings.Contains(release, "head_sha=$GITHUB_SHA&event=push&status=success") {
		t.Error("the release no longer asks for a successful push run of the commit it tags")
	}
	images := readRepoFile(t, ".github/workflows/images.yml")
	if strings.Contains(images, "concurrency:") || strings.Contains(images, "cancel-in-progress") {
		t.Error("the Images workflow cancels runs: a main commit that passed CI could be left without images")
	}
}

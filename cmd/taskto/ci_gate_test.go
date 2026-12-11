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
		"    needs: [changes, go, go-rest, go-race]",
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

func TestGoGateFailsUnlessEveryGoJobSucceededOrNoneWasNeeded(t *testing.T) {
	needTools(t, "bash")
	script := workflowStep(t, ".github/workflows/ci.yml", "Every Go job passed")
	results := []string{"success", "failure", "cancelled", "skipped"}
	for _, changes := range []string{"success", "failure", "cancelled", "skipped"} {
		for _, needed := range []string{"true", "false", ""} {
			for _, first := range results {
				for _, second := range results {
					for _, third := range results {
						joined := first + " " + second + " " + third
						cmd := exec.Command("bash", "-e", "-c", script)
						cmd.Env = append(cmd.Environ(), "CHANGES="+changes, "GO_NEEDED="+needed, "RESULTS="+joined)
						err := cmd.Run()
						want := changes == "success" &&
							(needed == "true" && joined == "success success success" ||
								needed == "false" && joined == "skipped skipped skipped")
						if passed := err == nil; passed != want {
							t.Errorf("the gate's step with changes %q, go needed %q and results %q passed = %v", changes, needed, joined, passed)
						}
					}
				}
			}
		}
	}
}

func TestEveryRequiredCheckStaysAJobThatCanBeSkippedByItsIf(t *testing.T) {
	t.Parallel()
	const workflow = ".github/workflows/ci.yml"
	conditions := map[string]string{
		"go":             "go",
		"go-rest":        "go",
		"go-race":        "go",
		"js":             "web",
		"web-e2e":        "web",
		"agent-it":       "go",
		"cli-isolation":  "go",
		"worker-network": "go",
		"backup-it":      "go",
	}
	for job, half := range conditions {
		lines := workflowJobLines(t, workflow, job)
		want := "    if: ${{ needs.changes.outputs." + half + " == 'true' }}"
		found := false
		for _, l := range lines {
			found = found || l == want
		}
		if !found {
			t.Errorf("the %s job doesn't have the line %q", job, want)
		}
	}
	for _, job := range []string{"lint", "gitleaks"} {
		for _, l := range workflowJobLines(t, workflow, job) {
			if strings.HasPrefix(l, "    if:") {
				t.Errorf("the %s job is skipped by %q, and its check is required", job, l)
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

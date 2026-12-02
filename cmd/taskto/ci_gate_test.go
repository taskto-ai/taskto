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

func TestGoGateStaysTheRequiredCheckOverBothGoJobs(t *testing.T) {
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
		"    needs: [go, go-race]",
		"    if: ${{ always() }}",
	} {
		if !has(gate, want) {
			t.Errorf("the go-gate job doesn't have the line %q", want)
		}
	}
	if !has(workflowJobLines(t, workflow, "go"), "    name: Go tests (test, build)") {
		t.Error("the go job isn't named Go tests (test, build)")
	}
	if !has(workflowJobLines(t, workflow, "go-race"), "      - name: go test -race (CLI accounts)") {
		t.Error("the go-race job doesn't run the CLI accounts race step")
	}
}

func TestGoGateFailsUnlessBothGoJobsSucceeded(t *testing.T) {
	needTools(t, "bash")
	script := workflowStep(t, ".github/workflows/ci.yml", "Both Go jobs passed")
	results := []string{"success", "failure", "cancelled", "skipped"}
	for _, first := range results {
		for _, second := range results {
			joined := first + " " + second
			cmd := exec.Command("bash", "-e", "-c", script)
			cmd.Env = append(cmd.Environ(), "RESULTS="+joined)
			err := cmd.Run()
			if passed := err == nil; passed != (joined == "success success") {
				t.Errorf("the gate's step with the results %q passed = %v", joined, passed)
			}
		}
	}
}

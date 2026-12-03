package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const workflowPath = "../../workflows/pr-size.yml"

func workflowSteps(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatal(err)
	}
	_, steps, ok := strings.Cut(string(raw), "\n    steps:\n")
	if !ok {
		t.Fatal("no steps in the workflow")
	}
	return strings.Split(steps, "\n      - ")
}

func stepIndex(steps []string, needle string) int {
	for i, step := range steps {
		if strings.Contains(step, needle) {
			return i
		}
	}
	return -1
}

func guardCommand(t *testing.T, steps []string) string {
	t.Helper()
	i := stepIndex(steps, "name: The counter is main's")
	if i < 0 {
		t.Fatal("the workflow has no step that asserts the checkout is the pull request's base")
	}
	for _, line := range strings.Split(steps[i], "\n") {
		if command, ok := strings.CutPrefix(strings.TrimSpace(line), "run: "); ok {
			return command
		}
	}
	t.Fatal("the base assertion has no command")
	return ""
}

func stepCondition(step string) (string, bool) {
	for _, line := range strings.Split(step, "\n") {
		if condition, ok := strings.CutPrefix(line, "        if: "); ok {
			return strings.TrimSpace(condition), true
		}
	}
	return "", false
}

func TestWorkflowStepsTheRuleDependsOnRunOnPullRequest(t *testing.T) {
	steps := workflowSteps(t)
	const runsOnPullRequest = "${{ github.event_name == 'pull_request' }}"

	for _, needle := range []string{
		"uses: actions/checkout@",
		"name: The counter is main's",
		"go test -count=1 ./.github/scripts/prsize",
		"go run ./.github/scripts/prsize",
	} {
		i := stepIndex(steps, needle)
		if i < 0 {
			t.Fatalf("no step contains %q", needle)
		}
		if condition, ok := stepCondition(steps[i]); ok && condition != runsOnPullRequest {
			t.Fatalf("the step with %q has the condition %q, which can skip it on a pull request", needle, condition)
		}
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestWorkflowRunsTheCounterFromTheBaseCheckout(t *testing.T) {
	steps := workflowSteps(t)

	checkout := stepIndex(steps, "uses: actions/checkout@")
	guard := stepIndex(steps, "name: The counter is main's")
	tests := stepIndex(steps, "go test -count=1 ./.github/scripts/prsize")
	count := stepIndex(steps, "go run ./.github/scripts/prsize")
	if checkout < 0 || guard < 0 || tests < 0 || count < 0 {
		t.Fatalf("missing step: checkout %d, guard %d, tests %d, count %d", checkout, guard, tests, count)
	}
	if !(checkout < guard && guard < tests && tests < count) {
		t.Fatalf("steps out of order: checkout %d, guard %d, tests %d, count %d", checkout, guard, tests, count)
	}
	if !strings.Contains(steps[checkout], "ref: ${{ github.event.pull_request.base.sha }}") {
		t.Fatal("the checkout is not the pull request's base commit")
	}
	if strings.Contains(steps[checkout], "pull_request.head") {
		t.Fatal("the checkout names the pull request's head")
	}
	if !strings.Contains(steps[guard], "BASE_SHA: ${{ github.event.pull_request.base.sha }}") {
		t.Fatal("the assertion does not compare with the pull request's base commit")
	}
}

func TestBaseAssertionRejectsAnyOtherCheckout(t *testing.T) {
	command := guardCommand(t, workflowSteps(t))

	repo := t.TempDir()
	gitIn(t, repo, "init", "-q")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	base := gitIn(t, repo, "rev-parse", "HEAD")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "head")
	head := gitIn(t, repo, "rev-parse", "HEAD")

	run := func(sha string) error {
		cmd := exec.Command("bash", "-e", "-c", command)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "BASE_SHA="+base, "GIT_CONFIG_GLOBAL="+filepath.Join(repo, "none"))
		gitIn(t, repo, "checkout", "-q", "--detach", sha)
		return cmd.Run()
	}

	if err := run(head); err == nil {
		t.Fatal("the assertion accepted a checkout of the pull request's head")
	}
	if err := run(base); err != nil {
		t.Fatalf("the assertion refused the base checkout: %v", err)
	}
}

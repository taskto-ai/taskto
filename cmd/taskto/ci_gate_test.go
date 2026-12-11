package main

import (
	"os"
	"os/exec"
	"path/filepath"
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

func fakeGH(t *testing.T) (dir, log string) {
	t.Helper()
	dir = t.TempDir()
	log = filepath.Join(dir, "calls.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_GH_LOG"
case "$1 $2" in
"run cancel") [ -z "$FAKE_CANCEL_FAILS" ] ;;
*)
	[ -z "$FAKE_API_FAILS" ] || exit 1
	printf '%s\n' "$FAKE_GH_ANSWER"
	;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, log
}

func runStepWithFakeGH(t *testing.T, script, dir string, env ...string) (string, error) {
	t.Helper()
	gh, log := fakeGH(t)
	cmd := exec.Command("bash", "-e", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+gh+string(os.PathListSeparator)+os.Getenv("PATH"), "FAKE_GH_LOG="+log)
	cmd.Env = append(cmd.Env, env...)
	_, err := cmd.CombinedOutput()
	calls, _ := os.ReadFile(log)
	return string(calls), err
}

func TestTheNewestMainCommitKeepsItsCIRunWhateverTheOrderTheRunsStartIn(t *testing.T) {
	needTools(t, "bash")
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	if !strings.Contains(ci, "\nconcurrency:\n  group: ci-${{ github.event_name == 'pull_request' && github.ref || github.run_id }}\n  cancel-in-progress: ${{ github.event_name == 'pull_request' }}\n") {
		t.Error("ci.yml groups the runs of main or of the merge queue by branch, so GitHub would cancel by the order the runs arrive in")
	}
	job := strings.Join(workflowJobLines(t, ".github/workflows/ci.yml", "superseded"), "\n")
	for _, want := range []string{
		"    if: ${{ github.event_name == 'push' }}\n",
		"      actions: write",
		"      contents: read",
	} {
		if !strings.Contains(job+"\n", want) {
			t.Errorf("the superseded job doesn't have %q", want)
		}
	}
	script := workflowStep(t, ".github/workflows/ci.yml", "Cancel this run when main has moved on")
	commits := []string{strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)}
	newest := commits[len(commits)-1]
	orders := [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, order := range orders {
		var cancelled []string
		for _, i := range order {
			calls, err := runStepWithFakeGH(t, script, t.TempDir(),
				"GITHUB_SHA="+commits[i], "GITHUB_RUN_ID=run-"+commits[i][:1], "GH_REPO=o/r", "FAKE_GH_ANSWER="+newest)
			if err != nil {
				t.Fatalf("the step failed for %s: %v", commits[i][:1], err)
			}
			if strings.Contains(calls, "run cancel") {
				if !strings.Contains(calls, "run cancel run-"+commits[i][:1]+"\n") || strings.Count(calls, "run cancel") != 1 {
					t.Errorf("the run of %s cancelled something besides itself: %q", commits[i][:1], calls)
				}
				cancelled = append(cancelled, commits[i][:1])
			}
		}
		if strings.Contains(strings.Join(cancelled, ""), "c") {
			t.Errorf("starting in the order %v, the run of main's head was cancelled", order)
		}
		if len(cancelled) != 2 {
			t.Errorf("starting in the order %v, the runs of the older commits cancelled were %v, not both", order, cancelled)
		}
	}
}

func TestARunStaysWhenMainsHeadCantBeReadOrIsItsOwn(t *testing.T) {
	needTools(t, "bash")
	script := workflowStep(t, ".github/workflows/ci.yml", "Cancel this run when main has moved on")
	sha := strings.Repeat("a", 40)
	for name, env := range map[string][]string{
		"the head is this commit": {"FAKE_GH_ANSWER=" + sha},
		"the API fails":           {"FAKE_API_FAILS=1", "FAKE_GH_ANSWER=" + strings.Repeat("b", 40)},
		"the answer is empty":     {"FAKE_GH_ANSWER="},
		"the answer isn't a SHA":  {"FAKE_GH_ANSWER=refs/heads/other"},
	} {
		calls, err := runStepWithFakeGH(t, script, t.TempDir(), append(env, "GITHUB_SHA="+sha, "GITHUB_RUN_ID=run-a", "GH_REPO=o/r")...)
		if err != nil {
			t.Errorf("%s: the step failed: %v", name, err)
		}
		if strings.Contains(calls, "run cancel") {
			t.Errorf("%s: the run cancelled itself", name)
		}
	}
	calls, err := runStepWithFakeGH(t, script, t.TempDir(),
		"GITHUB_SHA="+sha, "GITHUB_RUN_ID=run-a", "GH_REPO=o/r", "FAKE_GH_ANSWER="+strings.Repeat("b", 40), "FAKE_CANCEL_FAILS=1")
	if err != nil {
		t.Errorf("a cancellation that fails failed the step: %v", err)
	}
	if !strings.Contains(calls, "run cancel run-a") {
		t.Error("an older commit's run didn't try to cancel itself")
	}
}

func TestReleaseRefusesACommitWithoutASuccessfulCIRun(t *testing.T) {
	needTools(t, "bash", "git", "grep", "sort")
	script := workflowStep(t, ".github/workflows/release.yml", "Check the version and that CI passed")
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "--allow-empty", "-m", "first"},
		{"tag", "v1.0.0"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	sha := strings.Repeat("d", 40)
	env := []string{"VERSION=v1.0.1", "MANUAL_UPGRADE=false", "NOTES=", "GITHUB_SHA=" + sha, "GH_REPO=o/r"}
	for answer, passes := range map[string]bool{"0": false, "1": true, "2": true} {
		calls, err := runStepWithFakeGH(t, script, repo, append(env, "FAKE_GH_ANSWER="+answer)...)
		if passed := err == nil; passed != passes {
			t.Errorf("with %s successful push runs of the commit, the step passed = %v", answer, passed)
		}
		if want := "api repos/o/r/actions/workflows/ci.yml/runs?head_sha=" + sha + "&event=push&status=success"; !strings.Contains(calls, want) {
			t.Errorf("the step didn't ask for %q: %q", want, calls)
		}
	}
}

func TestMainsImagesAreNotCancelledByGroups(t *testing.T) {
	t.Parallel()
	images := readRepoFile(t, ".github/workflows/images.yml")
	if strings.Contains(images, "concurrency:") || strings.Contains(images, "cancel-in-progress") {
		t.Error("the Images workflow cancels runs: a main commit that passed CI could be left without images")
	}
}

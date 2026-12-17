package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const macosReportJob = "Which macOS jobs got a runner"

type macosReport struct {
	code    int
	stdout  string
	summary string
}

func runMacosRunnerReport(t *testing.T, jobs ...string) macosReport {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the report runs on the Linux runner")
	}
	needTools(t, "bash", "jq")
	dir := t.TempDir()
	in := filepath.Join(dir, "jobs.jsonl")
	if err := os.WriteFile(in, []byte(strings.Join(jobs, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	summary := filepath.Join(dir, "summary.md")
	cmd := exec.Command("bash", filepath.Join("..", "..", ".github", "scripts", "macos-runner-report.sh"), in, macosReportJob, summary)
	out, err := cmd.Output()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(summary)
	return macosReport{code: code, stdout: string(out), summary: string(raw)}
}

func job(name, status, conclusion, runner string) string {
	c := "null"
	if conclusion != "" {
		c = `"` + conclusion + `"`
	}
	return `{"name":"` + name + `","status":"` + status + `","conclusion":` + c + `,"runner_name":"` + runner + `"}`
}

func TestMacosRunnerReportSaysAJobGotNoRunnerAndDoesNotFailForIt(t *testing.T) {
	t.Parallel()
	r := runMacosRunnerReport(t,
		job("Go tests (macOS, paired computers)", "completed", "cancelled", ""),
		job("The release's macOS program carries the hardened runtime", "completed", "success", "GitHub Actions 7"),
		job(macosReportJob, "in_progress", "", "GitHub Actions 9"),
	)
	if r.code != 0 {
		t.Errorf("exit %d for a run whose only miss is a job with no runner", r.code)
	}
	if !strings.Contains(r.stdout, "::warning title=No macOS runner::Go tests (macOS, paired computers) never got") {
		t.Errorf("no warning annotation for the job without a runner:\n%s", r.stdout)
	}
	if !strings.Contains(r.summary, "| Go tests (macOS, paired computers) | not run: GitHub gave no macOS runner |") {
		t.Errorf("the summary does not name the job without a runner:\n%s", r.summary)
	}
	if strings.Contains(r.summary, macosReportJob) {
		t.Errorf("the summary lists the report's own job:\n%s", r.summary)
	}
}

func TestMacosRunnerReportFailsWhenAJobRanAndFailed(t *testing.T) {
	t.Parallel()
	for _, j := range []string{
		job("Go tests (macOS, paired computers)", "completed", "failure", "GitHub Actions 3"),
		job("Go tests (macOS, paired computers)", "completed", "cancelled", "GitHub Actions 3"),
		job("Go tests (macOS, paired computers)", "completed", "timed_out", "GitHub Actions 3"),
	} {
		r := runMacosRunnerReport(t, j, job("The macOS node, installed for real", "completed", "cancelled", ""))
		if r.code != 1 {
			t.Errorf("exit %d for %s, want 1", r.code, j)
		}
		if strings.Contains(r.stdout, "::warning title=No macOS runner::Go tests") {
			t.Errorf("a job that had a runner is reported as having none: %s", j)
		}
	}
}

func TestMacosRunnerReportRefusesInputItCannotRead(t *testing.T) {
	t.Parallel()
	if r := runMacosRunnerReport(t, "not json"); r.code != 2 {
		t.Errorf("exit %d for input that is not jobs, want 2", r.code)
	}
}

func TestCIMacOSReportsJobsWithoutARunnerAndCancelsSupersededRuns(t *testing.T) {
	t.Parallel()
	ci := readRepoFile(t, ".github/workflows/ci-macos.yml")
	for _, want := range []string{
		"group: ci-macos-${{ github.ref }}\n  cancel-in-progress: true",
		"name: " + macosReportJob + "\n",
		"needs: [go-macos, go-macos-privileged, node-program-signature, go-macos-full-install]",
		"if: ${{ !cancelled() }}",
		"actions: read",
		`bash .github/scripts/macos-runner-report.sh "$RUNNER_TEMP/jobs.jsonl" "` + macosReportJob + `" "$GITHUB_STEP_SUMMARY"`,
		"'.github/scripts/macos-runner-report.sh'",
	} {
		if !strings.Contains(ci, want) {
			t.Errorf("ci-macos.yml lacks %q", want)
		}
	}
	jobs := 0
	for _, line := range strings.Split(ci, "\n") {
		if strings.HasPrefix(line, "    runs-on: macos-") {
			jobs++
		}
	}
	if jobs != 4 {
		t.Errorf("ci-macos.yml has %d macOS jobs; the report's needs list names 4", jobs)
	}
}

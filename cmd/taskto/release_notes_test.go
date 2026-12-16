package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseNotesAreGroupedByTitle(t *testing.T) {
	needTools(t, "bash", "awk")
	script, _ := filepath.Abs(filepath.Join("..", "..", ".github", "scripts", "release-notes.sh"))
	run := func(in string) string {
		t.Helper()
		cmd := exec.Command("bash", script)
		cmd.Stdin = strings.NewReader(in)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return string(out)
	}
	got := run("## What's Changed\n" +
		"* feat: icons by @a in https://github.com/o/r/pull/4\n" +
		"* fix: totals by @b in https://github.com/o/r/pull/3\n" +
		"* chore: names by @a in https://github.com/o/r/pull/2\n" +
		"* Fix(web)!: a fix with a scope by @a in https://github.com/o/r/pull/5\n" +
		"* feature flags, with no prefix by @a in https://github.com/o/r/pull/6\n" +
		"* feat: second feature by @a in https://github.com/o/r/pull/1\n" +
		"\n## New Contributors\n* @a made their first contribution in https://github.com/o/r/pull/1\n" +
		"\n**Full Changelog**: https://github.com/o/r/commits/v0.1.0\n")
	want := "## Features\n\n" +
		"* feat: icons by @a in https://github.com/o/r/pull/4\n" +
		"* feat: second feature by @a in https://github.com/o/r/pull/1\n\n" +
		"## Fixes\n\n" +
		"* fix: totals by @b in https://github.com/o/r/pull/3\n" +
		"* Fix(web)!: a fix with a scope by @a in https://github.com/o/r/pull/5\n\n" +
		"## Other\n\n" +
		"* chore: names by @a in https://github.com/o/r/pull/2\n" +
		"* feature flags, with no prefix by @a in https://github.com/o/r/pull/6\n\n" +
		"## New Contributors\n* @a made their first contribution in https://github.com/o/r/pull/1\n" +
		"\n**Full Changelog**: https://github.com/o/r/commits/v0.1.0\n"
	if got != want {
		t.Errorf("grouped notes:\n%s\nwant:\n%s", got, want)
	}
	if got := run("**Full Changelog**: https://github.com/o/r/compare/v0.1.0...v0.1.1\n"); got != "**Full Changelog**: https://github.com/o/r/compare/v0.1.0...v0.1.1\n" {
		t.Errorf("no pull requests: %q", got)
	}
}

func TestReleaseWorkflowGroupsTheNotes(t *testing.T) {
	step := workflowStep(t, ".github/workflows/release.yml", "Create the release, and publish its images")
	for _, want := range []string{`releases/generate-notes`, `-f "tag_name=$VERSION"`, `bash .github/scripts/release-notes.sh`} {
		if !strings.Contains(step, want) {
			t.Errorf("the release step doesn't have %q", want)
		}
	}
	if strings.Contains(step, "--generate-notes") {
		t.Error("the release step still asks GitHub for its ungrouped notes")
	}
	for _, want := range []string{
		`bash .github/scripts/release-notes.sh <"$RUNNER_TEMP/generated.md" >"$RUNNER_TEMP/list.md"`,
		`bash .github/scripts/release-body.sh "$RUNNER_TEMP/list.md" >"$RUNNER_TEMP/notes.md"`,
		`--notes-file "$RUNNER_TEMP/notes.md"`,
	} {
		if !strings.Contains(step, want) {
			t.Errorf("the release body isn't the grouped list passed through release-body.sh: no %q", want)
		}
	}
}

func runReleaseBody(t *testing.T, list string, env ...string) string {
	t.Helper()
	needTools(t, "bash", "tr")
	script, _ := filepath.Abs(filepath.Join("..", "..", ".github", "scripts", "release-body.sh"))
	file := filepath.Join(t.TempDir(), "list.md")
	if err := os.WriteFile(file, []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", script, file)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return string(out)
}

func TestReleaseBodyPutsTheChangelogFirst(t *testing.T) {
	list := "## Features\n\n* feat: icons by @a in https://github.com/o/r/pull/4\n"
	got := runReleaseBody(t, list, "MANUAL_UPGRADE=false", "CHANGELOG=- **Pay by link.** Send an invoice.", "NOTES=Set SMTP first.")
	want := "## What's new\n\n- **Pay by link.** Send an invoice.\n\n" +
		"## For server operators\n\nSet SMTP first.\n\n" +
		"<details>\n<summary>Pull requests in this release</summary>\n\n" + list + "\n</details>\n"
	if got != want {
		t.Errorf("body:\n%s\nwant:\n%s", got, want)
	}
	if got := runReleaseBody(t, list, "MANUAL_UPGRADE=false", "CHANGELOG=Faster search.", "NOTES= \n"); strings.Contains(got, "server operators") {
		t.Errorf("blank notes made a section:\n%s", got)
	}
}

func TestReleaseBodyOfAManualUpgradeStartsWithTheMarker(t *testing.T) {
	got := runReleaseBody(t, "", "MANUAL_UPGRADE=true", "CHANGELOG=Faster search.", "NOTES=Add TASKTO_X to .env.")
	want := "manual-upgrade: true\n\n## What's new\n\nFaster search.\n\n## For server operators\n\nAdd TASKTO_X to .env.\n\n"
	if got != want {
		t.Errorf("body:\n%q\nwant:\n%q", got, want)
	}
}

func TestReleaseRefusesAMissingChangelogOrAMarkerInIt(t *testing.T) {
	needTools(t, "bash", "git", "grep", "sort")
	script := workflowStep(t, ".github/workflows/release.yml", "Check the version and that CI passed")
	repo := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	sha := strings.Repeat("d", 40)
	for changelog, passes := range map[string]bool{
		"":                                     false,
		" \n\t":                                false,
		"Faster search.\nmanual-upgrade: true": false,
		"  Manual-Upgrade: true":               false,
		"Faster search.":                       true,
	} {
		api := newFakeAPI(t)
		api.answer(t, "repos/o/r/actions/workflows/ci.yml/runs?head_sha="+sha+"&event=push&status=success", `{"total_count":1,"workflow_runs":[]}`)
		_, err := api.run(t, script, repo, "VERSION=v1.0.0", "MANUAL_UPGRADE=false", "NOTES=", "CHANGELOG="+changelog, "GITHUB_SHA="+sha, "GH_REPO=o/r")
		if passed := err == nil; passed != passes {
			t.Errorf("changelog %q: the check passed = %v", changelog, passed)
		}
	}
}

func TestReleasePackagesOnlyApprovedChangelog(t *testing.T) {
	needTools(t, "bash", "jq")
	release := workflowStep(t, ".github/workflows/release.yml", "Create the release, and publish its images")
	if !strings.Contains(release, `jq -n '{changelog: env.CHANGELOG}' | gh workflow run images.yml --ref "$VERSION" --json`) {
		t.Fatal("pass only the approved changelog to Images")
	}
	workflow := ".github/workflows/images.yml"
	source := readRepoFile(t, workflow)
	if !strings.Contains(source, `if: github.event_name == 'workflow_dispatch' && startsWith(github.ref, 'refs/tags/v')`) || !strings.Contains(source, `CHANGELOG: ${{ inputs.changelog }}`) {
		t.Fatal("only dispatched version tags carry highlights")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "internal", "server"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-ec", workflowStep(t, workflow, "Package the member changelog"))
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GITHUB_REF_NAME=v2.3.4", "CHANGELOG=New \"feature\"\n- $(false)", "NOTES=operator-only", "MANUAL_UPGRADE=true"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(dir, "internal", "server", "release.json"))
	var got map[string]string
	if err != nil || json.Unmarshal(data, &got) != nil || len(got) != 2 || got["version"] != "v2.3.4" || got["highlights"] != "New \"feature\"\n- $(false)" {
		t.Fatalf("%v %s", err, data)
	}
}

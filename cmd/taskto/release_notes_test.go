package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

const (
	highlightsBegin = "<!-- taskto:highlights -->"
	highlightsEnd   = "<!-- /taskto:highlights -->"
)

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
	want := "## What's new\n\n" + highlightsBegin + "\n- **Pay by link.** Send an invoice.\n" + highlightsEnd + "\n\n" +
		"## For server operators\n\nSet SMTP first.\n\n" +
		"<details>\n<summary>Pull requests in this release</summary>\n\n" + list + "\n</details>\n"
	if got != want {
		t.Errorf("body:\n%s\nwant:\n%s", got, want)
	}
	if got := runReleaseBody(t, list, "MANUAL_UPGRADE=false", "CHANGELOG=Faster search.", "NOTES= \n"); strings.Contains(got, "server operators") {
		t.Errorf("blank notes made a section:\n%s", got)
	}
}

func TestReleaseBodyDropsAListThatWouldPassGitHubsLimit(t *testing.T) {
	link := "**Full Changelog**: https://github.com/o/r/compare/v0.1.0...v1.0.0"
	list := "## Features\n\n" + strings.Repeat("* feat: a change by @a in https://github.com/o/r/pull/4\n", 3000) + "\n" + link + "\n"
	env := []string{"MANUAL_UPGRADE=false", "CHANGELOG=Faster search.", "NOTES=Set SMTP first."}
	head := "## What's new\n\n" + highlightsBegin + "\nFaster search.\n" + highlightsEnd + "\n\n## For server operators\n\nSet SMTP first.\n\n"
	got := runReleaseBody(t, list, env...)
	want := head + "Pull requests in this release: too many to list here.\n\n" + link + "\n"
	if got != want {
		t.Errorf("body of %d bytes:\n%.400s\nwant:\n%s", len(got), got, want)
	}
	if len(list) <= 125000 {
		t.Fatalf("the sample list is %d bytes: it must pass the limit by itself", len(list))
	}
	small := "## Features\n\n* feat: icons by @a in https://github.com/o/r/pull/4\n\n" + link + "\n"
	full := head + "<details>\n<summary>Pull requests in this release</summary>\n\n" + small + "\n</details>\n"
	if got := runReleaseBody(t, small, append(env, "RELEASE_BODY_LIMIT="+strconv.Itoa(len(full)))...); got != full {
		t.Errorf("a body exactly at the limit lost its list:\n%s", got)
	}
	if got := runReleaseBody(t, small, append(env, "RELEASE_BODY_LIMIT="+strconv.Itoa(len(full)-1))...); strings.Contains(got, "<details>") {
		t.Errorf("a body one byte over the limit kept its list:\n%s", got)
	}
}

func TestReleaseBodyRefusesAChangelogThatPassesTheLimitByItself(t *testing.T) {
	needTools(t, "bash", "tr")
	script, _ := filepath.Abs(filepath.Join("..", "..", ".github", "scripts", "release-body.sh"))
	file := filepath.Join(t.TempDir(), "list.md")
	list := "## Features\n\n* feat: icons by @a in https://github.com/o/r/pull/4\n\n**Full Changelog**: https://github.com/o/r/compare/v0.1.0...v1.0.0\n"
	if err := os.WriteFile(file, []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	head := len("## What's new\n\n" + highlightsBegin + "\n\n" + highlightsEnd + "\n\n")
	for name, size := range map[string]int{"the changelog alone": 200, "the changelog and the fallback line": 150 - head} {
		cmd := exec.Command("bash", script, file)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "MANUAL_UPGRADE=false", "CHANGELOG=" + strings.Repeat("a", size), "RELEASE_BODY_LIMIT=150"}
		var stdout strings.Builder
		cmd.Stdout = &stdout
		if err := cmd.Run(); err == nil {
			t.Errorf("%s over the limit: the script succeeded", name)
		}
		if stdout.Len() != 0 {
			t.Errorf("%s over the limit: the script printed %d bytes of a body", name, stdout.Len())
		}
	}
}

func TestReleaseBodyOfAManualUpgradeStartsWithTheMarker(t *testing.T) {
	got := runReleaseBody(t, "", "MANUAL_UPGRADE=true", "CHANGELOG=Faster search.", "NOTES=Add TASKTO_X to .env.")
	want := "manual-upgrade: true\n\n## What's new\n\n" + highlightsBegin + "\nFaster search.\n" + highlightsEnd + "\n\n## For server operators\n\nAdd TASKTO_X to .env.\n\n"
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

func runHighlights(t *testing.T, stdin string, args ...string) (string, int) {
	t.Helper()
	needTools(t, "bash", "jq", "awk")
	script, _ := filepath.Abs(filepath.Join("..", "..", ".github", "scripts", "release-highlights.sh"))
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	out, err := cmd.Output()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return string(out), code
}

func highlightsOf(t *testing.T, out string) map[string]string {
	t.Helper()
	var got map[string]string
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return got
}

func TestReleaseHighlightsAreSplitByLanguage(t *testing.T) {
	out, code := runHighlights(t, "\n- **Pay by link.** Send \"an\" invoice.\n\n<!-- taskto:lang pt-BR -->\n\n- **Pagar por link.** Envie uma fatura.\n\n")
	got := highlightsOf(t, out)
	if code != 0 || len(got) != 2 || got["en"] != "- **Pay by link.** Send \"an\" invoice." || got["pt-BR"] != "- **Pagar por link.** Envie uma fatura." {
		t.Fatalf("%d %v", code, got)
	}
	out, code = runHighlights(t, "Only English.")
	if got := highlightsOf(t, out); code != 0 || len(got) != 1 || got["en"] != "Only English." {
		t.Fatalf("%d %v", code, got)
	}
}

func TestReleaseHighlightsRefuseWhatTheServerWouldNotRead(t *testing.T) {
	for name, changelog := range map[string]string{
		"no English":      "<!-- taskto:lang pt-BR -->\nSó português",
		"blank language":  "English\n<!-- taskto:lang pt-BR -->\n \n",
		"repeated":        "English\n<!-- taskto:lang pt-BR -->\na\n<!-- taskto:lang pt-BR -->\nb",
		"unknown":         "English\n<!-- taskto:lang fr -->\nFrançais",
		"begin marker":    "English\n" + highlightsBegin + "\n",
		"end marker":      "English\n" + highlightsEnd + "\n",
		"marker in text":  "English <!-- taskto:lang pt-BR --> more",
		"English marker":  "<!-- taskto:lang en -->\nEnglish",
		"blank changelog": "  \n",
	} {
		if out, code := runHighlights(t, changelog); code == 0 || out != "" {
			t.Errorf("%s: %d %q", name, code, out)
		}
	}
}

func TestReleaseHighlightsComeBackFromTheReleaseBodyOnly(t *testing.T) {
	list := "## Features\n\n* feat: <!-- taskto:lang pt-BR --> by @a in https://github.com/o/r/pull/4\n"
	changelog := "Faster search.\n\n<!-- taskto:lang pt-BR -->\nBusca mais rápida."
	body := runReleaseBody(t, list, "MANUAL_UPGRADE=true", "CHANGELOG="+changelog, "NOTES=Set SMTP first.")
	out, code := runHighlights(t, body, "body")
	got := highlightsOf(t, out)
	if code != 0 || len(got) != 2 || got["en"] != "Faster search." || got["pt-BR"] != "Busca mais rápida." {
		t.Fatalf("%d %v", code, got)
	}
	for name, body := range map[string]string{
		"operator notes":        "## For server operators\n\n" + highlightsBegin + "\nSmuggled\n" + highlightsEnd + "\n",
		"operator notes second": "## What's new\n\n" + highlightsBegin + "\nApproved\n" + highlightsEnd + "\n\n## For server operators\n\n" + highlightsBegin + "\nSmuggled\n" + highlightsEnd + "\n",
		"no heading":            highlightsBegin + "\nApproved\n" + highlightsEnd + "\n",
		"wrong heading":         "## For server operators\n\n" + highlightsBegin + "\nApproved\n" + highlightsEnd + "\n",
		"end first":             "## What's new\n\n" + highlightsEnd + "\n" + highlightsBegin + "\n",
		"unclosed":              "## What's new\n\n" + highlightsBegin + "\nNever closed\n",
		"no markers":            "## What's new\n\nAn old release with no markers.\n",
	} {
		if out, code := runHighlights(t, body, "body"); code == 0 || out != "" {
			t.Errorf("%s: %d %q", name, code, out)
		}
	}
}

func TestImagesPackageOnlyTheApprovedHighlightsOfThePublishedRelease(t *testing.T) {
	needTools(t, "bash", "jq", "awk", "grep", "cut")
	images := readRepoFile(t, ".github/workflows/images.yml")
	if strings.Contains(images, "inputs") || strings.Contains(images, "github.event.inputs") {
		t.Fatal("a dispatch of Images takes no input, so nobody can pass other text")
	}
	release := readRepoFile(t, ".github/workflows/release.yml")
	if !strings.Contains(release, "gh workflow run images.yml --ref \"$VERSION\"\n") || strings.Contains(release, "images.yml --ref \"$VERSION\" --") {
		t.Fatal("Release starts Images on the tag and passes it no text")
	}
	step := workflowStep(t, ".github/workflows/images.yml", "Package the member highlights")
	if !strings.Contains(images, "if: startsWith(github.ref, 'refs/tags/v')") {
		t.Fatal("only version tags carry highlights")
	}
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	changelog := "English \"words\" $(false)\n<!-- taskto:lang pt-BR -->\nPalavras"
	approved, code := runHighlights(t, changelog)
	if code != 0 {
		t.Fatal(code)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimRight(approved, "\n"))))
	annotated := "tag " + strings.Repeat("c", 40)
	message := "v2.3.4\n\ntaskto-highlights-sha256: " + digest
	run := func(ref, message, body string, releaseFails bool) (string, error) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "internal", "server"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, ".github"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, ".github", "scripts"), filepath.Join(dir, ".github", "scripts")); err != nil {
			t.Fatal(err)
		}
		bin := t.TempDir()
		gh := `#!/bin/sh
case "$*" in
*git/ref/tags/*) [ -n "$FAKE_REF" ] || { echo "gh: Not Found (HTTP 404)" >&2; exit 1; }; printf '%s' "$FAKE_REF" ;;
*git/tags/*) printf '%s' "$FAKE_MESSAGE" ;;
*releases/tags/*) [ -z "$FAKE_RELEASE_FAILS" ] || { echo "gh: Not Found (HTTP 404)" >&2; exit 1; }; printf '%s' "$FAKE_BODY" ;;
esac
`
		if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(gh), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-e", "-c", step)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "RUNNER_TEMP=" + t.TempDir(), "GH_REPO=o/r", "VERSION=v2.3.4", "FAKE_REF=" + ref, "FAKE_MESSAGE=" + message, "FAKE_BODY=" + body}
		if releaseFails {
			cmd.Env = append(cmd.Env, "FAKE_RELEASE_FAILS=1")
		}
		_, err := cmd.CombinedOutput()
		file, _ := os.ReadFile(filepath.Join(dir, "internal", "server", "release.json"))
		return string(file), err
	}
	body := runReleaseBody(t, "", "MANUAL_UPGRADE=false", "CHANGELOG="+changelog, "NOTES=operator-only")
	file, err := run(annotated, message, body, false)
	var got struct {
		Version    string
		Highlights map[string]string
	}
	if err != nil || json.Unmarshal([]byte(file), &got) != nil || got.Version != "v2.3.4" || got.Highlights["en"] != "English \"words\" $(false)" || got.Highlights["pt-BR"] != "Palavras" || strings.Contains(file, "operator-only") {
		t.Fatalf("%v %s", err, file)
	}
	edited := runReleaseBody(t, "", "MANUAL_UPGRADE=false", "CHANGELOG=English \"words\" $(false) and an unapproved sentence\n<!-- taskto:lang pt-BR -->\nPalavras", "NOTES=")
	smuggled := "## What's new\n\n" + highlightsBegin + "\nEnglish\n" + highlightsEnd + "\n\n## For server operators\n\n" + highlightsBegin + "\n" + strings.Split(changelog, "\n")[0] + "\n<!-- taskto:lang pt-BR -->\nPalavras\n" + highlightsEnd + "\n"
	for name, c := range map[string]struct {
		ref, message, body string
		releaseFails       bool
	}{
		"no release yet":           {annotated, message, "", true},
		"no tag":                   {"", message, body, false},
		"a lightweight tag":        {"commit " + strings.Repeat("c", 40), message, body, false},
		"no digest in the tag":     {annotated, "v2.3.4\n", body, false},
		"a digest that isn't hex":  {annotated, "v2.3.4\n\ntaskto-highlights-sha256: " + strings.Repeat("g", 64), body, false},
		"two digests":              {annotated, message + "\ntaskto-highlights-sha256: " + digest, body, false},
		"text edited after":        {annotated, message, edited, false},
		"a pair under the notes":   {annotated, message, smuggled, false},
		"a release with no marker": {annotated, message, "## What's new\n\nBefore the markers existed.\n", false},
		"a bad language":           {annotated, message, highlightsBegin + "\n<!-- taskto:lang fr -->\nx\n" + highlightsEnd + "\n", false},
	} {
		if file, err := run(c.ref, c.message, c.body, c.releaseFails); err == nil || file != "" {
			t.Errorf("%s: %v %q", name, err, file)
		}
	}
}

func TestReleaseRefusesBadLanguageLines(t *testing.T) {
	needTools(t, "bash", "grep", "jq", "awk")
	script := workflowStep(t, ".github/workflows/release.yml", "Check the changelog's language lines")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	for _, c := range []struct {
		changelog, notes string
		passes           bool
	}{
		{"Faster.\n<!-- taskto:lang pt-BR -->\nMais rápido.", "", true},
		{"Faster.", "Set SMTP first.", true},
		{"Faster.\n<!-- taskto:lang fr -->\nVite.", "", false},
		{"Faster.\n" + highlightsEnd, "", false},
		{"<!-- taskto:lang pt-BR -->\nMais rápido.", "", false},
		{"Faster.", "<!-- taskto:lang pt-BR -->\nx", false},
		{"Faster.", highlightsBegin, false},
	} {
		cmd := exec.Command("bash", "-e", "-c", script)
		cmd.Dir = root
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "NOTES=" + c.notes, "CHANGELOG=" + c.changelog}
		if passed := cmd.Run() == nil; passed != c.passes {
			t.Errorf("changelog %q notes %q: the check passed = %v", c.changelog, c.notes, passed)
		}
	}
}

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const pruneFakeGH = `#!/usr/bin/env bash
set -euo pipefail
filter=.
path=""
method=GET
shift
while [ $# -gt 0 ]; do
	case $1 in
	--jq) filter=$2; shift 2 ;;
	--method) method=$2; shift 2 ;;
	--paginate) shift ;;
	*) path=$1; shift ;;
	esac
done
if [ "$method" = DELETE ]; then
	echo "$path" >>"$FAKE/deleted"
	! grep -qxF "$path" "$FAKE/refused" 2>/dev/null
	exit
fi
case $path in
*/git/ref/heads/main)
	file=head
	[ ! -e "$FAKE/head-was-read" ] || file=head-later
	touch "$FAKE/head-was-read" ;;
*/actions/workflows/ci.yml/runs*) file=ci ;;
orgs/taskto-ai/packages/container/*/versions*) file=${path#*container/}; file=${file%%/*} ;;
*) echo "unexpected $path" >&2; exit 1 ;;
esac
jq -c "$filter" -r "$FAKE/$file"
`

type pruneImage struct {
	id      int
	created string
	tags    []string
}

type pruneRegistry struct {
	head     string
	later    string
	passed   int
	packages map[string][]pruneImage
	refused  string
	dryRun   bool
}

func pruneSHA(digit string) string { return strings.Repeat(digit, 40) }

func newPruneRegistry() pruneRegistry {
	packages := map[string][]pruneImage{}
	for i, name := range []string{"taskto", "taskto-cli-worker", "taskto-backup", "taskto-oauth-broker", "taskto-terminal"} {
		base := (i + 1) * 10
		packages[name] = []pruneImage{
			{base + 1, "2026-01-03T00:00:00Z", []string{pruneSHA("c")}},
			{base + 2, "2026-01-02T00:00:00Z", []string{pruneSHA("b")}},
			{base + 3, "2026-01-01T00:00:00Z", []string{"v0.1.0"}},
		}
	}
	return pruneRegistry{head: pruneSHA("c"), later: pruneSHA("c"), passed: 1, packages: packages}
}

func (r pruneRegistry) run(t *testing.T) (deleted []string, output string, err error) {
	t.Helper()
	for _, tool := range []string{"bash", "jq"} {
		if _, lookErr := exec.LookPath(tool); lookErr != nil {
			t.Skipf("needs %s", tool)
		}
	}
	fake := t.TempDir()
	write := func(name, text string, mode os.FileMode) {
		if writeErr := os.WriteFile(filepath.Join(fake, name), []byte(text), mode); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	write("gh", pruneFakeGH, 0o755)
	write("head", fmt.Sprintf(`{"object":{"sha":%q}}`, r.head), 0o644)
	write("head-later", fmt.Sprintf(`{"object":{"sha":%q}}`, r.later), 0o644)
	write("ci", fmt.Sprintf(`{"total_count":%d}`, r.passed), 0o644)
	write("refused", r.refused+"\n", 0o644)
	for name, images := range r.packages {
		var list []string
		for _, image := range images {
			tags := "[]"
			if len(image.tags) > 0 {
				tags = `["` + strings.Join(image.tags, `","`) + `"]`
			}
			list = append(list, fmt.Sprintf(`{"id":%d,"created_at":%q,"metadata":{"container":{"tags":%s}}}`, image.id, image.created, tags))
		}
		write(name, "["+strings.Join(list, ",")+"]", 0o644)
	}
	cmd := exec.Command("bash", filepath.Join("..", "..", ".github", "scripts", "images-prune.sh"))
	cmd.Env = append(os.Environ(), "PATH="+fake+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE="+fake, "GH_REPO=TaskTo-AI/taskto", "GH_TOKEN=none", "PAUSE_SECONDS=0", fmt.Sprintf("DRY_RUN=%t", r.dryRun))
	out, err := cmd.CombinedOutput()
	raw, readErr := os.ReadFile(filepath.Join(fake, "deleted"))
	if readErr != nil && !os.IsNotExist(readErr) {
		t.Fatal(readErr)
	}
	for _, path := range strings.Fields(string(raw)) {
		deleted = append(deleted, strings.TrimPrefix(path, "orgs/taskto-ai/packages/container/"))
	}
	return deleted, string(out), err
}

func TestPruneKeepsMainsHeadAndTheReleases(t *testing.T) {
	t.Parallel()
	deleted, out, err := newPruneRegistry().run(t)
	want := []string{"taskto/versions/12", "taskto-cli-worker/versions/22", "taskto-backup/versions/32", "taskto-oauth-broker/versions/42", "taskto-terminal/versions/52"}
	if err != nil || !slices.Equal(deleted, want) {
		t.Fatalf("deleted %v, want %v (%v)\n%s", deleted, want, err, out)
	}
}

func TestPruneLeavesWhatIsNotAnEarlierCommitsImage(t *testing.T) {
	t.Parallel()
	r := newPruneRegistry()
	r.packages["taskto"] = []pruneImage{
		{1, "2026-01-04T00:00:00Z", []string{pruneSHA("d")}},
		{2, "2026-01-03T00:00:00Z", []string{pruneSHA("c")}},
		{3, "2026-01-02T00:00:00Z", []string{pruneSHA("b"), "v0.2.0"}},
		{4, "2026-01-02T00:00:00Z", nil},
		{5, "2026-01-02T00:00:00Z", []string{"candidate"}},
	}
	deleted, out, err := r.run(t)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, path := range deleted {
		if strings.HasPrefix(path, "taskto/") {
			t.Errorf("deleted %s: a newer commit's, a release's, an untagged or another image", path)
		}
	}
}

func TestPruneDeletesNothingUntilMainsHeadCanBeInstalled(t *testing.T) {
	t.Parallel()
	red := newPruneRegistry()
	red.passed = 0
	missing := newPruneRegistry()
	missing.packages["taskto-oauth-broker"] = missing.packages["taskto-oauth-broker"][1:]
	moved := newPruneRegistry()
	moved.later = pruneSHA("d")
	for name, r := range map[string]pruneRegistry{"CI not passed": red, "an image of the head missing": missing, "main moved meanwhile": moved} {
		deleted, out, err := r.run(t)
		if err != nil || len(deleted) != 0 {
			t.Errorf("%s: deleted %v (%v)\n%s", name, deleted, err, out)
		}
	}
}

func TestPruneDryRunNamesTheImagesAndDeletesNone(t *testing.T) {
	t.Parallel()
	r := newPruneRegistry()
	r.dryRun = true
	deleted, out, err := r.run(t)
	if err != nil || len(deleted) != 0 {
		t.Fatalf("deleted %v (%v)\n%s", deleted, err, out)
	}
	for _, want := range []string{"taskto:" + pruneSHA("b") + " (version 12)", "taskto-oauth-broker:" + pruneSHA("b") + " (version 42)"} {
		if !strings.Contains(out, want) {
			t.Errorf("the dry run doesn't name %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "v0.1.0") || strings.Contains(out, pruneSHA("c")) {
		t.Errorf("the dry run names an image that is kept\n%s", out)
	}
}

func TestPruneGoesOnAfterARefusalAndFails(t *testing.T) {
	t.Parallel()
	r := newPruneRegistry()
	r.refused = "orgs/taskto-ai/packages/container/taskto/versions/12"
	deleted, out, err := r.run(t)
	if err == nil || len(deleted) != 5 || !strings.Contains(out, "can't delete taskto:"+pruneSHA("b")) {
		t.Fatalf("tried %v (%v)\n%s", deleted, err, out)
	}
}

func TestPruneWorkflowRunsOnMainOnlyAndCoversEveryImage(t *testing.T) {
	t.Parallel()
	text := readRepoFile(t, ".github/workflows/images-prune.yml")
	for _, want := range []string{
		"  schedule:", "  workflow_dispatch:", "runs-on: ubuntu-24.04", "timeout-minutes:",
		"github.repository == 'taskto-ai/taskto' && github.ref == 'refs/heads/main'",
		"default: true", "packages: write", "GH_TOKEN: ${{ github.token }}",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("images-prune.yml lacks %q", want)
		}
	}
	for _, banned := range []string{"self-hosted", "secrets.", "contents: write", "pull_request:", "push:", "workflow_run:"} {
		if strings.Contains(text, banned) {
			t.Errorf("images-prune.yml contains %q", banned)
		}
	}
	list := regexp.MustCompile(`(?m)^images="([^"]+)"$`).FindStringSubmatch(readRepoFile(t, ".github/scripts/images.sh"))
	if list == nil {
		t.Fatal("images.sh has no list of images")
	}
	var names []string
	for _, entry := range strings.Fields(list[1]) {
		name, _, _ := strings.Cut(entry, ":")
		names = append(names, name)
	}
	if want := `packages="` + strings.Join(names, " ") + `"`; !strings.Contains(readRepoFile(t, ".github/scripts/images-prune.sh"), want) {
		t.Errorf("images-prune.sh doesn't prune what images.sh publishes: want %s", want)
	}
}

package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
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
		"    name: ${{ github.event_name == 'pull_request' && github.event.pull_request.draft && 'Draft checks' || 'Go (test, build)' }}",
		"          CHANGES: ${{ needs.changes.result }}",
		"          GO_NEEDED: ${{ needs.changes.outputs.go }}",
		"          RACE_NEEDED: ${{ needs.changes.outputs.race }}",
		"          WINDOWS_NEEDED: ${{ needs.changes.outputs.windows }}",
		"          GO_RESULT: ${{ needs.go.result }}",
		"          REST_RESULT: ${{ needs.go-rest.result }}",
		"          RACE_RESULT: ${{ needs.go-race.result }}",
		"          CHAT_RACE_RESULT: ${{ needs.go-race-chat.result }}",
		"          WINDOWS_RESULT: ${{ needs.go-windows.result }}",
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
	if !has(workflowJobLines(t, workflow, "go-race"), `          go test -race -c -o "$RUNNER_TEMP/accounts.test" ./internal/cliaccounts/`) {
		t.Error("the go-race job doesn't build the race tests of internal/cliaccounts")
	}
	if !has(workflowJobLines(t, workflow, "go-race-chat"), "      - name: go test -race (conversations)") {
		t.Error("the conversations job doesn't run its race tests")
	}
	if !has(workflowJobLines(t, workflow, "go-race-chat"), `          go test -race -c -o "$RUNNER_TEMP/conversations.test" ./internal/conversations/`) {
		t.Error("the go-race-chat job doesn't build the race tests of internal/conversations")
	}
	windows := workflowJobLines(t, workflow, "go-windows")
	for _, want := range []string{
		"          - { runner: windows-latest, arch: amd64 }",
		"          - { runner: ubuntu-24.04, arch: amd64 }",
		"          - { runner: ubuntu-24.04, arch: arm64 }",
		"    runs-on: ${{ matrix.runner }}",
		"      GOOS: windows",
		"      GOARCH: ${{ matrix.arch }}",
		"      - run: go build ./cmd/taskto",
		"      - name: Build the keeper",
		"        run: go build -ldflags=-H=windowsgui -o ${{ runner.temp }}/taskto-node.exe ./cmd/taskto",
		"      - run: go vet ./cmd/taskto ./internal/agentrt ./internal/cliworker/... ./internal/browser ./internal/nodes ./internal/nodejobs ./internal/privcheck",
		"        if: runner.os == 'Windows'",
	} {
		if !has(windows, want) {
			t.Errorf("the go-windows job doesn't have the line %q", want)
		}
	}
}

func TestTheKeeperIsBuiltInTheGateAndItsNativeTestsRunOnlyInTheWindowsWorkflow(t *testing.T) {
	t.Parallel()
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	stack := readRepoFile(t, ".github/workflows/windows-stack.yml")
	for _, want := range []string{"-ldflags=-H=windowsgui", "taskto-node.exe"} {
		for name, text := range map[string]string{"ci.yml": ci, "windows-stack.yml": stack} {
			if !strings.Contains(text, want) {
				t.Errorf("%s doesn't contain %q", name, want)
			}
		}
	}
	for _, native := range []string{"TestWindows(Gate|User|Keeper)", "WindowsUser|WindowsKeeper", "ApprovalHook", "WindowsDispatches", "WindowsPolicy", "TestWindowsSocket"} {
		if strings.Contains(ci, native) {
			t.Errorf("ci.yml runs %q natively on Windows: a runner that never comes would block the release and the updater, so those tests belong to windows-stack.yml", native)
		}
	}
	for _, want := range []string{"internal/nodes/update/**", "internal/nodes/user_update*.go", "internal/nodes/node_config*.go", "cmd/taskto/node_*.go"} {
		if !strings.Contains(stack, want) {
			t.Errorf("windows-stack.yml doesn't contain %q: the Windows update and settings tests would not run for a change to them", want)
		}
	}
	for _, want := range []string{"TestWindows(Gate|User|Keeper)", "ApprovalHook", "WindowsDispatches", "WindowsPolicy", "WindowsSocket", "workflow_dispatch:", "  pull_request:"} {
		if !strings.Contains(stack, want) {
			t.Errorf("windows-stack.yml doesn't contain %q", want)
		}
	}
	if strings.Contains(stack, "branches-ignore") {
		t.Error("windows-stack.yml skips pull requests to main, so the Windows tests of a change merged there would never run")
	}
}

func TestGoGateRequiresExactlyTheSelectedJobsToPass(t *testing.T) {
	needTools(t, "bash")
	script := workflowStep(t, ".github/workflows/ci.yml", "Every Go job passed")
	for mask := range 8 {
		plan := map[string]string{"CHANGES": "success"}
		for i, job := range []string{"GO", "RACE", "WINDOWS"} {
			needed := mask&(1<<i) != 0
			plan[job+"_NEEDED"] = strconv.FormatBool(needed)
			plan[job+"_RESULT"] = "skipped"
			if needed {
				plan[job+"_RESULT"] = "success"
			}
		}
		plan["REST_RESULT"] = plan["GO_RESULT"]
		plan["CHAT_RACE_RESULT"] = plan["RACE_RESULT"]
		check := func(key, value string, want bool) {
			t.Helper()
			cmd := exec.Command("bash", "-e", "-c", script)
			cmd.Env = os.Environ()
			for k, v := range plan {
				if k == key {
					v = value
				}
				cmd.Env = append(cmd.Env, k+"="+v)
			}
			if passed := cmd.Run() == nil; passed != want {
				t.Errorf("gate with %v and %s=%s passed = %v, want %v", plan, key, value, passed, want)
			}
		}
		check("", "", true)
		for key, valid := range plan {
			if strings.HasSuffix(key, "_NEEDED") {
				check(key, "", false)
				check(key, "unknown", false)
				continue
			}
			for _, result := range []string{"success", "failure", "cancelled", "skipped", ""} {
				if result != valid {
					check(key, result, false)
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

func TestEveryRunOfTheGoTestsHasTheConnectionGuard(t *testing.T) {
	t.Parallel()
	const guarded = "go test -tags dbguard "
	for _, job := range []string{"go", "go-rest"} {
		runs := 0
		for _, l := range workflowJobLines(t, ".github/workflows/ci.yml", job) {
			if !strings.Contains(l, "go test ") || !strings.Contains(l, `-json "${targets[@]}"`) {
				continue
			}
			runs++
			if !strings.Contains(l, guarded) {
				t.Errorf("the %s job runs the tests without the guard: %s", job, strings.TrimSpace(l))
			}
		}
		if runs != 1 {
			t.Errorf("the %s job has %d runs of the tests, want 1", job, runs)
		}
	}
	if !strings.Contains(readRepoFile(t, "Makefile"), "\ncheck: lint\n\t"+guarded+"./...\n") {
		t.Error("make check runs the tests without the guard")
	}
}

func TestTheAgentIntegrationTestsHaveTheConnectionGuard(t *testing.T) {
	t.Parallel()
	guarded := false
	for _, l := range workflowJobLines(t, ".github/workflows/ci.yml", "agent-it") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "export ") && strings.HasSuffix(l, " GOFLAGS=-tags=dbguard") {
			guarded = true
		}
		if strings.HasPrefix(l, "go test ") && !guarded {
			t.Errorf("the agent-it job runs tests without the guard: %s", l)
		}
	}
	if !guarded {
		t.Error("the agent-it job never sets the guard")
	}
	if !strings.Contains(readRepoFile(t, "Makefile"), "\nagent-it: export GOFLAGS = -tags=dbguard\n") {
		t.Error("make agent-it runs the tests without the guard")
	}
}

func TestTheConnectionGuardsOwnFilesAreLinted(t *testing.T) {
	t.Parallel()
	const run = "golangci-lint run --build-tags dbguard "
	var linted []string
	for _, l := range workflowJobLines(t, ".github/workflows/ci.yml", "lint") {
		if _, packages, found := strings.Cut(l, run); found {
			linted = strings.Fields(packages)
		}
	}
	if !strings.Contains(readRepoFile(t, "Makefile"), "\n\t$(GOLANGCI_LINT) run --build-tags dbguard "+strings.Join(linted, " ")+"\n") {
		t.Errorf("make lint doesn't lint what the lint job does with the guard: %v", linted)
	}
	root := os.DirFS(filepath.Join("..", ".."))
	for _, top := range []string{"cmd", "internal"} {
		err := fs.WalkDir(root, top, func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || path.Ext(name) != ".go" {
				return err
			}
			text, err := fs.ReadFile(root, name)
			if err != nil || !strings.HasPrefix(string(text), "//go:build dbguard\n") {
				return err
			}
			dir := "./" + path.Dir(name)
			if !slices.ContainsFunc(linted, func(p string) bool {
				base, all := strings.CutSuffix(p, "/...")
				return dir == p || all && (dir == base || strings.HasPrefix(dir, base+"/"))
			}) {
				t.Errorf("%s has files that only the guard builds and is not linted with its tag", dir)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func fixtureName(request string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' {
			return r
		}
		return '_'
	}, request)
}

type fakeAPI struct {
	dir      string
	fixtures string
	log      string
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	needTools(t, "jq")
	f := &fakeAPI{dir: t.TempDir(), fixtures: t.TempDir()}
	f.log = filepath.Join(f.dir, "calls.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_GH_LOG"
case "$1 $2" in
"run cancel") [ -z "$FAKE_CANCEL_FAILS" ] ;;
"api repos/"*)
	fixture="$FAKE_GH_FIXTURES/$(printf '%s' "$2" | tr -c 'A-Za-z0-9.' '_')"
	[ -f "$fixture" ] || exit 1
	shift 2
	if [ "$1" = "--jq" ]; then
		jq -r "$2" "$fixture"
	else
		cat "$fixture"
	fi
	;;
*) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(f.dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fakeAPI) answer(t *testing.T, request, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.fixtures, fixtureName(request)), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeAPI) branchHead(t *testing.T, repo, branch, sha string) {
	t.Helper()
	f.answer(t, "repos/"+repo+"/git/ref/heads/"+branch, `{"ref":"refs/heads/`+branch+`","node_id":"REF_x","url":"https://api.example.test/ref","object":{"sha":"`+sha+`","type":"commit","url":"https://api.example.test/commit"}}`)
}

func (f *fakeAPI) run(t *testing.T, script, dir string, env ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", "-e", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+f.dir+string(os.PathListSeparator)+os.Getenv("PATH"), "FAKE_GH_LOG="+f.log, "FAKE_GH_FIXTURES="+f.fixtures)
	cmd.Env = append(cmd.Env, env...)
	_, err := cmd.CombinedOutput()
	calls, _ := os.ReadFile(f.log)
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
			api := newFakeAPI(t)
			api.branchHead(t, "o/r", "main", newest)
			api.branchHead(t, "o/r", "feature", strings.Repeat("e", 40))
			calls, err := api.run(t, script, t.TempDir(),
				"GITHUB_SHA="+commits[i], "GITHUB_RUN_ID=run-"+commits[i][:1], "GH_REPO=o/r")
			if err != nil {
				t.Fatalf("the step failed for %s: %v", commits[i][:1], err)
			}
			if want := "api repos/o/r/git/ref/heads/main --jq .object.sha\n"; !strings.Contains(calls, want) {
				t.Errorf("the step of %s didn't ask for %q: %q", commits[i][:1], want, calls)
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
	other := strings.Repeat("b", 40)
	for name, head := range map[string]string{
		"the head is this commit": sha,
		"the API fails":           "",
		"the answer is empty":     `{"object":{"sha":""}}`,
		"the answer isn't a SHA":  `{"object":{"sha":"refs/heads/other"}}`,
		"the answer has no sha":   `{"object":{}}`,
	} {
		api := newFakeAPI(t)
		switch {
		case head == sha:
			api.branchHead(t, "o/r", "main", sha)
		case head != "":
			api.answer(t, "repos/o/r/git/ref/heads/main", head)
		}
		api.branchHead(t, "o/r", "feature", other)
		calls, err := api.run(t, script, t.TempDir(), "GITHUB_SHA="+sha, "GITHUB_RUN_ID=run-a", "GH_REPO=o/r")
		if err != nil {
			t.Errorf("%s: the step failed: %v", name, err)
		}
		if strings.Contains(calls, "run cancel") {
			t.Errorf("%s: the run cancelled itself", name)
		}
	}
	api := newFakeAPI(t)
	api.branchHead(t, "o/r", "main", other)
	calls, err := api.run(t, script, t.TempDir(), "GITHUB_SHA="+sha, "GITHUB_RUN_ID=run-a", "GH_REPO=o/r", "FAKE_CANCEL_FAILS=1")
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
	env := []string{"VERSION=v1.0.1", "MANUAL_UPGRADE=false", "NOTES=", "CHANGELOG=Invoices can be paid by link.", "GITHUB_SHA=" + sha, "GH_REPO=o/r"}
	request := "repos/o/r/actions/workflows/ci.yml/runs?head_sha=" + sha + "&event=push&status=success"
	for count, passes := range map[int]bool{0: false, 1: true, 2: true} {
		runs := make([]string, count)
		for i := range runs {
			runs[i] = `{"id":` + strconv.Itoa(1000+i) + `,"event":"push","status":"completed","conclusion":"success","head_sha":"` + sha + `"}`
		}
		api := newFakeAPI(t)
		api.answer(t, request, `{"total_count":`+strconv.Itoa(count)+`,"workflow_runs":[`+strings.Join(runs, ",")+`]}`)
		api.answer(t, "repos/o/r/actions/workflows/ci.yml/runs?head_sha="+sha+"&event=push", `{"total_count":3,"workflow_runs":[{"id":1,"conclusion":"cancelled"},{"id":2,"conclusion":"cancelled"},{"id":3,"conclusion":"failure"}]}`)
		_, err := api.run(t, script, repo, env...)
		if passed := err == nil; passed != passes {
			t.Errorf("with %d successful push runs of the commit, the step passed = %v", count, passed)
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

func TestCIParallelSuitesPropagateEveryFailure(t *testing.T) {
	needTools(t, "bash", "grep", "paste", "sed")
	const shim = `#!/bin/sh
case "$*" in
  "test -race -c "*) exit 0 ;;
  "run .github/scripts/race-tests.go "*) shift 2; exec "$RACE_TESTS" "$@" ;;
  *"-test.run="*"-test.skip="*) part=second; echo "${2#*=}" > "$RUNNER_TEMP/second"; echo "${3#*=}" > "$RUNNER_TEMP/second-skips" ;;
  *"-test.run="*) part=first; echo "${2#*=}" > "$RUNNER_TEMP/first" ;;
  *"-test.skip="*) part=rest; echo "${2#*=}" > "$RUNNER_TEMP/rest" ;;
  *"./internal/agentrt/"*) part=sidecar ;;
  *"./internal/conversations/"*) part=conversations ;;
  *"./internal/loadtest/"*) part=loadtest ;;
  *"./cmd/taskto/"*) part=server ;;
  *) exit 2 ;;
esac
echo "$part" >> "$RUNNER_TEMP/calls"
[ "$FAIL" != "$part" ]
`
	runner := buildRaceTests(t)
	for _, suite := range []struct {
		step  string
		parts []string
	}{
		{"go test -race (CLI accounts)", []string{"first", "rest", "second"}},
		{"go test -race (conversations)", []string{"first", "rest", "second"}},
		{"Agent integration tests", []string{"conversations", "loadtest", "server", "sidecar"}},
	} {
		script := workflowStep(t, ".github/workflows/ci.yml", suite.step)
		for _, fail := range append(suite.parts, "") {
			dir := t.TempDir()
			for _, name := range []string{"go", "accounts.test", "conversations.test"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(shim), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("bash", "-e", "-c", script)
			cmd.Dir = filepath.Join("..", "..")
			cmd.Env = append(os.Environ(), "RUNNER_TEMP="+dir, "RACE_TESTS="+runner, "FAIL="+fail, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if (err == nil) != (fail == "") {
				t.Fatalf("%s with failure %q: %v\n%s", suite.step, fail, err, out)
			}
			read := func(name string) string {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				return strings.TrimSpace(string(data))
			}
			calls := strings.Fields(read("calls"))
			slices.Sort(calls)
			if !slices.Equal(calls, suite.parts) {
				t.Fatalf("%s ran %v, want %v", suite.step, calls, suite.parts)
			}
			if suite.parts[0] == "first" && (read("first") == "" || read("second") == "" || read("second-skips") != read("first") || read("rest") != read("first")+"|"+read("second")) {
				t.Fatal("the three race runs need complementary filters")
			}
		}
	}
}

func TestASkippedTestOfTheOfficialGalleryFailsItsJob(t *testing.T) {
	t.Parallel()
	const script = ".github/scripts/gallery-tests.sh"
	steps := strings.Join(workflowJobLines(t, ".github/workflows/ci.yml", "go-rest"), "\n")
	if !strings.Contains(steps, "        run: "+script+" go-test.json") {
		t.Error("the go-rest job doesn't ask whether the gallery's tests ran")
	}
	repo := t.TempDir()
	source := "package x\n\nfunc TestOfficialOne(t *testing.T) {}\n\nfunc TestContractSkillTwo(t *testing.T) {}\n"
	if err := os.WriteFile(filepath.Join(repo, "x_test.go"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "x_test.go"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	path, err := filepath.Abs(filepath.Join("..", "..", script))
	if err != nil {
		t.Fatal(err)
	}
	line := func(action, name string) string {
		return `{"Action":"` + action + `","Package":"x","Test":"` + name + `"}` + "\n"
	}
	one, two := line("pass", "TestOfficialOne"), line("pass", "TestContractSkillTwo")
	for name, c := range map[string]struct {
		results string
		passes  bool
	}{
		"both ran":            {one + two, true},
		"one was skipped":     {one + line("skip", "TestContractSkillTwo"), false},
		"a part was skipped":  {one + line("skip", "TestContractSkillTwo/part") + two, false},
		"one is missing":      {one, false},
		"one failed":          {one + line("fail", "TestContractSkillTwo"), false},
		"another was skipped": {one + two + line("skip", "TestOther"), true},
	} {
		results := filepath.Join(repo, strings.ReplaceAll(name, " ", "-")+".json")
		if err := os.WriteFile(results, []byte(c.results), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", path, results)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if (err == nil) != c.passes {
			t.Errorf("%s: passes = %v, want %v\n%s", name, err == nil, c.passes, out)
		}
	}
}

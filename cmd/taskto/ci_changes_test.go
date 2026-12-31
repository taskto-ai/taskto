package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

type changesRun struct {
	result string
	out    map[string]string
}

type conditionParser struct {
	t      *testing.T
	tokens []string
	pos    int
	run    changesRun
}

var conditionToken = regexp.MustCompile(`&&|\|\||==|!=|!|\(|\)|'[^']*'|[A-Za-z_][A-Za-z0-9_.]*(?:\(\))?`)

var statusFunction = regexp.MustCompile(`\b(?:always|cancelled|failure|success)\(\)`)

func evalCondition(t *testing.T, expr string, run changesRun) bool {
	t.Helper()
	expr = strings.TrimSpace(expr)
	expr = strings.TrimSuffix(strings.TrimPrefix(expr, "${{"), "}}")
	p := &conditionParser{t: t, tokens: conditionToken.FindAllString(expr, -1), run: run}
	got := p.or()
	if p.pos != len(p.tokens) {
		t.Fatalf("the condition %q has more than the evaluator reads", expr)
	}
	return got
}

func evalJobCondition(t *testing.T, expr string, run changesRun) bool {
	t.Helper()
	got := evalCondition(t, expr, run)
	if !statusFunction.MatchString(expr) {
		return run.result == "success" && got
	}
	return got
}

func (p *conditionParser) peek() string {
	if p.pos < len(p.tokens) {
		return p.tokens[p.pos]
	}
	return ""
}

func (p *conditionParser) or() bool {
	got := p.and()
	for p.peek() == "||" {
		p.pos++
		next := p.and()
		got = got || next
	}
	return got
}

func (p *conditionParser) and() bool {
	got := p.unary()
	for p.peek() == "&&" {
		p.pos++
		next := p.unary()
		got = got && next
	}
	return got
}

func (p *conditionParser) unary() bool {
	switch tok := p.peek(); tok {
	case "!":
		p.pos++
		return !p.unary()
	case "(":
		p.pos++
		got := p.or()
		if p.peek() != ")" {
			p.t.Fatalf("a condition's parenthesis isn't closed: %v", p.tokens)
		}
		p.pos++
		return got
	case "cancelled()":
		p.pos++
		return false
	case "always()":
		p.pos++
		return true
	}
	left := p.peek()
	p.pos++
	op := p.peek()
	p.pos++
	right := strings.Trim(p.peek(), "'")
	p.pos++
	var value string
	switch {
	case left == "needs.changes.result":
		value = p.run.result
	case strings.HasPrefix(left, "needs.changes.outputs."):
		value = p.run.out[strings.TrimPrefix(left, "needs.changes.outputs.")]
	default:
		p.t.Fatalf("the condition reads %q, which the evaluator doesn't know", left)
	}
	switch op {
	case "==":
		return value == right
	case "!=":
		return value != right
	}
	p.t.Fatalf("the condition uses %q, which the evaluator doesn't know", op)
	return false
}

var scopeFlags = strings.Fields("quick go web e2e golint race windows agent isolation service network install backup")

func changesRuns() []changesRun {
	var runs []changesRun
	for _, result := range []string{"success", "failure", "cancelled", "skipped"} {
		runs = append(runs, changesRun{result, nil}, changesRun{result, map[string]string{"quick": "true", "web": "true"}})
		for _, selected := range scopeFlags {
			out := make(map[string]string)
			for _, flag := range scopeFlags {
				out[flag] = strconv.FormatBool(flag == selected)
			}
			runs = append(runs, changesRun{result, out})
		}
	}
	return runs
}

func (r changesRun) needs(flag string) bool {
	return r.result != "success" || r.out[flag] != "false"
}

func conditionOf(lines []string, indent string) (string, bool) {
	for _, l := range lines {
		if rest, ok := strings.CutPrefix(l, indent+"if: "); ok {
			return rest, true
		}
	}
	return "", false
}

func workflowSteps(job []string) [][]string {
	var steps [][]string
	for _, l := range job {
		if strings.HasPrefix(l, "      - ") {
			steps = append(steps, nil)
		}
		if len(steps) > 0 {
			steps[len(steps)-1] = append(steps[len(steps)-1], l)
		}
	}
	return steps
}

func TestCIChangedEveryRequiredCheckRunsInFullWhenThePathsJobDidNotSucceed(t *testing.T) {
	t.Parallel()
	const workflow = ".github/workflows/ci.yml"
	checks := map[string]string{
		"go":                "go",
		"go-rest":           "go",
		"go-race":           "race",
		"go-race-chat":      "race",
		"go-windows":        "windows",
		"js":                "web",
		"web-e2e":           "e2e",
		"agent-it":          "agent",
		"cli-isolation":     "isolation",
		"node-user-service": "service",
		"worker-network":    "network",
		"backup-it":         "backup",
	}
	for job, flag := range checks {
		cond, ok := conditionOf(workflowJobLines(t, workflow, job), "    ")
		if !ok {
			t.Errorf("the %s job has no condition", job)
			continue
		}
		for _, run := range changesRuns() {
			want := run.needs(flag)
			switch job {
			case "worker-network":
				want = want || run.needs("install")
			case "js":
				want = want && (run.result != "success" || run.out["quick"] != "true")
			}
			if got := evalJobCondition(t, cond, run); got != want {
				t.Errorf("the %s job with changes %q and outputs %v runs = %v, want %v", job, run.result, run.out, got, want)
			}
		}
	}
	if cond, ok := conditionOf(workflowJobLines(t, workflow, "gitleaks"), "    "); ok {
		t.Errorf("the gitleaks job has the condition %q, and its check is required", cond)
	}
	cond, ok := conditionOf(workflowJobLines(t, workflow, "lint"), "    ")
	if !ok {
		t.Fatal("the lint job has no condition: it is skipped when the paths job didn't succeed")
	}
	for _, run := range changesRuns() {
		if !evalJobCondition(t, cond, run) {
			t.Errorf("the lint job is skipped with changes %q and outputs %v, and its check is required", run.result, run.out)
		}
	}
}

func TestCIChangedLintStepsRunInFullWhenThePathsJobDidNotSucceed(t *testing.T) {
	t.Parallel()
	steps := workflowSteps(workflowJobLines(t, ".github/workflows/ci.yml", "lint"))
	rules := map[string]func(changesRun) bool{
		"- uses: actions/checkout@":            func(changesRun) bool { return true },
		"- uses: actions/setup-go@":            func(changesRun) bool { return true },
		"- name: Cache golangci-lint analysis": func(r changesRun) bool { return r.needs("golint") },
		"- name: golangci-lint":                func(r changesRun) bool { return r.needs("golint") },
		"- name: Build and vet for macOS":      func(r changesRun) bool { return r.needs("golint") },
		"- name: Build and vet for Windows":    func(r changesRun) bool { return r.needs("golint") },
		"- name: References":                   func(changesRun) bool { return true },
		"- name: Cross-tree guard": func(r changesRun) bool {
			return r.result != "success" || r.out["go"] != "true" && r.out["quick"] != "true"
		},
		"- name: shellcheck":          func(r changesRun) bool { return r.needs("go") },
		"- uses: actions/setup-node@": func(r changesRun) bool { return r.needs("web") },
		"- name: Install pnpm":        func(r changesRun) bool { return r.needs("web") },
		"- run: pnpm install":         func(r changesRun) bool { return r.needs("web") },
		"- name: Quick checks":        func(r changesRun) bool { return r.out["quick"] == "true" },
		"- name: Biome":               func(r changesRun) bool { return r.needs("web") },
	}
	seen := map[string]bool{}
	for _, step := range steps {
		head := strings.TrimSpace(step[0])
		var key string
		for k := range rules {
			if strings.HasPrefix(head, k) {
				key = k
			}
		}
		if key == "" {
			t.Errorf("the lint job has a step %q that this test doesn't know: say when it runs", head)
			continue
		}
		seen[key] = true
		cond, hasCond := conditionOf(step, "        ")
		for _, run := range changesRuns() {
			got := true
			if hasCond {
				got = evalCondition(t, cond, run)
			}
			if want := rules[key](run); got != want {
				t.Errorf("the lint step %q with changes %q and outputs %v runs = %v, want %v", head, run.result, run.out, got, want)
			}
		}
	}
	for key := range rules {
		if !seen[key] {
			t.Errorf("the lint job has no step %q", key)
		}
	}
}

func stepScript(step []string) string {
	var script []string
	in := false
	for _, l := range step {
		switch {
		case strings.HasPrefix(l, "        run: |"):
			in = true
		case strings.HasPrefix(l, "        run: "):
			return strings.TrimPrefix(l, "        run: ")
		case in && strings.HasPrefix(l, "          "):
			script = append(script, strings.TrimPrefix(l, "          "))
		case in && strings.TrimSpace(l) == "":
			script = append(script, "")
		}
	}
	return strings.Join(script, "\n")
}

func TestCIChangedTheCrossTreeGuardRunsTheTestsThatReadBothTrees(t *testing.T) {
	t.Parallel()
	steps := workflowSteps(workflowJobLines(t, ".github/workflows/ci.yml", "lint"))
	var run string
	for _, step := range steps {
		if strings.TrimSpace(step[0]) == "- name: Cross-tree guard" {
			run = stepScript(step)
		}
	}
	if run == "" {
		t.Fatal("the lint job has no Cross-tree guard step")
	}
	t.Run("the step fails when the tests fail", func(t *testing.T) {
		needTools(t, "bash")
		bin := t.TempDir()
		calls := filepath.Join(t.TempDir(), "calls")
		shim := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + calls + "\nexit 1\n"
		if err := os.WriteFile(filepath.Join(bin, "go"), []byte(shim), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-e", "-c", run)
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Errorf("the step succeeds when go test fails:\n%s", out)
		}
		raw, err := os.ReadFile(calls)
		if err != nil {
			t.Fatalf("the step never ran go: %v", err)
		}
		got := strings.Fields(string(raw))
		if len(got) == 0 || got[0] != "test" || got[len(got)-1] != "./cmd/taskto" || strings.Count(string(raw), "\n") != 1 {
			t.Errorf("the step ran %q, want one go test of ./cmd/taskto", raw)
		}
	})
	if !strings.Contains(run, "./cmd/taskto") {
		t.Errorf("the guard step doesn't run cmd/taskto's tests:\n%s", run)
	}
	m := regexp.MustCompile(`-run '([^']+)'`).FindStringSubmatch(run)
	if m == nil {
		t.Fatalf("the guard step has no -run pattern:\n%s", run)
	}
	var names []string
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range regexp.MustCompile(`(?m)^func (Test\w+)\(`).FindAllStringSubmatch(string(raw), -1) {
			names = append(names, n[1])
		}
	}
	for _, alt := range strings.Split(m[1], "|") {
		re := regexp.MustCompile(alt)
		found := false
		for _, n := range names {
			found = found || re.MatchString(n)
		}
		if !found {
			t.Errorf("the guard step's -run alternative %q matches no test of cmd/taskto", alt)
		}
	}
	for _, want := range []string{"TestEveryGoFileTheWebAndAgentSourcesReadRunsTheWebJobsToo", "TestEveryWebAndAgentFileTheGoTestsReadRunsTheGoJobsToo", "TestCIScopeSelectsTheChecksAChangeCanReach"} {
		matched := false
		for _, alt := range strings.Split(m[1], "|") {
			matched = matched || regexp.MustCompile(alt).MatchString(want)
		}
		if !matched {
			t.Errorf("the guard step's -run pattern %q doesn't run %s", m[1], want)
		}
	}
}

func TestCIChangedEveryOutputAConditionReadsIsExportedByThePathsJob(t *testing.T) {
	t.Parallel()
	const workflow = ".github/workflows/ci.yml"
	exported := map[string]string{}
	inOutputs := false
	for _, l := range workflowJobLines(t, workflow, "changes") {
		switch {
		case l == "    outputs:":
			inOutputs = true
		case inOutputs && strings.HasPrefix(l, "      ") && !strings.HasPrefix(l, "       "):
			name, value, _ := strings.Cut(strings.TrimSpace(l), ": ")
			exported[name] = value
		case inOutputs:
			inOutputs = false
		}
	}
	for _, flag := range scopeFlags {
		if want := "${{ steps.scope." + "outputs." + flag + " }}"; exported[flag] != want {
			t.Errorf("the changes job exports %s as %q, want %q", flag, exported[flag], want)
		}
	}
	scope := false
	for _, step := range workflowSteps(workflowJobLines(t, workflow, "changes")) {
		for _, l := range step {
			scope = scope || l == "        id: scope"
		}
	}
	if !scope {
		t.Error("the changes job has no step with the id scope, which its outputs read")
	}
	read := regexp.MustCompile(`needs\.changes\.outputs\.([A-Za-z0-9_-]+)`)
	var reads int
	for _, m := range read.FindAllStringSubmatch(readRepoFile(t, workflow), -1) {
		reads++
		if _, ok := exported[m[1]]; !ok {
			t.Errorf("a condition reads needs.changes.outputs.%s, which the changes job doesn't export", m[1])
		}
	}
	if reads == 0 {
		t.Error("no condition reads the changes job's outputs: the pattern is broken")
	}
}

func runChangesStep(t *testing.T, event string, changed map[string]string, parents int) string {
	t.Helper()
	script := workflowStep(t, ".github/workflows/ci.yml", "Select checks for the changed paths")
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=ci", "-c", "user.email=ci@example.invalid", "-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, text string, mode os.FileMode) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write(".github/scripts/ci-scope.sh", readRepoFile(t, ".github/scripts/ci-scope.sh"), 0o755)
	write("README.txt", "base\n", 0o644)
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	base := ""
	if event == "merge_group" && parents > 0 {
		rev := exec.Command("git", "rev-parse", "HEAD")
		rev.Dir = dir
		raw, err := rev.Output()
		if err != nil {
			t.Fatal(err)
		}
		base = strings.TrimSpace(string(raw))
	}
	switch parents {
	case 1:
		for name, text := range changed {
			write(name, text, 0o644)
		}
		git("add", "-A")
		git("commit", "-q", "--allow-empty", "-m", "change")
	case 2:
		git("switch", "-q", "-c", "side")
		for name, text := range changed {
			write(name, text, 0o644)
		}
		git("add", "-A")
		git("commit", "-q", "-m", "change")
		git("switch", "-q", "main")
		write("deploy/worker-firewall.sh", "earlier entry\n", 0o644)
		git("add", "-A")
		git("commit", "-q", "-m", "main moved")
		git("merge", "-q", "--no-ff", "-m", "merge", "side")
	}
	outFile := filepath.Join(t.TempDir(), "output")
	cmd := exec.Command("bash", "-e", "-c", script)
	cmd.Dir = dir
	draft := event == "draft"
	if draft {
		event = "pull_request"
	}
	cmd.Env = append(os.Environ(), "EVENT="+event, "DRAFT="+strconv.FormatBool(draft), "QUEUE_BASE="+base, "GITHUB_OUTPUT="+outFile)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the step for %s failed: %v\n%s", event, err, out)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	values := strings.Fields(string(raw))
	if len(values) != len(scopeFlags) {
		t.Fatalf("unexpected outputs %q", raw)
	}
	var enabled []string
	for i, flag := range scopeFlags {
		switch values[i] {
		case flag + "=true":
			enabled = append(enabled, flag)
		case flag + "=false":
		default:
			t.Fatalf("bad output for %s in %q", flag, raw)
		}
	}
	return strings.Join(enabled, " ")
}

func TestCIChangedChecksTheWholeQueueEntryAndAlwaysRunsEverythingOnMain(t *testing.T) {
	needTools(t, "bash", "git")
	const (
		everything = "go web e2e golint race windows agent isolation service network install backup"
		docsOnly   = "quick"
		webOnly    = "web e2e"
	)
	goChange := map[string]string{"docs/api.md": "a doc\n"}
	webChange := map[string]string{"web/src/x.ts": "export {}\n"}
	cases := []struct {
		event   string
		changed map[string]string
		parents int
		want    string
	}{
		{"draft", goChange, 2, "quick"},
		{"draft", webChange, 2, "quick web"},
		{"draft", map[string]string{"internal/apps/app.go": "package apps", "web/src/a.ts": "export {}"}, 2, "quick web"},
		{"draft", nil, 1, everything},
		{"draft", goChange, 0, everything},
		{"pull_request", goChange, 2, docsOnly},
		{"pull_request", webChange, 2, webOnly},
		{"pull_request", goChange, 1, docsOnly},
		{"pull_request", nil, 1, everything},
		{"pull_request", goChange, 0, everything},
		{"push", goChange, 1, everything},
		{"push", goChange, 2, everything},
		{"push", webChange, 2, everything},
		{"merge_group", goChange, 2, "go network"},
		{"merge_group", webChange, 2, "go web e2e network"},
		{"merge_group", webChange, 1, webOnly},
		{"merge_group", nil, 1, everything},
		{"merge_group", nil, 0, everything},
		{"workflow_dispatch", goChange, 1, everything},
	}
	for _, c := range cases {
		if got := runChangesStep(t, c.event, c.changed, c.parents); got != c.want {
			t.Errorf("the step on %s with %d parents and %v gives %q, want %q", c.event, c.parents, c.changed, got, c.want)
		}
	}
}

func TestCIMacOSJobIsAWorkflowOfItsOwnSoItCannotBlockReleasesOrUpdates(t *testing.T) {
	t.Parallel()
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	if strings.Contains(ci, "macos-") {
		t.Error("ci.yml has a macOS job: the release and the updater need a successful run of the whole workflow, so a macOS runner that never comes would block both")
	}
	macos := readRepoFile(t, ".github/workflows/ci-macos.yml")
	for _, want := range []string{"name: CI macOS", "runs-on: macos-26", "timeout-minutes:"} {
		if !strings.Contains(macos, want) {
			t.Errorf("ci-macos.yml lacks %q", want)
		}
	}
	for _, file := range []string{".github/workflows/release.yml", "deploy/taskto-update.sh"} {
		if got := readRepoFile(t, file); strings.Contains(got, "ci-macos.yml") {
			t.Errorf("%s reads the macOS workflow, which is advisory", file)
		}
		if got := readRepoFile(t, file); !strings.Contains(got, "workflows/ci.yml/runs") {
			t.Errorf("%s no longer reads the ci.yml runs", file)
		}
	}
}

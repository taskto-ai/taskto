package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestCIChangedDraftsRunAgainWhenReady(t *testing.T) {
	for _, name := range []string{"ci", "browser", "ci-macos", "desktop", "desktop-packages", "images", "windows-stack"} {
		var workflow struct {
			On struct {
				PR struct {
					Types []string `yaml:"types"`
				} `yaml:"pull_request"`
			} `yaml:"on"`
			Jobs map[string]struct {
				If    string
				Needs any
			}
		}
		if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github/workflows/"+name+".yml")), &workflow); err != nil {
			t.Fatal(err)
		}
		for _, event := range []string{"opened", "synchronize", "reopened", "ready_for_review", "converted_to_draft"} {
			if !slices.Contains(workflow.On.PR.Types, event) {
				t.Errorf("%s doesn't handle %s", name, event)
			}
		}
		for id, job := range workflow.Jobs {
			if name != "ci" && (job.Needs == nil || strings.Contains(job.If, "cancelled()")) && !strings.Contains(job.If, "!github.event.pull_request.draft") {
				t.Errorf("%s starts %s on a draft", name, id)
			}
		}
	}
}

func TestCIChangedSixRunnersCoverTheWorkflow(t *testing.T) {
	// Every job belongs to one sequence. Even with arbitrary start times,
	// at most one job in each sequence can hold a runner.
	var workflow struct {
		Jobs map[string]struct {
			Needs    yaml.Node
			Strategy struct {
				Matrix   yaml.Node
				Parallel int `yaml:"max-parallel"`
			}
		}
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github/workflows/ci.yml")), &workflow); err != nil {
		t.Fatal(err)
	}
	needs := func(id string) []string {
		job, ok := workflow.Jobs[id]
		if !ok {
			t.Fatalf("missing %s", id)
		}
		if job.Needs.Kind == yaml.ScalarNode {
			return []string{job.Needs.Value}
		}
		var ids []string
		if err := job.Needs.Decode(&ids); err != nil {
			t.Fatal(err)
		}
		return ids
	}
	gate := needs("go-gate")
	seen := map[string]bool{"go-gate": true}
	for _, sequence := range [6][]string{
		{"changes", "web-e2e"},
		{"gitleaks", "go", "agent-it"},
		{"lint", "go-windows"},
		{"go-rest", "js"},
		{"superseded", "go-race", "cli-isolation", "worker-network"},
		{"go-race-chat", "node-user-service", "backup-it"},
	} {
		for i, id := range sequence {
			seen[id] = true
			if i > 0 && !slices.Contains(needs(id), sequence[i-1]) {
				t.Errorf("%s can run alongside %s", id, sequence[i-1])
			}
			if id != "superseded" && !slices.Contains(gate, id) {
				t.Errorf("the gate doesn't wait for %s", id)
			}
		}
	}
	for id, job := range workflow.Jobs {
		if !seen[id] || job.Strategy.Matrix.Kind != 0 && job.Strategy.Parallel != 1 {
			t.Errorf("%s needs its own runner", id)
		}
	}
	if workflow.Jobs["go-windows"].Strategy.Parallel != 1 {
		t.Error("the Windows matrix can occupy more than one runner")
	}
}

func TestGoGateRejectsMissingOrFailedIntegrations(t *testing.T) {
	needTools(t, "bash", "jq")
	script := workflowStep(t, ".github/workflows/ci.yml", "Every selected integration passed")
	plan := map[string]string{}
	for _, flag := range scopeFlags {
		plan[flag] = "false"
	}
	results := map[string]any{"changes": map[string]any{"outputs": plan}}
	set := func(job, result string) { results[job] = map[string]string{"result": result} }
	set("lint", "success")
	set("gitleaks", "success")
	for _, job := range []string{"js", "web-e2e", "agent-it", "cli-isolation", "node-user-service", "worker-network", "backup-it"} {
		set(job, "skipped")
	}
	check := func(want bool) {
		t.Helper()
		raw, err := json.Marshal(results)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-e", "-c", script)
		cmd.Env = append(os.Environ(), "RESULTS="+string(raw))
		if out, err := cmd.CombinedOutput(); (err == nil) != want {
			t.Fatalf("want pass=%v for %s, got %v %s", want, raw, err, out)
		}
	}
	plan["quick"], plan["web"] = "true", "true"
	check(true)
	plan["quick"] = "false"
	check(false)
	set("js", "success")
	check(true)
	for _, pair := range [][2]string{{"e2e", "web-e2e"}, {"agent", "agent-it"}, {"isolation", "cli-isolation"}, {"service", "node-user-service"}, {"backup", "backup-it"}, {"install", "worker-network"}, {"network", "worker-network"}} {
		flag, job := pair[0], pair[1]
		plan[flag] = "true"
		for _, result := range []string{"skipped", "failure", "cancelled", "success"} {
			set(job, result)
			check(result == "success")
		}
		set(job, "skipped")
		plan[flag] = "false"
	}
	delete(plan, "install")
	check(false)
}

func TestCIChangedQuickChecksFollowTheFiles(t *testing.T) {
	needTools(t, "bash", "git", "sed", "paste")
	dir := t.TempDir()
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=ci", "-c", "user.email=ci@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	write("quick", readRepoFile(t, ".github/scripts/ci-quick.sh"))
	write("go", "#!/bin/sh\nif [ \"$1\" = list ]; then echo example.test/config; exit 0; fi\necho go \"$@\"\nexit \"${FAIL:-0}\"\n")
	write("pnpm", "#!/bin/sh\necho pnpm \"$@\"\n")
	write("internal/config/guide_test.go", "func TestGuide(t *testing.T) { read(\"../../docs/install.md\") }\n")
	write("cmd/taskto/doc_test.go", "func TestOther(t *testing.T) { read(\"docs/other.md\") }\n")
	write("internal/agenttools/class_test.go", "func TestPolicy(t *testing.T) { join(\"docs\", \"policy.md\") }\n")
	write("docs/policy.md", "old")
	commit := func() { git("add", "-A"); git("commit", "-qm", "change") }
	commit()
	run := func(draft, web, fail string) string {
		t.Helper()
		// Catch use of mapfile, absent from macOS Bash, on Linux too.
		cmd := exec.Command("bash", "-c", "enable -n mapfile 2>/dev/null || true; source ./quick")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "RUNNER_TEMP="+dir, "DRAFT="+draft, "WEB="+web, "FAIL="+fail)
		out, err := cmd.CombinedOutput()
		if (err != nil) != (fail != "0") {
			t.Fatalf("quick checks: %v %s", err, out)
		}
		return string(out)
	}
	write("docs/prose.md", "prose")
	commit()
	if got := run("false", "false", "0"); got != "" {
		t.Errorf("prose ran %s", got)
	}
	write("docs/install.md", "changed")
	git("rm", "-q", "docs/policy.md")
	commit()
	got := run("false", "true", "0")
	for _, want := range []string{"TestGuide", "TestPolicy", "./internal/config", "./internal/agenttools", "src/settings/server.test.tsx"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	if strings.Contains(got, "TestOther") {
		t.Errorf("unrelated check ran: %s", got)
	}
	run("false", "true", "1")
	write("cmd/taskto/one_test.go", "func TestOne(t *testing.T) {}\n")
	write("internal/config/options.go", "package config")
	write("web/src/a test.test.tsx", "")
	commit()
	got = run("true", "true", "0")
	for _, want := range []string{"go build", "-tags dbguard", "^(TestOne)$", "-timeout 10m example.test/config", "pnpm run typecheck", "vitest run ./src/a test.test.tsx"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
}

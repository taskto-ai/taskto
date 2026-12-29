package main

import (
	"go/build/constraint"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type macosTriggers struct {
	On struct {
		Push struct {
			Paths []string `yaml:"paths"`
		} `yaml:"push"`
		PullRequest struct {
			Paths []string `yaml:"paths"`
		} `yaml:"pull_request"`
	} `yaml:"on"`
}

func readMacosTriggers(t *testing.T) macosTriggers {
	t.Helper()
	var triggers macosTriggers
	if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github/workflows/ci-macos.yml")), &triggers); err != nil {
		t.Fatal(err)
	}
	return triggers
}

func coveredByPaths(paths []string, name string) bool {
	return slices.ContainsFunc(paths, func(p string) bool {
		dir, whole := strings.CutSuffix(p, "/**")
		return p == name || whole && (name == dir || strings.HasPrefix(name, dir+"/"))
	})
}

func namesDarwin(t *testing.T, file string) bool {
	t.Helper()
	if strings.HasSuffix(file, "_darwin.go") || strings.HasSuffix(file, "_darwin_arm64.go") {
		return true
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(raw)) {
		if strings.HasPrefix(line, "package ") {
			return false
		}
		if constraint.IsGoBuild(line) {
			return strings.Contains(line, "darwin")
		}
	}
	return false
}

func packagesWithMacosCode(t *testing.T) []string {
	t.Helper()
	root := filepath.Join("..", "..")
	var found []string
	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return err
			}
			if namesDarwin(t, name) {
				dir, err := filepath.Rel(root, filepath.Dir(name))
				if err != nil {
					return err
				}
				found = append(found, filepath.ToSlash(dir))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

func TestAPullRequestRunsTheMacosJobsForTheCodeTheyCover(t *testing.T) {
	t.Parallel()
	paths := readMacosTriggers(t).On.PullRequest.Paths
	workflow := readRepoFile(t, ".github/workflows/ci-macos.yml")

	command := regexp.MustCompile(`(?m)^ +run: go test (.+) > go-test\.json$`).FindStringSubmatch(workflow)
	if command == nil {
		t.Fatal("ci-macos.yml has no go test command")
	}
	tested := regexp.MustCompile(`\./([a-z/]+[a-z])`).FindAllStringSubmatch(command[1], -1)
	if len(tested) < 8 {
		t.Fatalf("read only %d packages from %q", len(tested), command[1])
	}
	for _, m := range tested {
		if !coveredByPaths(paths, m[1]) {
			t.Errorf("the macOS jobs test %s, and a pull request that changes it doesn't run them", m[1])
		}
	}

	native := packagesWithMacosCode(t)
	if !slices.Contains(native, "internal/nodes") || !slices.Contains(native, "internal/hostmetrics") {
		t.Fatalf("the packages with macOS code are read wrong: %v", native)
	}
	for _, pkg := range native {
		if !coveredByPaths(paths, pkg) {
			t.Errorf("%s has code for macOS, and a pull request that changes it doesn't run the macOS jobs", pkg)
		}
	}

	for _, script := range regexp.MustCompile(`\.github/scripts/[a-z0-9-]+(\.[a-z]+)?`).FindAllString(workflow, -1) {
		if !coveredByPaths(paths, script) {
			t.Errorf("the macOS jobs use %s, and a pull request that changes it doesn't run them", script)
		}
	}
}

func TestAPullRequestSkipsTheMacosJobsForOtherCodeAndMainNeverDoes(t *testing.T) {
	t.Parallel()
	on := readMacosTriggers(t).On
	if !slices.Contains(on.Push.Paths, "**.go") {
		t.Error("a push to main no longer runs the macOS jobs for every Go change, which is where a break through a shared package shows")
	}
	for _, name := range []string{"internal/boards", "internal/apps", "internal/knowledge", "web/src/App.tsx", "docs/api.md"} {
		if coveredByPaths(on.PullRequest.Paths, name) {
			t.Errorf("a pull request that changes only %s waits for a macOS runner", name)
		}
	}
	for _, p := range on.PullRequest.Paths {
		name := strings.TrimSuffix(p, "/**")
		if strings.Contains(name, "*") {
			t.Errorf("%q is a pattern these tests can't read: name a file or a directory with /**", p)
			continue
		}
		if _, err := os.Stat(filepath.Join("..", "..", filepath.FromSlash(path.Clean(name)))); err != nil {
			t.Errorf("the pull requests' list names %s, which isn't there: %v", p, err)
		}
	}
}

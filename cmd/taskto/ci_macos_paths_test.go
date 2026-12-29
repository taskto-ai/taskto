package main

import (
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

var nodeProgramCode = []string{
	"deploy/install-node.sh",
	"internal/cliowner",
	"internal/darwinsign",
	"internal/egress",
	"internal/lockfile",
	"internal/nodeactivity",
	"internal/nodefolders",
	"internal/nodemodels",
	"internal/nodereport",
	"internal/ownport",
	"internal/privcheck",
}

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

func packagesWithMacosCode(t *testing.T) []string {
	t.Helper()
	root := filepath.Join("..", "..")
	var found []string
	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(name, "_darwin.go") {
				return err
			}
			dir, err := filepath.Rel(root, filepath.Dir(name))
			found = append(found, filepath.ToSlash(dir))
			return err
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

	var used []string
	for _, m := range regexp.MustCompile(`\./((?:cmd|internal)/[a-z/]*[a-z])`).FindAllStringSubmatch(workflow, -1) {
		used = append(used, m[1])
	}
	if !slices.Contains(used, "internal/nodes") || !slices.Contains(used, "cmd/taskto") {
		t.Fatalf("the packages the macOS jobs use are read wrong: %v", used)
	}
	for _, pkg := range used {
		if !coveredByPaths(paths, pkg) {
			t.Errorf("the macOS jobs use %s, and a pull request that changes it doesn't run them", pkg)
		}
	}

	for _, name := range nodeProgramCode {
		if !coveredByPaths(paths, name) {
			t.Errorf("a paired computer runs %s, and a pull request that changes it doesn't run the macOS jobs", name)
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
		t.Error("a push to main no longer starts the macOS jobs for every Go change, which is where a break through a shared package shows")
	}
	if i := slices.IndexFunc(on.Push.Paths, func(p string) bool { return strings.HasPrefix(p, "!") }); i >= 0 {
		t.Errorf("a push to main leaves out %s", on.Push.Paths[i])
	}
	if !slices.Contains(on.Push.Paths, "deploy/install-node.sh") {
		t.Error("a push to main that changes only the install script doesn't run the macOS jobs, which test it")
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

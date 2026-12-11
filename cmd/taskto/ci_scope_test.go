package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func ciScope(t *testing.T, paths ...string) string {
	t.Helper()
	cmd := exec.Command("bash", filepath.Join("..", "..", ".github", "scripts", "ci-scope.sh"))
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("ci-scope.sh %v: %v", paths, err)
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

func TestCIScopeSkipsOnlyTheHalfAChangeCannotReach(t *testing.T) {
	needTools(t, "bash")
	const (
		both    = "go=true web=true"
		goOnly  = "go=true web=false"
		webOnly = "go=false web=true"
	)
	cases := []struct {
		name  string
		paths []string
		want  string
	}{
		{"a web component", []string{"web/src/home/Home.tsx"}, webOnly},
		{"a web stylesheet and its test", []string{"web/src/home/Home.css", "web/src/home/home.test.tsx"}, webOnly},
		{"a web end to end test", []string{"web/e2e/app/home.e2e.mjs"}, webOnly},
		{"the translations", []string{"web/src/i18n/locales/en.json"}, both},
		{"the generated api types", []string{"web/src/api.gen.ts"}, both},
		{"a Go file", []string{"internal/boards/cards.go"}, goOnly},
		{"a Go test", []string{"cmd/taskto/main_test.go"}, goOnly},
		{"a migration", []string{"internal/db/migrations/0200_x.sql"}, goOnly},
		{"a deploy script", []string{"deploy/taskto-update.sh"}, goOnly},
		{"a doc", []string{"docs/api.md"}, goOnly},
		{"the install guide, which web tests read", []string{"docs/install.md"}, both},
		{"the readme", []string{"README.md"}, goOnly},
		{"the error codes, which the web app translates", []string{"internal/apierr/codes.go"}, both},
		{"the audit schema", []string{"internal/audit/schema.go"}, both},
		{"app fixtures the web tests read", []string{"internal/apps/testdata/expenses.surface.json"}, both},
		{"an app template", []string{"internal/apps/templates/team-tasks.json"}, both},
		{"the agent's tools", []string{"internal/agenttools/tools.json"}, both},
		{"the agent runtime", []string{"agent/src/cli.ts"}, both},
		{"a workflow", []string{".github/workflows/ci.yml"}, both},
		{"a script of CI", []string{".github/scripts/ci-scope.sh"}, both},
		{"the Go module", []string{"go.mod"}, both},
		{"the lockfile", []string{"pnpm-lock.yaml"}, both},
		{"the root package", []string{"package.json"}, both},
		{"the Makefile", []string{"Makefile"}, both},
		{"the Dockerfile", []string{"Dockerfile"}, both},
		{"a path the script doesn't know", []string{"something/new.txt"}, both},
		{"no path at all", nil, both},
		{"web and Go together", []string{"web/src/home/Home.tsx", "internal/boards/cards.go"}, both},
		{"web and a doc", []string{"web/src/home/Home.tsx", "docs/api.md"}, both},
		{"two web files and a web-only file", []string{"web/src/a.ts", "web/src/b.ts", "web/e2e/x.mjs"}, webOnly},
	}
	for _, c := range cases {
		if got := ciScope(t, c.paths...); got != c.want {
			t.Errorf("%s: %v gives %q, want %q", c.name, c.paths, got, c.want)
		}
	}
}

func TestCIScopeRunsEverythingOnAnEmptyChange(t *testing.T) {
	needTools(t, "bash")
	if got := ciScope(t); got != "go=true web=true" {
		t.Errorf("an empty list gives %q", got)
	}
}

var (
	goTreeRead   = regexp.MustCompile(`(?:\.\./)+((?:internal|cmd|deploy|docs)/[A-Za-z0-9_./-]*[A-Za-z0-9_]\.[A-Za-z0-9]+)`)
	goTreeQuoted = regexp.MustCompile(`['"](internal/[A-Za-z0-9_./-]+\.[A-Za-z0-9]+)['"]`)
	webTreeRead  = regexp.MustCompile(`(?:\.\./)+((?:web|agent)/[A-Za-z0-9_./-]*)`)
)

func walkFiles(t *testing.T, dir string, skipDirs []string, suffixes []string, visit func(path, text string)) {
	t.Helper()
	root, err := os.OpenRoot(filepath.Join("..", "..", filepath.FromSlash(dir)))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if slices.Contains(skipDirs, d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		for _, suffix := range suffixes {
			if strings.HasSuffix(path, suffix) {
				raw, err := fs.ReadFile(root.FS(), path)
				if err != nil {
					return err
				}
				visit(dir+"/"+path, string(raw))
				return nil
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEveryGoFileTheWebAndAgentSourcesReadRunsTheWebJobsToo(t *testing.T) {
	needTools(t, "bash")
	skip := []string{"node_modules", "dist", "e2e-results", "spike", "licenses"}
	suffixes := []string{".ts", ".tsx", ".mjs", ".js"}
	seen := map[string]string{}
	for _, root := range []string{"web", "agent"} {
		walkFiles(t, root, skip, suffixes, func(path, text string) {
			for _, re := range []*regexp.Regexp{goTreeRead, goTreeQuoted} {
				for _, m := range re.FindAllStringSubmatch(text, -1) {
					seen[m[1]] = path
				}
			}
		})
	}
	if len(seen) == 0 {
		t.Fatal("no file of the Go tree is read by the web or agent sources: the pattern or the walk is broken")
	}
	for read, from := range seen {
		if got := ciScope(t, read); !strings.HasSuffix(got, "web=true") {
			t.Errorf("%s reads %s, which .github/scripts/ci-scope.sh says needs %q: list it there as a path that runs both halves", from, read, got)
		}
	}
}

func TestEveryWebAndAgentFileTheGoTestsReadRunsTheGoJobsToo(t *testing.T) {
	needTools(t, "bash")
	skip := []string{"node_modules", "dist", "testdata"}
	seen := map[string]string{}
	for _, root := range []string{"internal", "cmd"} {
		walkFiles(t, root, skip, []string{"_test.go"}, func(path, text string) {
			for _, m := range webTreeRead.FindAllStringSubmatch(text, -1) {
				read := m[1]
				if strings.HasSuffix(read, "/") {
					read += "x"
				}
				seen[read] = path
			}
		})
	}
	if len(seen) == 0 {
		t.Fatal("no file of the web or agent tree is read by the Go tests: the pattern or the walk is broken")
	}
	for read, from := range seen {
		if got := ciScope(t, read); !strings.HasPrefix(got, "go=true") {
			t.Errorf("%s reads %s, which .github/scripts/ci-scope.sh says needs %q: list it there as a path that runs both halves", from, read, got)
		}
	}
}

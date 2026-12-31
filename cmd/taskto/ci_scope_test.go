package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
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
	var on []string
	for _, line := range strings.Fields(string(out)) {
		if name, ok := strings.CutSuffix(line, "=true"); ok {
			on = append(on, name)
		}
	}
	return strings.Join(on, " ")
}

func TestCIScopeSelectsTheChecksAChangeCanReach(t *testing.T) {
	needTools(t, "bash")
	const (
		all     = "go web e2e golint race windows agent isolation service network install backup"
		goBuilt = "go e2e golint race windows agent isolation service network install backup"
		webOnly = "web e2e"
		guide   = "quick web"
		harness = "go golint agent backup"
		shared  = "go web e2e"
	)
	cases := []struct {
		name  string
		paths []string
		want  string
	}{
		{"just a web unit test", []string{"web/src/home/home.test.tsx"}, "web"},
		{"a Go lint rule", []string{".golangci.yml"}, "golint"},
		{"the desktop app", []string{"desktop/main.go", "desktop/window_windows.go"}, "go golint"},
		{"the desktop app's panel, which Biome checks", []string{"desktop/panel/panel.js"}, "go web golint"},
		{"the network probe", []string{"deploy/worker-network-test.sh"}, "go network"},
		{"the firewall", []string{"deploy/worker-firewall.sh"}, "go network"},
		{"the install probe", []string{"deploy/install-start-test.sh"}, "go install"},
		{"Windows source", []string{"internal/nodes/keeper_windows.go"}, "windows"},
		{"a macOS source", []string{"internal/nodes/user_darwin.go"}, "golint"},
		{"a Windows test", []string{"cmd/taskto/main_windows_test.go"}, "windows"},
		{"a macOS test", []string{"internal/nodes/user_darwin_test.go"}, "golint"},
		{"a fixture with a platform suffix", []string{"internal/nodes/testdata/a_windows.go"}, "go golint windows isolation service"},
		{"the load harness", []string{"internal/loadtest/run.go"}, harness},
		{"the smoke limits", []string{"cmd/taskto-load/smoke-limits.json"}, harness},
		{"the nightly smoke workflow", []string{".github/workflows/load-smoke.yml"}, all},
		{"the load harness's test", []string{"internal/loadtest/loadtest_test.go"}, harness},
		{"the load tool's main", []string{"cmd/taskto-load/main.go"}, harness},
		{"the load harness and the server", []string{"internal/loadtest/run.go", "internal/boards/cards.go"}, goBuilt},
		{"a CLI account test", []string{"internal/cliaccounts/turns_test.go"}, "go golint race agent"},
		{"a node fixture", []string{"internal/nodes/testdata/sample"}, "go golint windows isolation service"},
		{"a node test with the agent runtime", []string{"internal/nodes/model_agent_it_unix_test.go"}, "go golint windows agent isolation service"},
		{"a CLI worker test", []string{"internal/cliworker/isolation_test.go"}, "go golint windows isolation"},
		{"a sidecar test", []string{"internal/agentrt/tools_it_test.go"}, "go golint windows agent"},
		{"a conversation test", []string{"internal/conversations/agent_it_test.go"}, "go golint race agent"},
		{"a browser test", []string{"internal/browser/guard_test.go"}, "go golint windows"},
		{"two probes and a web test", []string{"deploy/worker-firewall.sh", "web/src/a.test.ts", "deploy/install-start-test.sh"}, "go web network install"},
		{"a web component", []string{"web/src/home/Home.tsx"}, webOnly},
		{"a web stylesheet and its test", []string{"web/src/home/Home.css", "web/src/home/home.test.tsx"}, webOnly},
		{"a web end to end test", []string{"web/e2e/app/home.e2e.mjs"}, webOnly},
		{"the translations", []string{"web/src/i18n/locales/en/boards.json"}, shared},
		{"a nested translation file", []string{"web/src/i18n/locales/pt-BR/settings/server.json"}, shared},
		{"the desktop panel's translations, which a node test reads", []string{"web/src/desktopPanel/locales/en/panel.json"}, shared},
		{"the generated api types", []string{"web/src/api.gen.ts"}, shared},
		{"the settings tabs, which the app guide's test reads", []string{"web/src/settings/areas.ts"}, shared},
		{"the palette's actions, which the app guide's test reads", []string{"web/src/palette/actions.ts"}, shared},
		{"a Go file the server is built from", []string{"internal/boards/cards.go"}, goBuilt},
		{"the server's embedded web app", []string{"internal/webui/webui.go"}, goBuilt},
		{"the server's placeholder page", []string{"internal/webui/placeholder/index.html"}, goBuilt},
		{"a topic of the app's guide, embedded in the server", []string{"internal/appguide/topics/desk.md"}, goBuilt},
		{"the app guide's screens", []string{"internal/appguide/screens.json"}, goBuilt},
		{"the server's main", []string{"cmd/taskto/main.go"}, goBuilt},
		{"a migration", []string{"internal/db/migrations/0200_x.sql"}, goBuilt},
		{"a Go test", []string{"cmd/taskto/main_test.go"}, "go golint windows agent backup"},
		{"a Go test of the web app's server", []string{"internal/webui/webui_test.go"}, "go golint"},
		{"a Go test's fixture", []string{"cmd/taskto/testdata/fake-docker"}, "go golint windows agent backup"},
		{"a deploy script", []string{"deploy/taskto-update.sh"}, "go"},
		{"a doc with tests", []string{"docs/api.md"}, "quick"},
		{"prose", []string{"docs/architecture.md", "CONTRIBUTING.md"}, "quick"},
		{"the install runbook", []string{"deploy/INSTALL.md"}, "go"},
		{"a guide and a Go edit", []string{"docs/install.md", "internal/db/db.go"}, all},
		{"the install guide, which web tests read", []string{"docs/install.md"}, guide},
		{"the configuration reference, which web tests read", []string{"docs/configuration.md"}, guide},
		{"the readme", []string{"README.md"}, "quick"},
		{"the error codes, which the web app translates", []string{"internal/apierr/codes.go"}, all},
		{"the audit schema", []string{"internal/audit/schema.go"}, all},
		{"a settings test the web tests read", []string{"internal/serversettings/defaults_test.go"}, "go web golint"},
		{"app fixtures the web tests read", []string{"internal/apps/testdata/expenses.surface.json"}, "go web golint"},
		{"an app template", []string{"internal/apps/templates/team-tasks.json"}, all},
		{"a starter pack, whose Portuguese a web test reads", []string{"internal/starterpacks/bundled/team-basics.json"}, all},
		{"the notices of a CLI turn, which the web app translates", []string{"internal/cliaccounts/budget.go"}, all},
		{"a CLI worker's notices, which the web app translates", []string{"internal/cliworker/nodeworker.go"}, all},
		{"another file of the CLI worker", []string{"internal/cliworker/cliworker.go"}, goBuilt},
		{"the agent's tools", []string{"internal/agenttools/tools.json"}, all},
		{"the agent runtime", []string{"agent/src/cli.ts"}, "go web agent"},
		{"a workflow", []string{".github/workflows/ci.yml"}, all},
		{"a script of CI", []string{".github/scripts/ci-scope.sh"}, all},
		{"the Go module", []string{"go.mod"}, all},
		{"the lockfile", []string{"pnpm-lock.yaml"}, all},
		{"the root package", []string{"package.json"}, all},
		{"the Makefile", []string{"Makefile"}, all},
		{"the Dockerfile", []string{"Dockerfile"}, all},
		{"a path the script doesn't know", []string{"something/new.txt"}, all},
		{"no path at all", nil, all},
		{"web and Go together", []string{"web/src/home/Home.tsx", "internal/boards/cards.go"}, all},
		{"web and a doc", []string{"web/src/home/Home.tsx", "docs/api.md"}, "go web e2e"},
		{"two web files and a web-only file", []string{"web/src/a.ts", "web/src/b.ts", "web/e2e/x.mjs"}, webOnly},
		{"a Go test and a doc", []string{"internal/db/main_test.go", "docs/api.md"}, "go golint"},
	}
	for _, c := range cases {
		if got := ciScope(t, c.paths...); got != c.want {
			t.Errorf("%s: %v gives %q, want %q", c.name, c.paths, got, c.want)
		}
	}
}

func TestCIScopeRunsEverythingOnAnEmptyChange(t *testing.T) {
	needTools(t, "bash")
	if got := ciScope(t); got != "go web e2e golint race windows agent isolation service network install backup" {
		t.Errorf("an empty list gives %q", got)
	}
}

type embedInfo struct {
	files    map[string]bool
	patterns []string
}

func goEmbeds(t *testing.T) embedInfo {
	t.Helper()
	needTools(t, "go")
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "list", "-json=Dir,EmbedPatterns,EmbedFiles", "./internal/...", "./cmd/...")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	info := embedInfo{files: map[string]bool{}}
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var pkg struct {
			Dir           string
			EmbedPatterns []string
			EmbedFiles    []string
		}
		if err := dec.Decode(&pkg); err != nil {
			t.Fatal(err)
		}
		dir, err := filepath.EvalSymlinks(pkg.Dir)
		if err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range pkg.EmbedFiles {
			info.files[filepath.ToSlash(filepath.Join(rel, f))] = true
		}
		for _, pattern := range pkg.EmbedPatterns {
			matches, err := filepath.Glob(filepath.Join(dir, strings.TrimPrefix(pattern, "all:")))
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range matches {
				if st, err := os.Stat(m); err == nil && st.IsDir() {
					r, err := filepath.Rel(root, m)
					if err != nil {
						t.Fatal(err)
					}
					info.patterns = append(info.patterns, filepath.ToSlash(r))
				}
			}
		}
	}
	return info
}

func TestCIScopeRunsTheEndToEndTestsForEveryFileTheServerIsBuiltFrom(t *testing.T) {
	needTools(t, "bash", "go")
	embedded := goEmbeds(t)
	if len(embedded.files) == 0 || len(embedded.patterns) == 0 {
		t.Fatalf("go list found %d embedded files and %d embedded directories: it is broken", len(embedded.files), len(embedded.patterns))
	}
	var built []string
	for _, root := range []string{"internal", "cmd"} {
		walkFiles(t, root, []string{"node_modules"}, []string{""}, func(path, _ string) {
			if strings.HasSuffix(path, "_test.go") || (strings.HasSuffix(path, ".md") && !embedded.files[path]) {
				return
			}
			if strings.HasSuffix(path, "_darwin.go") || strings.HasSuffix(path, "_windows.go") {
				return
			}
			if strings.HasPrefix(path, "internal/loadtest/") || strings.HasPrefix(path, "cmd/taskto-load/") {
				return
			}
			if strings.Contains(path, "/testdata/") && !embedded.files[path] {
				return
			}
			built = append(built, path)
		})
	}
	if len(built) < 100 {
		t.Fatalf("the walk found %d files the server is built from: it is broken", len(built))
	}
	for path := range embedded.files {
		if !slices.Contains(built, path) {
			t.Errorf("%s is embedded in the server and the walk missed it", path)
		}
	}
	for _, dir := range embedded.patterns {
		built = append(built, dir+"/testdata/added-later.js")
	}
	var wg sync.WaitGroup
	paths := make(chan string)
	for range 8 {
		wg.Go(func() {
			for path := range paths {
				if got := ciScope(t, path); !slices.Contains(strings.Fields(got), "e2e") {
					t.Errorf("%s is built into the server the end to end tests run, and .github/scripts/ci-scope.sh says it needs %q", path, got)
				}
			}
		})
	}
	for _, path := range built {
		paths <- path
	}
	close(paths)
	wg.Wait()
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
		if got := ciScope(t, read); !slices.Contains(strings.Fields(got), "web") {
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
		if got := ciScope(t, read); !slices.Contains(strings.Fields(got), "go") {
			t.Errorf("%s reads %s, which .github/scripts/ci-scope.sh says needs %q: list it there as a path that runs both halves", from, read, got)
		}
	}
}

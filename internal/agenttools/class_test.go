package agenttools

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestEveryToolHasAKnownClass(t *testing.T) {
	for _, d := range Definitions() {
		if d.Class == "" {
			t.Errorf("%s has no class in tools.json", d.Name)
			continue
		}
		if !d.Class.Valid() {
			t.Errorf("%s has the unknown class %q", d.Name, d.Class)
		}
	}
}

func TestClassesAgreeWithTheReadOnlyFlag(t *testing.T) {
	for _, d := range Definitions() {
		switch {
		case d.ReadOnly && (d.Class == ClassWrite || d.Class == ClassDestructive):
			t.Errorf("%s is read-only but its class is %s", d.Name, d.Class)
		case !d.ReadOnly && d.Class == ClassRead:
			t.Errorf("%s changes things but its class is read", d.Name)
		}
	}
}

func TestClassFollowsWhereATokenRuns(t *testing.T) {
	byName := map[string]Definition{}
	for _, d := range Definitions() {
		byName[d.Name] = d
		if d.ComputerOnly && d.Class != ClassComputer {
			t.Errorf("%s is for computers only but its class is %s", d.Name, d.Class)
		}
	}
	for _, name := range browserTools {
		if byName[name].Class != ClassBrowser {
			t.Errorf("%s drives the browser but its class is %s", name, byName[name].Class)
		}
	}
	for name := range jobTools {
		if byName[name].Class != ClassComputer {
			t.Errorf("%s runs on a computer but its class is %s", name, byName[name].Class)
		}
	}
	for name, d := range byName {
		if strings.HasPrefix(name, "browser_") && d.Class != ClassBrowser {
			t.Errorf("%s is a browser tool but its class is %s", name, d.Class)
		}
	}
}

func TestOtherToolTablesHaveKnownClassesAndNoClash(t *testing.T) {
	defined := map[string]Class{}
	for _, d := range Definitions() {
		defined[d.Name] = d.Class
	}
	for _, table := range []map[string]Class{MCPToolClasses(), SidecarToolClasses()} {
		for name, class := range table {
			if !class.Valid() {
				t.Errorf("%s has the unknown class %q", name, class)
			}
			if other, ok := defined[name]; ok && other != class {
				t.Errorf("%s is %s in tools.json and %s in another table", name, other, class)
			}
			if strings.HasPrefix(name, ConnectorPrefix) {
				t.Errorf("%s uses the prefix of workspace connectors", name)
			}
		}
	}
}

func TestClassOf(t *testing.T) {
	for name, want := range map[string]Class{
		"read_doc":          ClassRead,
		"delete_doc":        ClassDestructive,
		"browser_click":     ClassBrowser,
		"start_job":         ClassComputer,
		"delete_routine":    ClassDestructive,
		"cli_turn":          ClassExternal,
		"team_7_open_issue": ClassExternal,
	} {
		if got, ok := ClassOf(name); !ok || got != want {
			t.Errorf("ClassOf(%s) = %q, %v; want %q", name, got, ok, want)
		}
	}
	if got, ok := ClassOf("not_a_tool"); ok {
		t.Errorf("ClassOf(not_a_tool) = %q, want no class", got)
	}
}

func TestSidecarToolsAreClassified(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "agent", "src", "cli.ts"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`export const CLI_TOOL = '([a-z_]+)'`).FindSubmatch(src)
	if m == nil {
		t.Fatal("agent/src/cli.ts no longer names its tool in CLI_TOOL")
	}
	if _, ok := SidecarToolClasses()[string(m[1])]; !ok {
		t.Errorf("the sidecar's tool %s has no class", m[1])
	}
	if len(SidecarToolClasses()) != 1 {
		t.Errorf("SidecarToolClasses lists %d tools, the sidecar defines one", len(SidecarToolClasses()))
	}
}

func TestPolicyDocListsEveryToolWithItsClass(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "docs", "agent-policy.md"))
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string]string{}
	row := regexp.MustCompile("(?m)^\\| `([^`]+)` \\| ([a-z]+) \\|")
	for _, m := range row.FindAllStringSubmatch(string(src), -1) {
		if _, twice := documented[m[1]]; twice {
			t.Errorf("docs/agent-policy.md lists %s twice", m[1])
		}
		documented[m[1]] = m[2]
	}
	want := map[string]string{ConnectorPrefix + "<id>_<label>": string(ClassExternal)}
	for _, d := range Definitions() {
		want[d.Name] = string(d.Class)
	}
	for name, class := range MCPToolClasses() {
		want[name] = string(class)
	}
	for name, class := range SidecarToolClasses() {
		want[name] = string(class)
	}
	for name, class := range want {
		if got, ok := documented[name]; !ok || got != class {
			t.Errorf("docs/agent-policy.md says %q for %s, the code says %s", got, name, class)
		}
	}
	classes := map[string]bool{}
	for _, c := range Classes() {
		classes[string(c)] = true
	}
	for name, class := range documented {
		if _, ok := want[name]; !ok && classes[class] {
			t.Errorf("docs/agent-policy.md lists %s, which no tool is called", name)
		}
	}
}

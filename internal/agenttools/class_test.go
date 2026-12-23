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
	for name, table := range map[string]map[string]Class{"conversation reads": ConversationReadClasses(), "assistant": AssistantToolClasses(), "sidecar": SidecarToolClasses()} {
		for tool, class := range table {
			if !class.Valid() {
				t.Errorf("%s: %s has the unknown class %q", name, tool, class)
			}
			if strings.HasPrefix(tool, ConnectorPrefix) {
				t.Errorf("%s uses the prefix of workspace connectors", tool)
			}
			if other, ok := defined[tool]; ok && name != "assistant" && other != class {
				t.Errorf("%s is %s in tools.json and %s in the %s table", tool, other, class, name)
			}
		}
	}
	for tool, class := range AssistantToolClasses() {
		if other, ok := defined[tool]; ok && other != class && rank[class] < rank[other] {
			t.Errorf("the assistant's %s is %s, less than %s in tools.json", tool, class, other)
		}
	}
}

var rank = map[Class]int{ClassRead: 0, ClassWrite: 1, ClassDestructive: 2, ClassExternal: 3, ClassBrowser: 3, ClassComputer: 3}

func TestClassOf(t *testing.T) {
	for _, want := range []struct {
		surface Surface
		name    string
		class   Class
	}{
		{SurfaceAgent, "read_doc", ClassRead},
		{SurfaceAgent, "delete_doc", ClassDestructive},
		{SurfaceAgent, "browser_click", ClassBrowser},
		{SurfaceAgent, "start_job", ClassComputer},
		{SurfaceAgent, "cli_turn", ClassExternal},
		{SurfaceAgent, "list_conversations", ClassRead},
		{SurfaceAgent, "team_7_open_issue", ClassExternal},
		{SurfaceAssistant, "team_7_open_issue", ClassExternal},
		{SurfaceAssistant, "delete_routine", ClassDestructive},
		{SurfaceAssistant, "send_message", ClassExternal},
		{SurfaceAssistant, "read_doc", ClassRead},
		{SurfaceAssistant, "switch_cli_account", ClassExternal},
		{SurfaceAssistant, "list_cli_accounts", ClassRead},
		{SurfaceAssistant, "list_shared_conversations", ClassRead},
	} {
		if got, ok := ClassOf(want.surface, want.name); !ok || got != want.class {
			t.Errorf("ClassOf(%s, %s) = %q, %v; want %q", want.surface, want.name, got, ok, want.class)
		}
	}
	for _, none := range []struct {
		surface Surface
		name    string
	}{
		{SurfaceAgent, "not_a_tool"},
		{SurfaceAssistant, "not_a_tool"},
		{SurfaceAgent, "send_message"},
		{SurfaceAgent, "delete_routine"},
		{SurfaceAssistant, "cli_turn"},
		{SurfaceAgent, "switch_cli_account"},
		{SurfaceAgent, "list_cli_accounts"},
	} {
		if got, ok := ClassOf(none.surface, none.name); ok {
			t.Errorf("ClassOf(%s, %s) = %q, want no class", none.surface, none.name, got)
		}
	}
}

func TestClassOfTellsTheTwoRegistrationsOfATwinApart(t *testing.T) {
	agent, _ := ClassOf(SurfaceAgent, "wait_conversations")
	assistant, _ := ClassOf(SurfaceAssistant, "wait_conversations")
	if agent != ClassRead || assistant != ClassExternal {
		t.Errorf("wait_conversations is %s for the sidecar and %s for an assistant, want read and external", agent, assistant)
	}
	for _, name := range []string{"open_conversation", "stop_conversation", "rename_conversation", "conclude_conversation"} {
		if _, ok := ClassOf(SurfaceAssistant, name); !ok {
			t.Errorf("the assistant's %s has no class", name)
		}
	}
}

func TestWhatReachesOutsideOrStartsModelWorkIsExternal(t *testing.T) {
	for _, name := range []string{
		"search_docs", "search_files", "read_file", "run_app_action", "publish_app",
		"routine_notify", "comment_card", "create_card", "update_card",
		"open_conversation", "send_conversation", "answer_question",
	} {
		if got, ok := ClassOf(SurfaceAgent, name); !ok || got != ClassExternal {
			t.Errorf("%s can reach outside the server or start model work, but its class is %q", name, got)
		}
	}
	for _, name := range []string{
		"open_conversation", "open_conversations", "send_message", "conversation_request",
		"wait_conversations", "activate_routine", "run_routine",
	} {
		if got, ok := ClassOf(SurfaceAssistant, name); !ok || got != ClassExternal {
			t.Errorf("the assistant's %s can start model work, but its class is %q", name, got)
		}
	}
	if got, _ := ClassOf(SurfaceAgent, "list_file_sources"); got != ClassRead {
		t.Errorf("list_file_sources reads local metadata only, but its class is %s", got)
	}
}

func TestSidecarToolsAreClassified(t *testing.T) {
	dir := filepath.Join("..", "..", "agent", "src")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".test.ts") || name == "tool-class.ts" {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if regexp.MustCompile(`\bdefineTool\s*[(<]`).Match(src) {
			t.Errorf("agent/src/%s defines a tool with defineTool, which carries no class: use classedTool", name)
		}
	}
	src, err := os.ReadFile(filepath.Join(dir, "cli.ts"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`export const CLI_TOOL = '([a-z_]+)'`).FindSubmatch(src)
	if m == nil {
		t.Fatal("agent/src/cli.ts no longer names its tool in CLI_TOOL")
	}
	c := regexp.MustCompile(`classedTool\('([a-z]+)'\)\(\{\s*name: CLI_TOOL`).FindSubmatch(src)
	if c == nil {
		t.Fatal("agent/src/cli.ts no longer defines CLI_TOOL through classedTool")
	}
	if got := SidecarToolClasses()[string(m[1])]; string(got) != string(c[1]) {
		t.Errorf("the sidecar's %s is %q in agent/src/cli.ts and %q here", m[1], c[1], got)
	}
	if len(SidecarToolClasses()) != 1 {
		t.Errorf("SidecarToolClasses lists %d tools, the sidecar defines one", len(SidecarToolClasses()))
	}
}

func documentedClasses(t *testing.T, section string) map[string]string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "docs", "agent-policy.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	start := strings.Index(text, "\n## "+section+"\n")
	if start < 0 {
		t.Fatalf("docs/agent-policy.md has no section %q", section)
	}
	text = text[start+1:]
	if end := strings.Index(text[3:], "\n## "); end >= 0 {
		text = text[:end+3]
	}
	documented := map[string]string{}
	row := regexp.MustCompile("(?m)^\\| `([^`]+)` \\| ([a-z]+) \\|")
	for _, m := range row.FindAllStringSubmatch(text, -1) {
		if _, twice := documented[m[1]]; twice {
			t.Errorf("docs/agent-policy.md lists %s twice in %q", m[1], section)
		}
		documented[m[1]] = m[2]
	}
	return documented
}

func compareDocumented(t *testing.T, section string, want map[string]string) {
	t.Helper()
	documented := documentedClasses(t, section)
	for name, class := range want {
		if got, ok := documented[name]; !ok || got != class {
			t.Errorf("docs/agent-policy.md says %q for %s in %q, the code says %s", got, name, section, class)
		}
	}
	for name := range documented {
		if _, ok := want[name]; !ok {
			t.Errorf("docs/agent-policy.md lists %s in %q, which no tool of it is called", name, section)
		}
	}
}

func TestPolicyDocListsEveryToolWithItsClass(t *testing.T) {
	agent := map[string]string{ConnectorPrefix + "<id>_<label>": string(ClassExternal)}
	for _, d := range Definitions() {
		agent[d.Name] = string(d.Class)
	}
	for name, class := range ConversationReadClasses() {
		agent[name] = string(class)
	}
	for name, class := range SidecarToolClasses() {
		agent[name] = string(class)
	}
	compareDocumented(t, "The tools", agent)
	assistant := map[string]string{}
	for name, class := range AssistantToolClasses() {
		assistant[name] = string(class)
	}
	compareDocumented(t, "Assistant tokens", assistant)
}

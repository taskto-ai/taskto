package apitypes

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
)

const (
	apiSource       = "../../web/src/api.ts"
	activityLocales = "../../web/src/i18n/locales/en/settings/agentActivity.json"
	policyLocales   = "../../web/src/i18n/locales/en/settings/agentPolicy.json"
)

func quotedList(t *testing.T, source, name string) []string {
	t.Helper()
	body, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`(?s)export const ` + name + ` = \[(.*?)\] as const`).FindSubmatch(body)
	if match == nil {
		t.Fatalf("%s has no list named %s", source, name)
	}
	var out []string
	for _, item := range regexp.MustCompile(`'([^']*)'`).FindAllSubmatch(match[1], -1) {
		out = append(out, string(item[1]))
	}
	return out
}

func TestTheWebAppListsEveryToolClassTheServerHas(t *testing.T) {
	var want []string
	for _, class := range agenttools.Classes() {
		want = append(want, string(class))
	}
	got := quotedList(t, apiSource, "AGENT_TOOL_CLASSES")
	if !slices.Equal(got, want) {
		t.Fatalf("web/src/api.ts AGENT_TOOL_CLASSES = %v, the server's tool classes are %v: keep them the same, in the same order", got, want)
	}
}

func localeKeys(t *testing.T, path string, section ...string) []string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]any
	if err := json.Unmarshal(body, &tree); err != nil {
		t.Fatal(err)
	}
	var node any = tree
	for _, name := range section {
		next, ok := node.(map[string]any)[name]
		if !ok {
			t.Fatalf("%s has no %s", path, strings.Join(section, "."))
		}
		node = next
	}
	var keys []string
	for key := range node.(map[string]any) {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestEveryToolClassAndDenialRuleTheServerHasIsNamedInTheWebApp(t *testing.T) {
	var classes []string
	for _, class := range agenttools.Classes() {
		classes = append(classes, string(class))
	}
	slices.Sort(classes)
	if got := localeKeys(t, policyLocales, "settings", "agentPolicy", "classes"); !slices.Equal(got, classes) {
		t.Fatalf("agentPolicy.json names the tool classes %v, the server has %v", got, classes)
	}
	var rules []string
	for _, reason := range agentpolicy.Reasons() {
		rules = append(rules, string(reason))
	}
	slices.Sort(rules)
	if got := localeKeys(t, activityLocales, "settings", "agentActivity", "rules"); !slices.Equal(got, rules) {
		t.Fatalf("agentActivity.json names the refusal rules %v, the server has %v", got, rules)
	}
}

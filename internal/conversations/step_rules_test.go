package conversations

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestEveryDetailOfACLITurnIsDecidedForReaders(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "cli_details.json"))
	if err != nil {
		t.Fatal(err)
	}
	var written struct {
		Sidecar []string `json:"sidecar"`
		Runtime []string `json:"runtime"`
	}
	if err := json.Unmarshal(raw, &written); err != nil {
		t.Fatal(err)
	}
	want := slices.Sorted(slices.Values(append(written.Sidecar, written.Runtime...)))
	if got := slices.Sorted(maps.Keys(cliDetailFields)); !slices.Equal(got, want) {
		t.Fatalf("step_rules.go decides %v, and the producers write %v", got, want)
	}
}

func spaceProperties(v any, found map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		for key, child := range v {
			if strings.Contains(strings.ToLower(key), "space") {
				found[key] = true
			}
			spaceProperties(child, found)
		}
	case []any:
		for _, child := range v {
			spaceProperties(child, found)
		}
	}
}

func TestEveryArgumentThatNamesASpaceIsOneTheStepsRuleReads(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "agenttools", "tools.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tools []struct {
		Schema map[string]any `json:"input_schema"`
	}
	if err := json.Unmarshal(raw, &tools); err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, tool := range tools {
		spaceProperties(tool.Schema, found)
	}
	if got, want := slices.Sorted(maps.Keys(found)), slices.Sorted(slices.Values(toolSpaceKeys)); !slices.Equal(got, want) {
		t.Fatalf("the tools take spaces as %v, and the rule reads %v", got, want)
	}
}

var spaceWordsThatAreNoToolsSpace = map[string]string{
	"agenttools spaces":               "list_spaces, withheld",
	"agenttools space_name":           "a name beside space_id",
	"agenttools workspace":            "the workspace's settings",
	"agenttools may_change_workspace": "a permission",
	"access spaces":                   "a route's reply",
	"access workspace_id":             "the workspace",
	"apps space":                      "a name beside space_id",
	"apps space_name":                 "a name beside space_id",
	"apps space_kind":                 "a kind beside space_id",
	"apps recommended_space":          "a kind",
	"apps workspace_id":               "the workspace",
	"apps prompt_space":               "a queued entry's payload, in no reply",
	"apps space_grant":                "an approval's state",
	"apps allow_space":                "a request's switch",
	"conversations space":             "a child's status and an attachment, both withheld",
	"conversations workspace_id":      "the workspace",
	"gallery recommended_space":       "a kind",
	"integrations spaces":             "the admins' route",
	"integrations other_spaces":       "the admins' route",
	"integrations approval_spaces":    "the admins' route",
	"knowledge source_space":          "the copy route",
	"knowledge space_kind":            "the recent files route, a kind beside space_id",
	"knowledge space_name":            "the recent files route, a name beside space_id",
	"search spaces":                   "the places route",
	"search space_name":               "a name beside space_id",
	"search workspace":                "a request's workspace",
}

func TestEverySpaceInAToolsReplyIsOneTheStepsRuleReads(t *testing.T) {
	word := regexp.MustCompile(`(?:json:|[{,]\s*)"([a-z_]*space[a-z_]*)(?:"|,)`)
	unused := maps.Clone(spaceWordsThatAreNoToolsSpace)
	for _, pkg := range []string{"access", "agenttools", "apps", "boards", "conversations", "gallery", "integrations", "knowledge", "recordstore", "search"} {
		files, err := filepath.Glob(filepath.Join("..", pkg, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%d files of %s, %v", len(files), pkg, err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			code, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for text := range strings.Lines(string(code)) {
				if !strings.Contains(text, "json:") && !strings.Contains(text, "map[string]") {
					continue
				}
				for _, m := range word.FindAllStringSubmatch(text, -1) {
					delete(unused, pkg+" "+m[1])
					if spaceWordsThatAreNoToolsSpace[pkg+" "+m[1]] == "" && !slices.Contains(toolSpaceKeys, m[1]) {
						t.Errorf("%s writes %q: if a tool returns it and it is a space's id, the steps' rule has to read it: %s", file, m[1], strings.TrimSpace(text))
					}
				}
			}
		}
	}
	if len(unused) > 0 {
		t.Errorf("these are written nowhere: %v", slices.Sorted(maps.Keys(unused)))
	}
}

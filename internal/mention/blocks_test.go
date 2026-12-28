package mention

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

type blockCase struct {
	Name, Text string
	Mentions   []int64
}

func (c blockCase) body() string {
	lines := strings.Split(c.Text, "\n")
	for i, line := range lines {
		lines[i] = strings.ReplaceAll(line, "@", fmt.Sprintf("@[u%d](user:%d)", i+1, i+1))
	}
	return strings.Join(lines, "\n")
}

func TestMentionsAreReadWhereTheWebAppShowsThem(t *testing.T) {
	raw, err := os.ReadFile("testdata/blocks.json")
	if err != nil {
		t.Fatal(err)
	}
	var groups map[string][]blockCase
	if err := json.Unmarshal(raw, &groups); err != nil {
		t.Fatal(err)
	}
	for _, group := range []string{"cases", "withoutCodeInLists", "withCodeInLists"} {
		if len(groups[group]) == 0 {
			t.Errorf("no texts in %s", group)
		}
		for _, c := range groups[group] {
			if got := Parse(c.body()); !slices.Equal(got, c.Mentions) {
				t.Errorf("%s %s: Parse(%q) = %v, want %v", group, c.Name, c.body(), got, c.Mentions)
			}
		}
	}
}

func TestCodeWithManyGapsIsReadInATimeThatGrowsWithTheText(t *testing.T) {
	const n = 50_000
	for name, text := range map[string]string{
		"one block":    "- ~~~\n" + strings.Repeat("\n\n  x\n", n),
		"many blocks":  "- a\n" + strings.Repeat("  ~~~\n\n\n  x\n  ~~~\n", n),
		"many items":   strings.Repeat("- ~~~\n\n\n", n),
		"nested items": strings.Repeat("- ", 15) + "~~~\n" + strings.Repeat("\n\n"+strings.Repeat(" ", 32)+"x\n", n),
	} {
		began := time.Now()
		Parse(text)
		if took := time.Since(began); took > 5*time.Second {
			t.Errorf("%s took %s", name, took)
		}
	}
}

package speech

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestCodeInAListIsLeftOutWhereTheWebAppShowsCode(t *testing.T) {
	raw, err := os.ReadFile("../mention/testdata/blocks.json")
	if err != nil {
		t.Fatal(err)
	}
	var groups map[string][]struct {
		Text     string
		Mentions []int
	}
	if err := json.Unmarshal(raw, &groups); err != nil {
		t.Fatal(err)
	}
	for group, cases := range groups {
		for _, c := range cases {
			lines := strings.Split(c.Text, "\n")
			for i, line := range lines {
				lines[i] = strings.ReplaceAll(line, "@", fmt.Sprintf("word%dend", i+1))
			}
			text := strings.Join(lines, "\n")
			spoken := Plain(text, "en")
			for i := range lines {
				word := fmt.Sprintf("word%dend", i+1)
				if want := slices.Contains(c.Mentions, i+1); strings.Contains(spoken, word) != want {
					t.Errorf("%s: %q is spoken as %q, want %s spoken: %t", group, text, spoken, word, want)
				}
			}
		}
	}
}

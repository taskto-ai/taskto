package speech

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAPageIsLeftOutWholeWhereTheChatShowsOne(t *testing.T) {
	raw, err := os.ReadFile("testdata/pages.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Text, Spoken string
		Pages              []string
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		got := Plain(c.Text, "en")
		if got != c.Spoken {
			t.Errorf("%s: %q is spoken as %q, want %q", c.Name, c.Text, got, c.Spoken)
		}
		if said := strings.Count(got, "page omitted"); said != len(c.Pages) {
			t.Errorf("%s: %d pages are left out, want %d", c.Name, said, len(c.Pages))
		}
	}
	if got := Plain("<html><p>Oi</p></html>", "pt-BR"); got != "página omitida" {
		t.Errorf("in Portuguese a page is %q", got)
	}
}

func TestPagesThatNeverCloseAreReadInATimeThatGrowsWithTheText(t *testing.T) {
	const n = 50_000
	for name, text := range map[string]string{
		"openings":        strings.Repeat("<html>\n<p>\n\n", n),
		"doctypes":        strings.Repeat("<!doctype html>\n\n", n),
		"open tags":       strings.Repeat("<html a\n\n", n),
		"words at an end": strings.Repeat("<html><p></html> a\n\n", n),
	} {
		began := time.Now()
		omitCode(text, "", "", "", sayNothing)
		if took := time.Since(began); took > 2*time.Second {
			t.Errorf("%s took %s", name, took)
		}
	}
}

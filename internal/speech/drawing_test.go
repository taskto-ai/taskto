package speech

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestADrawingIsLeftOutWholeWhereTheChatDrawsOne(t *testing.T) {
	raw, err := os.ReadFile("testdata/drawings.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Name, Text, Spoken string }
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if got := Plain(c.Text, "en"); got != c.Spoken {
			t.Errorf("%s: %.300q is spoken as %.300q, want %q", c.Name, c.Text, got, c.Spoken)
		}
	}
}

func TestNoWordOfADrawingIsSpoken(t *testing.T) {
	penguin := "<?xml version=\"1.0\"?>\n<!-- a penguin -->\n<svg viewBox=\"0 0 9 9\">\n\n  <title>Tux</title>\n\n    <!-- wings -->\n  <style>.a > .b { fill: red }</style>\n  <text>waddle</text>\n</svg>"
	for name, source := range map[string]string{
		"raw":       penguin,
		"svg fence": "```svg\n" + penguin + "\n```",
		"xml fence": "~~~XML\n" + penguin + "\n~~~",
	} {
		for language, said := range map[string]string{"en": "drawing omitted", "pt-BR": "desenho omitido", "de": "drawing omitted"} {
			got := Plain("Here it is:\n\n"+source+"\n\nEnjoy.", language)
			if want := "Here it is:\n\n" + said + "\n\nEnjoy."; got != want {
				t.Errorf("%s in %s: %q, want %q", name, language, got, want)
			}
		}
	}
	if got := Plain("```xml\n<note/>\n```", "en"); got != "code omitted" {
		t.Errorf("another xml fence is spoken as %q", got)
	}
}

func TestDrawingsThatNeverCloseAreReadInATimeThatGrowsWithTheText(t *testing.T) {
	const n = 50_000
	for name, text := range map[string]string{
		"openings":            strings.Repeat("<svg>\n", n),
		"cut texts":           strings.Repeat("<svg a=\"b\"><text>\n\n", n),
		"cut comments":        strings.Repeat("<svg a=\"b\"><!--\n\n", n),
		"an open span":        "a `\n" + strings.Repeat("<svg a=\"b\"><g/></svg>\n", n),
		"cut quotes":          strings.Repeat("<svg a=\"b\"><p d=\"\n\n\">\n", n) + "words",
		"nested lists":        strings.Repeat("- a\n  - ```svg\n    <svg/>\n", n),
		"openings and words":  strings.Repeat("<svg a=\"b\">\nwords\n", n),
		"words after the end": strings.Repeat("<svg>\n", n) + strings.Repeat("</svg>", n) + " words",
		"comments":            strings.Repeat("<!-- a -->\n", n),
		"open comments":       strings.Repeat("<!--\n", n),
		"open quotes":         strings.Repeat("<svg a=\"\n", n),
	} {
		began := time.Now()
		omitCode(text, "", "", "", sayNothing)
		if took := time.Since(began); took > 2*time.Second {
			t.Errorf("%s took %s", name, took)
		}
	}
}

func TestNoWordIsLostAfterADrawingCutAtAnyPlace(t *testing.T) {
	for _, drawing := range []string{
		`<svg width="20"><circle/><text>Hi <tspan>there</tspan></text><!-- wings --></svg>`,
		"<!-- a -->\n<svg viewBox=\"0 0 9 9\"><path d=\"M0 0\n\nL20 30\"/>\n\n<g id=\"<a\"/></svg>",
	} {
		for cut := range len(drawing) + 1 {
			for _, gap := range []string{"", " ", "\n", "\n\n"} {
				text := drawing[:cut] + gap + "Here is why.\nNext \"line\".\n\nEnd."
				if found := findDrawing(text, 0); found.isDrawing {
					if rest, _, _ := strings.Cut(text[found.end:], "\n"); !isBlank(rest) {
						t.Errorf("%q ends in the middle of a line: %q is lost", text, rest)
					}
				}
				got := omitCode(text, "", "", "", sayNothing)
				if !strings.Contains(got, "End.") || gap == "\n\n" && !strings.Contains(got, "Here is why.\nNext \"line\".") {
					t.Errorf("%q is spoken as %q", text, got)
				}
			}
		}
	}
}

package speech

import (
	"strings"
	"testing"
)

func TestPlainSpeaksTheWordsNotTheMarkup(t *testing.T) {
	cases := map[string]struct{ in, lang, want string }{
		"emphasis and headings":   {"# Title\n\nSome **bold** and *soft* ~~gone~~ text.", "en", "Title\n\nSome bold and soft gone text."},
		"links and images":        {"See [the docs](https://example.com/x) ![chart](a.png).", "en", "See the docs chart."},
		"lists and quotes":        {"- one\n- two\n1. three\n> quoted", "en", "one\ntwo\nthree\nquoted"},
		"inline code":             {"Run `make check` now.", "en", "Run make check now."},
		"html":                    {"a <b>b</b> c", "en", "a b c"},
		"table":                   {"| a | b |\n|---|---|\n| 1 | 2 |", "en", "a b \n\n 1 2"},
		"fenced code, english":    {"Before\n```sh\nrm -rf /\n```\nAfter", "en", "Before\n\ncode omitted\n\nAfter"},
		"fenced code, portuguese": {"Antes\n```\nx\n```\nDepois", "pt-BR", "Antes\n\ncódigo omitido\n\nDepois"},
		"unclosed fence":          {"Antes\n~~~\nx\ny", "pt", "Antes\n\ncódigo omitido"},
		"unknown language":        {"a\n```\nx\n```\nb", "de", "a\n\ncode omitted\n\nb"},
		"matching fences":         {"start\n````go\nsecret\n```\nstill secret\n~~~~\nsecret too\n````\nend", "en", "start code omitted end"},
		"indented code":           {"before\n\n    secret\n    more\n\nafter", "en", "before code omitted after"},
		"backticks in fence info": {"```status```\n\nDeployment succeeded.", "en", "status Deployment succeeded."},
		"indented paragraph":      {"Summary:\n    Deployment succeeded.", "en", "Summary: Deployment succeeded."},
		"indented after heading":  {"# Summary\n    secret", "en", "Summary code omitted"},
		"snake case kept":         {"use snake_case_name here", "en", "use snake_case_name here"},
	}
	for name, c := range cases {
		got := Plain(c.in, c.lang)
		if strings.Join(strings.Fields(got), " ") != strings.Join(strings.Fields(c.want), " ") {
			t.Errorf("%s: Plain(%q) = %q, want %q", name, c.in, got, c.want)
		}
		if strings.Contains(got, "rm -rf") {
			t.Errorf("%s: code reached the text: %q", name, got)
		}
	}
}

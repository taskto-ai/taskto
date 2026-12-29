package speech

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func sayNothing(string) string { return "" }

const (
	salesView = `{"type":"chart","title":"Sales","variant":"bar","x":["Jan"],"series":[{"name":"Store","values":[1]}]}`
	todayView = `{"type":"stats","title":"Hoje","items":[{"label":"Receita","value":1234.5,"unit":"€"}]}`
	stockView = `{"type":"table","title":"Estoque","columns":["Item"],"rows":[["Chá"]]}`
)

func fenced(body string) string { return "```taskto-view\n" + body + "\n```" }

func TestAViewIsSpokenWhereTheChatDrawsOne(t *testing.T) {
	raw, err := os.ReadFile("testdata/views.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Body, Kind, Spoken string
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if got, want := Plain("Here:\n\n"+fenced(c.Body)+"\n\nDone.", "en"), "Here:\n\n"+c.Spoken+"\n\nDone."; got != want {
			t.Errorf("%s: spoken as %.300q, want %.300q", c.Name, got, want)
		}
	}
}

func TestAViewIsSaidInThePersonsLanguage(t *testing.T) {
	for body, want := range map[string]string{
		salesView: "gráfico omitido: Sales",
		todayView: "Hoje: Receita 1234,5 €",
		stockView: "tabela omitida: Estoque",
	} {
		if got := Plain(fenced(body), "pt-BR"); got != want {
			t.Errorf("%s is spoken as %q, want %q", body, got, want)
		}
	}
	if got := Plain(fenced(stockView), "de"); got != "table omitted: Estoque" {
		t.Errorf("another language says %q", got)
	}
}

func TestValuesAreSaidAsTheChatShowsThem(t *testing.T) {
	raw, err := os.ReadFile("testdata/viewValues.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Value  json.RawMessage
		En, Pt struct{ Spoken string }
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		body := `{"type":"stats","title":"T","items":[{"label":"a","value":` + string(c.Value) + `}]}`
		for language, want := range map[string]string{"en": c.En.Spoken, "pt-BR": c.Pt.Spoken} {
			if got := Plain(fenced(body), language); got != "T: a "+want {
				t.Errorf("%s in %s is spoken as %q, want %q", c.Value, language, got, want)
			}
		}
	}
}

func TestNoTagOrLinkReachesPastItsParagraph(t *testing.T) {
	today := `{"type":"stats","title":"Today","items":[{"label":"Total","value":1}]}`
	for name, c := range map[string]struct{ text, want string }{
		"a tag around a view":   {"Goal: <USD 50\n" + fenced(today) + "\nand > 100.", "Goal: <USD 50\n\nToday: Total 1\n\nand > 100."},
		"a tag around words":    {"Goal: <USD 50\n\nKeep this.\n \nand > 100.", "Goal: <USD 50\n\nKeep this.\n \nand > 100."},
		"a link around a view":  {"Goal: [x](y\n" + fenced(today) + "\nand) 100.", "Goal: [x](y\n\nToday: Total 1\n\nand) 100."},
		"an image around words": {"Goal: ![x](y\n\nKeep this) 100.", "Goal: ![x](y\n\nKeep this) 100."},
		"a tag over lines":      {"One <a\n  href=\"x\"\n> two", "One two"},
		"a link over lines":     {"One [two](x\n  \"three\"\n) four", "One two four"},
		"a tag in one line":     {"One <b>two</b> three", "One two three"},
	} {
		if got := Plain(c.text, "en"); got != c.want {
			t.Errorf("%s: spoken as %q, want %q", name, got, c.want)
		}
	}
}

func TestNoTagOrLinkHoldsAPlaceholder(t *testing.T) {
	for _, held := range []string{"<a \x000\x00>", "<a\n\x000\x00>", "[x](y \x000\x00)", "![x](y\n\x000\x00)"} {
		if tagRe.MatchString(held) || linkRe.MatchString(held) || imageRe.MatchString(held) {
			t.Errorf("%q is taken as a whole", held)
		}
	}
}

func TestCodeIsOmittedWhereThePageShowsIt(t *testing.T) {
	for name, c := range map[string]struct{ text, want string }{
		"a byte order mark in a block":     {"- ~~~\n  x\n\n\ufeff\n  y\n  ~~~", "code omitted"},
		"a byte order mark before code":    {"word\n\ufeff\n    x", "word\n\ufeff\n\ncode omitted"},
		"a table rule after a wide space":  {"a | b\n\u00a0--|--\n    x", "a b\n\u00a0-- --\n x"},
		"a gap that ends the inner block":  {"- - ~~~\n    x\n\n\n  y\n- z", "code omitted\n\n y\nz"},
		"a next line character in a block": {"- ~~~\n  x\n\n\u0085\n  y", "code omitted\n\n\u0085\n y"},
	} {
		if got := Plain(c.text, "en"); got != c.want {
			t.Errorf("%s: spoken as %q, want %q", name, got, c.want)
		}
	}
}

func TestAViewIsFoundWhereAFenceIs(t *testing.T) {
	const said = "chart omitted: Sales"
	for name, c := range map[string]struct{ text, want string }{
		"tildes and capitals":  {"~~~TASKTO-VIEW wide\n" + salesView + "\n~~~", said},
		"a list":               {"- one\n\n  ```taskto-view\n  " + salesView + "\n  ```\n- two", "one\n\n" + said + "\n\ntwo"},
		"a gap in a list":      {"- one\n\n  ```taskto-view\n  " + salesView + "\n\n\n  \n  ```\n- two", "one\n\n" + said + "\n\ntwo"},
		"a quote":              {"> ```taskto-view\n> " + salesView + "\n> ```", said},
		"two views":            {fenced(salesView) + "\n" + fenced(stockView), said + "\n\ntable omitted: Estoque"},
		"no closing fence":     {"```taskto-view\n" + salesView, "code omitted"},
		"another language":     {"```json\n" + salesView + "\n```", "code omitted"},
		"raw":                  {salesView, salesView},
		"past the size limit":  {fenced(salesView + strings.Repeat(" ", maxViewBytes)), "code omitted"},
		"at the size limit":    {fenced(salesView + strings.Repeat(" ", maxViewBytes-len(salesView))), said},
		"a held place in text": {"\x000\x00\n\n" + fenced(salesView), "0\n\n" + said},
	} {
		if got := Plain(c.text, "en"); got != c.want {
			t.Errorf("%s: spoken as %.300q, want %q", name, got, c.want)
		}
	}
}

func TestManyViewsAreReadInATimeThatGrowsWithTheText(t *testing.T) {
	for name, text := range map[string]string{
		"views":   strings.Repeat(fenced(salesView)+"\n", 5000),
		"nesting": strings.Repeat(fenced(strings.Repeat("[", 40_000))+"\n", 50),
		"keys":    strings.Repeat(fenced(`{"a":`+strings.Repeat(`{"a":`, 8000))+"\n", 50),
	} {
		began := time.Now()
		Plain(text, "en")
		if took := time.Since(began); took > 5*time.Second {
			t.Errorf("%s took %s", name, took)
		}
	}
}

func TestALeftOutLinkReferenceStillEndsWhatIsBeforeIt(t *testing.T) {
	const want = "Goal <USD 50\nPlan\n\nKeep this\nx > 2"
	if got := Plain("Goal <USD 50\n# Plan\n[1]: <a>\nKeep this\n- x > 2", "en"); got != want {
		t.Errorf("spoken as %q, want %q", got, want)
	}
}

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

func TestAViewIsFoundWhereAFenceIs(t *testing.T) {
	const said = "chart omitted: Sales"
	for name, c := range map[string]struct{ text, want string }{
		"tildes and capitals":  {"~~~TASKTO-VIEW wide\n" + salesView + "\n~~~", said},
		"a list":               {"- one\n\n  ```taskto-view\n  " + salesView + "\n  ```\n- two", "one\n\n" + said + "\n\ntwo"},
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

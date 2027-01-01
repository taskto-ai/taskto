package apps

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func asJSON(t *testing.T, v any) any {
	t.Helper()
	var out any
	if err := json.Unmarshal([]byte(mustJSON(t, v)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func leaves(at string, v any, visit func(at, key string, leaf any)) {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range sortedKeys(x) {
			leaves(at+"/"+k, x[k], visit)
		}
	case []any:
		for i, item := range x {
			leaves(fmt.Sprintf("%s/%d", at, i), item, visit)
		}
	default:
		key := ""
		for _, part := range strings.Split(at, "/") {
			if part != "" && strings.Trim(part, "0123456789") != "" {
				key = part
			}
		}
		visit(at, key, x)
	}
}

func TestEveryTemplateIsInstallableInPortuguese(t *testing.T) {
	all, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range all {
		pt, ok := tpl.translations[TemplateLocalePTBR]
		if !ok {
			t.Errorf("%s has no Portuguese", tpl.ID)
			continue
		}
		if pt.Name == tpl.Name || pt.Description == tpl.Description {
			t.Errorf("%s: the name or the description is still English: %q", tpl.ID, pt.Name)
		}
		if _, err := pt.Definition.Check(); err != nil {
			t.Errorf("%s in Portuguese: %v", tpl.ID, err)
		}
		if raw := mustJSON(t, pt.Definition); len(raw) > MaxDefinitionSize {
			t.Errorf("%s in Portuguese is %d bytes", tpl.ID, len(raw))
		}
		if pt.icon != tpl.icon || pt.ID != tpl.ID || pt.Version != tpl.Version || pt.RecommendedSpace != tpl.RecommendedSpace || mustJSON(t, pt.Roles) != mustJSON(t, tpl.Roles) {
			t.Errorf("%s: the two languages differ in more than text", tpl.ID)
		}
	}
}

func TestTheTwoLanguagesOfATemplateDifferInDisplayedTextOnly(t *testing.T) {
	shown := []string{"label", "text", "unit", "title", "body", "description"}
	all, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range all {
		read := func(def Definition) map[string]any {
			out := map[string]any{}
			leaves("", asJSON(t, def), func(at, key string, leaf any) {
				if slices.Contains(shown, key) || strings.Contains(at, "/option_labels/") {
					leaf = "text"
				}
				out[at] = leaf
			})
			return out
		}
		en, pt := read(tpl.Definition), read(tpl.In(TemplateLocalePTBR).Definition)
		if !maps.Equal(en, pt) {
			for at, leaf := range en {
				if pt[at] != leaf {
					t.Errorf("%s: %s is %v in English and %v in Portuguese", tpl.ID, at, leaf, pt[at])
				}
			}
			t.Errorf("%s: %d values in English, %d in Portuguese", tpl.ID, len(en), len(pt))
		}
	}
}

func TestNoTextOfATemplateEscapesItsTranslation(t *testing.T) {
	const seen = "\u00a4"
	identifier := regexp.MustCompile(`^([a-z/_][A-Za-z0-9/_.-]*|[0-9]{2}:[0-9]{2}|[A-Z]{3})?$`)
	all, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range all {
		def, err := cloneDefinition(tpl.Definition)
		if err != nil {
			t.Fatal(err)
		}
		if err := def.eachText(func(string, string) string { return seen }); err != nil {
			t.Fatal(err)
		}
		leaves("", asJSON(t, def), func(at, key string, leaf any) {
			text, ok := leaf.(string)
			if !ok || text == seen || key == "component" || key == "svgPath" || key == "requires" || identifier.MatchString(text) {
				return
			}
			t.Errorf("%s: %s is %q, which reads like text and is not translated", tpl.ID, at, text)
		})
		for _, f := range def.Collection.Fields {
			if f.Type == TypeChoice && len(f.OptionLabels) != len(f.Options) {
				t.Errorf("%s: a choice of %s has no label, so people would read its stored value", tpl.ID, f.Name)
			}
		}
	}
}

func TestAnIncompleteTranslationIsRefused(t *testing.T) {
	tpl := bundledTemplate(t, "inspection")
	raw, err := templatesFS.ReadFile("templates/pt-BR/inspection.json")
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		change func(*templateText)
		says   string
	}{
		"as it is":               {func(*templateText) {}, ""},
		"a missing text":         {func(tt *templateText) { delete(tt.Text, "Result") }, `"Result" has no translation`},
		"a text it doesn't have": {func(tt *templateText) { tt.Text["Colour"] = "Cor" }, `text "Colour": the template has no such text`},
		"a place it hasn't":      {func(tt *templateText) { tt.Places = map[string]string{"list/nothing.text": "Nada"} }, `places "list/nothing.text"`},
		"an empty text":          {func(tt *templateText) { tt.Text["Result"] = " " }, "is empty"},
		"another placeholder": {func(tt *templateText) {
			tt.Text["Failed inspection: {{site}} (#{{id}})"] = "Inspeção reprovada: {{local}} (#{{id}})"
		}, "other placeholders"},
		"no name": {func(tt *templateText) { tt.Name = "" }, "name"},
	} {
		tt, err := parseTemplateText(raw)
		if err != nil {
			t.Fatal(err)
		}
		c.change(&tt)
		_, err = tpl.translated(tt)
		if c.says == "" && err != nil || c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, bad := range []string{`{"name": "x", "texts": {}}`, string(raw) + "{}", "x"} {
		if _, err := parseTemplateText([]byte(bad)); err == nil {
			t.Errorf("accepted %.30s", bad)
		}
	}
}

func TestInstallingInALanguageGivesItsTextAndTheSameApp(t *testing.T) {
	w := newWorld(t)
	s := w.alicePrivate
	plain := w.mustInstall(w.alice, s, "team-tasks", nil)
	english := w.mustInstall(w.alice, s, "team-tasks", map[string]any{"locale": "en"})
	portuguese := w.mustInstall(w.alice, s, "team-tasks", map[string]any{"locale": "pt-BR"})
	named := w.mustInstall(w.alice, s, "team-tasks", map[string]any{"locale": "pt-BR", "name": "Obra"})
	if plain.Name != "Team tasks" || english.Name != "Team tasks" || portuguese.Name != "Tarefas da equipe" || named.Name != "Obra" {
		t.Fatalf("names = %q %q %q %q", plain.Name, english.Name, portuguese.Name, named.Name)
	}
	if plain.Origin != portuguese.Origin || plain.Icon != portuguese.Icon {
		t.Fatalf("%q %q, %q %q", plain.Origin, portuguese.Origin, plain.Icon, portuguese.Icon)
	}
	draft := func(a App) string { return mustJSON(t, w.view(w.alice, s, a).Draft) }
	bundled := mustJSON(t, bundledTemplate(t, "team-tasks").Definition)
	if draft(plain) != bundled || draft(english) != bundled {
		t.Fatal("an app installed with no language, or in English, is not the bundled definition")
	}
	pt := draft(portuguese)
	if !strings.Contains(pt, "Nova tarefa") || strings.Contains(pt, "New task") || pt != draft(named) {
		t.Fatalf("the Portuguese app: %s", pt)
	}
	live := w.publish(w.alice, s, portuguese)
	expect(t, w.act(w.alice, s, live, "add_task", map[string]any{"title": "Pintar", "status": "doing", "priority": "high"}, nil), http.StatusOK)
	items := w.items(w.alice, s, live)
	if len(items) != 1 || items[0]["status"] != "doing" || items[0]["priority"] != "high" {
		t.Fatalf("records = %v", items)
	}
	if labels, _ := items[0]["_labels"].(map[string]any); labels["status"] != "Em andamento" || labels["priority"] != "Alta" {
		t.Fatalf("labels = %v", items[0]["_labels"])
	}
	for _, bad := range []string{"pt", "fr", "EN", "../en"} {
		expect(t, w.install(w.alice, s, "team-tasks", map[string]any{"locale": bad}), http.StatusBadRequest)
	}
	expect(t, w.bob.do(http.MethodPost, installPath(s, "team-tasks"), map[string]any{"locale": "pt-BR"}), http.StatusNotFound)
}

func TestTheCardOfAPortugueseInspectionIsInPortuguese(t *testing.T) {
	f := newFX(t)
	app := f.mustInstall(f.alice, f.shared, "inspection", map[string]any{"locale": "pt-BR", "board": map[string]any{"space_id": f.maint.ID, "board_id": f.board}})
	app = f.publish(f.alice, f.shared, app)
	before := len(f.cards())
	captured := map[string]any{"place": where(nil), "signed": f.upload(f.alice, f.shared, app, "signed", testPNG(t, 300, 100), 6000), "notes": "Trinco quebrado"}
	expect(t, f.inspect(f.alice, app, "op-pt-000001", "Portão leste", "fail", captured), http.StatusOK)
	f.work()
	cards := f.cards()
	if len(cards) != before+1 || !strings.HasPrefix(cards[len(cards)-1].Title, "Inspeção reprovada: Portão leste (#") || cards[len(cards)-1].Column != "todo" {
		t.Fatalf("cards = %+v", cards)
	}
}

func TestAGalleryAppHasNoOtherLanguage(t *testing.T) {
	w := newWorld(t)
	tpl := bundledTemplate(t, "expense-tracker")
	tpl.TemplateVersion = TemplateVersion
	w.e.s.WithGallery(fakeGallery{"expense-tracker": json.RawMessage(mustJSON(t, tpl))})
	path := fmt.Sprintf("/api/workspaces/%d/spaces/%d/app-gallery/expense-tracker/install", w.ws, w.alicePrivate.ID)
	expect(t, w.alice.do(http.MethodPost, path, map[string]any{"locale": "pt-BR"}), http.StatusBadRequest)
	rec := w.alice.do(http.MethodPost, path, map[string]any{})
	expect(t, rec, http.StatusCreated)
	if a := decode[App](t, rec); a.Name != "Expense tracker" {
		t.Fatalf("installed = %+v", a)
	}
}

func TestAPortugueseAppInASharedSpaceGivesTheSameRoles(t *testing.T) {
	w := newWorld(t)
	s := w.crew()
	grants := func(body any) string {
		a := w.mustInstall(w.alice, s, "equipment-checkout", body)
		return mustJSON(t, decode[struct{ Grants []access.AppGrant }](t, w.alice.do(http.MethodGet, appPath(s, a.ID, "/roles"), nil)))
	}
	if en, pt := grants(nil), grants(map[string]any{"locale": "pt-BR"}); en != pt {
		t.Fatalf("roles in English %s, in Portuguese %s", en, pt)
	}
}

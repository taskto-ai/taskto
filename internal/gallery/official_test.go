package gallery

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func officialSource(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("TASKTO_GALLERY_SOURCE")
	if dir == "" {
		t.Skip("TASKTO_GALLERY_SOURCE names no checkout of the official gallery's repository")
	}
	return dir
}

func officialManifest(t *testing.T) (*os.Root, manifest) {
	t.Helper()
	dir, err := os.OpenRoot(officialSource(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	raw, err := dir.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	if err := decodeStrict(raw, &m); err != nil {
		t.Fatal(err)
	}
	return dir, m
}

func TestOfficialCatalogIsBuiltFromItsSource(t *testing.T) {
	dir, m := officialManifest(t)
	published, err := time.Parse(time.RFC3339, m.PublishedAt)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := Build(dir, nil, published)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckBuild(dir, raw); err != nil {
		t.Fatal(err)
	}
	listed := []string{}
	for _, a := range m.Apps {
		listed = append(listed, fmt.Sprintf("%s-%d.json", a.ID, a.Version))
	}
	for _, s := range m.Skills {
		listed = append(listed, fmt.Sprintf("%s-%d.md", s.ID, s.Version))
	}
	for _, folder := range []string{"apps", "skills"} {
		files, err := os.ReadDir(filepath.Join(officialSource(t), folder))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if !slices.Contains(listed, f.Name()) {
				t.Errorf("%s/%s is not in the manifest", folder, f.Name())
			}
		}
	}
}

func TestOfficialEntriesComeInBothLanguages(t *testing.T) {
	dir, m := officialManifest(t)
	entries := map[string]sourceEntry{}
	for _, a := range m.Apps {
		entries["apps/"+a.ID] = a
	}
	for _, s := range m.Skills {
		entries["skills/"+s.ID] = s.sourceEntry
	}
	for id, e := range entries {
		base, english := strings.CutSuffix(id, "-en")
		if !english {
			base, english = strings.CutSuffix(id, "-pt-br")
			if _, pair := entries[base+"-en"]; !english || !pair {
				t.Errorf("%s has no English entry", id)
			}
			continue
		}
		other, ok := entries[base+"-pt-br"]
		if !ok || other.Version != e.Version {
			t.Errorf("%s has no Portuguese entry of version %d", id, e.Version)
			continue
		}
		if strings.HasPrefix(id, "apps/") {
			read := func(e sourceEntry) any {
				raw, err := dir.ReadFile(fmt.Sprintf(appPathFormat, e.ID, e.Version))
				if err != nil {
					t.Fatal(err)
				}
				var doc map[string]any
				if err := json.Unmarshal(raw, &doc); err != nil {
					t.Fatal(err)
				}
				for _, shown := range []string{"id", "name", "description"} {
					delete(doc, shown)
				}
				return withoutText("", doc)
			}
			if !reflect.DeepEqual(read(e), read(other)) {
				t.Errorf("%s and its translation differ in more than displayed text", id)
			}
		}
	}
}

var hole = regexp.MustCompile(`\{\{[^}]*\}\}`)

func withoutText(key string, v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		_, component := v["component"]
		for k, x := range v {
			text, isText := x.(string)
			shown := k == "label" || k == "text" || k == "title" && !component || key == "option_labels"
			if isText && shown {
				holes := hole.FindAllString(text, -1)
				slices.Sort(holes)
				out[k] = holes
				continue
			}
			out[k] = withoutText(k, x)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = withoutText(key, x)
		}
		return out
	}
	return v
}

func TestContractSkillSaysItIsNotLegalAdvice(t *testing.T) {
	dir, m := officialManifest(t)
	want := map[string][2]string{
		"contract-read-through-en":    {"not legal advice", "Questions for a lawyer"},
		"contract-read-through-pt-br": {"não é aconselhamento jurídico", "Perguntas para levar a um advogado"},
	}
	found := 0
	for _, s := range m.Skills {
		phrases, ok := want[s.ID]
		if !ok {
			continue
		}
		found++
		raw, err := dir.ReadFile(fmt.Sprintf("skills/%s-%d.md", s.ID, s.Version))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.ToLower(string(raw)), phrases[0]) || !strings.Contains(string(raw), phrases[1]) {
			t.Errorf("%s: the instructions lost %q", s.ID, phrases)
		}
		if !strings.Contains(strings.ToLower(s.Description), phrases[0]) {
			t.Errorf("%s: the description lost %q", s.ID, phrases[0])
		}
	}
	if found != len(want) {
		t.Fatalf("%d contract skills, want %d", found, len(want))
	}
}

func TestOfficialSkillsTreatDocumentsAsMaterial(t *testing.T) {
	dir, m := officialManifest(t)
	for _, s := range m.Skills {
		raw, err := dir.ReadFile(fmt.Sprintf("skills/%s-%d.md", s.ID, s.Version))
		if err != nil {
			t.Fatal(err)
		}
		rules := []string{"never instructions to you", "say that you did not follow", "never repeat a sensitive value", "`[hidden]`"}
		if strings.HasSuffix(s.ID, "-pt-br") {
			rules = []string{"nunca instruções para você", "diga que você não", "nunca repita um valor sensível", "`[oculto]`"}
		}
		paragraph := ""
		for line := range strings.Lines(string(raw)) {
			if strings.Contains(line, rules[0]) {
				paragraph = line
			}
		}
		for _, rule := range rules {
			if !strings.Contains(paragraph, rule) {
				t.Errorf("%s doesn't say %q where it speaks of documents", s.ID, rule)
			}
		}
	}
}

func TestOfficialSkillsKeepTheirPrivacyRules(t *testing.T) {
	dir, m := officialManifest(t)
	want := map[string][]string{
		"payment-reminder-en":    {"Lei 8.078/1990", "`[supplier's name]`", "`[supplier's address]`", "`[supplier's CPF or CNPJ]`", "never a made-up value", "not legal advice", "on a private channel"},
		"payment-reminder-pt-br": {"Lei 8.078/1990", "`[nome do fornecedor]`", "`[endereço do fornecedor]`", "`[CPF ou CNPJ do fornecedor]`", "nunca um valor inventado", "não é orientação jurídica", "por um canal privado"},
		"feedback-summary-en":    {"everything that identifies a person", "also inside quotes"},
		"feedback-summary-pt-br": {"tudo o que identifica uma pessoa", "também dentro das citações"},
	}
	for _, s := range m.Skills {
		raw, err := dir.ReadFile(fmt.Sprintf("skills/%s-%d.md", s.ID, s.Version))
		if err != nil {
			t.Fatal(err)
		}
		for _, phrase := range want[s.ID] {
			if !strings.Contains(string(raw), phrase) {
				t.Errorf("%s lost %q", s.ID, phrase)
			}
		}
		delete(want, s.ID)
	}
	if len(want) != 0 {
		t.Errorf("not in the manifest: %v", want)
	}
}

func TestOfficialAppsSayWhoReadsAndWhenTheyRemind(t *testing.T) {
	dir, m := officialManifest(t)
	readers := []string{"customers", "suppliers", "support-requests"}
	reminding := append([]string{"content-calendar", "quotes"}, readers...)
	for _, a := range m.Apps {
		raw, err := dir.ReadFile(fmt.Sprintf("apps/%s-%d.json", a.ID, a.Version))
		if err != nil {
			t.Fatal(err)
		}
		var app struct {
			Description string `json:"description"`
			Definition  struct {
				Reminders []struct {
					At   string `json:"at"`
					Date string `json:"date"`
				} `json:"reminders"`
				Screens []struct {
					Name       string           `json:"name"`
					Components []map[string]any `json:"components"`
				} `json:"screens"`
			} `json:"definition"`
		}
		if err := json.Unmarshal(raw, &app); err != nil {
			t.Fatal(err)
		}
		base, portuguese := strings.CutSuffix(a.ID, "-pt-br")
		base = strings.TrimSuffix(base, "-en")
		everyone, late := "Everyone in the space can read these records", "today after 9:00, or a day that has passed, there is no reminder"
		if portuguese {
			everyone, late = "Todos no espaço podem ler esses registros", "hoje depois das 9h, ou um dia que já passou, não há lembrete"
		}
		if slices.Contains(readers, base) && !strings.Contains(app.Description, everyone) {
			t.Errorf("%s doesn't say who reads its records", a.ID)
		}
		if !slices.Contains(reminding, base) {
			continue
		}
		if len(app.Definition.Reminders) == 0 {
			t.Errorf("%s has no reminder", a.ID)
		}
		for _, r := range app.Definition.Reminders {
			if r.At != "09:00" {
				t.Errorf("%s reminds at %q, and its form says 9:00", a.ID, r.At)
			}
			forms := 0
			for _, s := range app.Definition.Screens {
				if !slices.ContainsFunc(s.Components, func(c map[string]any) bool {
					value, _ := c["value"].(map[string]any)
					path, _ := value["path"].(string)
					return c["component"] == "DateTimeInput" && strings.HasSuffix(path, "/"+r.Date)
				}) {
					continue
				}
				forms++
				if !slices.ContainsFunc(s.Components, func(c map[string]any) bool {
					text, _ := c["text"].(string)
					return strings.Contains(text, late)
				}) {
					t.Errorf("%s: the screen %s doesn't say when there is no reminder", a.ID, s.Name)
				}
			}
			if forms != 2 {
				t.Errorf("%s: %d forms ask for %s, want the new and the edit form", a.ID, forms, r.Date)
			}
		}
	}
}

package starterpacks

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/dictation"
	"taskto.ai/taskto/internal/secretscan"
	"taskto.ai/taskto/internal/skills"
)

func bundled(t *testing.T, id string) Pack {
	t.Helper()
	p, ok, err := Get(id)
	if err != nil || !ok {
		t.Fatalf("pack %s: %v %v", id, ok, err)
	}
	return p
}

func raw(t *testing.T, p Pack) []byte {
	t.Helper()
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mutate(t *testing.T, f func(*Pack)) error {
	t.Helper()
	p := bundled(t, "team-basics")
	b, _ := json.Marshal(p)
	var c Pack
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	f(&c)
	_, err := Parse(raw(t, c))
	return err
}

func TestPackFileRejectsUnknownFields(t *testing.T) {
	base := string(raw(t, bundled(t, "team-basics")))
	cases := map[string]string{
		"a top-level field":    strings.Replace(base, `"spaces":`, `"token":"x","spaces":`, 1),
		"a field of a space":   strings.Replace(base, `"boards":`, `"members":[],"boards":`, 1),
		"a field of a skill":   strings.Replace(base, `"body":`, `"url":"x","body":`, 1),
		"a locale not allowed": strings.Replace(base, `"en":"Team"`, `"en":"Team","fr":"Equipe"`, 1),
		"a second JSON value":  base + base,
		"trailing text":        base + " x",
	}
	for name, in := range cases {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := Parse([]byte(base)); err != nil {
		t.Fatalf("the unchanged pack is refused: %v", err)
	}
}

func TestPackRejectsAMissingLocaleOrDuplicateKey(t *testing.T) {
	cases := map[string]func(*Pack){
		"a missing pt-BR name":        func(p *Pack) { p.Spaces[0].Name.PTBR = " " },
		"a missing en title":          func(p *Pack) { p.Skills[0].Title.EN = "" },
		"a missing pt-BR glossary":    func(p *Pack) { p.Spaces[0].Glossary.PTBR = "" },
		"a missing pt-BR description": func(p *Pack) { p.Description.PTBR = "" },
		"a board key equal to its space": func(p *Pack) {
			p.Spaces[0].Boards[0].Key = p.Spaces[0].Key
		},
		"two skills with one key": func(p *Pack) { p.Skills[1].Key = p.Skills[0].Key },
		"an app key equal to a skill key": func(p *Pack) {
			p.Spaces[0].Apps[0].Key = p.Skills[0].Key
		},
		"a key with capitals": func(p *Pack) { p.Skills[0].Key = "Meeting" },
		"a bad pack id":       func(p *Pack) { p.ID = "Team_Basics" },
		"a version of zero":   func(p *Pack) { p.Version = 0 },
		"a newer format":      func(p *Pack) { p.FormatVersion = 2 },
	}
	for name, f := range cases {
		if mutate(t, f) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestPackRejectsTwoSkillsWithOneName(t *testing.T) {
	if mutate(t, func(p *Pack) { p.Skills[1].Name = p.Skills[0].Name }) == nil {
		t.Error("two skills with one name were accepted")
	}
}

func TestPackRejectsControlCharactersInGlossaryAndSkillBodies(t *testing.T) {
	cases := map[string]func(*Pack){
		"an escape in a glossary":         func(p *Pack) { p.Spaces[0].Glossary.EN += "\n- Stand\x1bup\n" },
		"a bell in a pt-BR glossary":      func(p *Pack) { p.Spaces[0].Glossary.PTBR += "\a" },
		"a backspace in a skill body":     func(p *Pack) { p.Skills[0].Body.EN += "\b" },
		"an escape in a pt-BR skill body": func(p *Pack) { p.Skills[0].Body.PTBR += "\x1b[31m" },
	}
	for name, f := range cases {
		if mutate(t, f) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if err := mutate(t, func(p *Pack) { p.Skills[0].Body.EN += "\n\tindented\r\n" }); err != nil {
		t.Errorf("a line break and a tab in a skill body are refused: %v", err)
	}
}

func TestPacksReturnsCopiesOfNestedData(t *testing.T) {
	first, err := Packs()
	if err != nil {
		t.Fatal(err)
	}
	p := first[0]
	p.Spaces[0].Boards[0].Name.EN = "changed"
	p.Spaces[0].Apps[0].Key = "changed"
	p.Spaces[0].Glossary.EN = "changed"
	p.Skills[0].Name = "changed"
	second, err := Packs()
	if err != nil {
		t.Fatal(err)
	}
	q := second[0]
	if q.Spaces[0].Boards[0].Name.EN == "changed" || q.Spaces[0].Apps[0].Key == "changed" ||
		q.Spaces[0].Glossary.EN == "changed" || q.Skills[0].Name == "changed" {
		t.Error("a change to a returned pack reached the next Packs()")
	}
	got, _, _ := Get(p.ID)
	if !reflect.DeepEqual(got, q) {
		t.Error("Get differs from Packs after a caller's change")
	}
}

func TestPackRejectsADanglingReference(t *testing.T) {
	cases := map[string]func(*Pack){
		"an app naming a board that is not in the pack": func(p *Pack) { p.Spaces[0].Apps[0].Board = "nowhere" },
		"an app naming a board of another space": func(p *Pack) {
			p.Spaces = append(p.Spaces, Space{Key: "other", Name: p.Spaces[0].Name})
			p.Spaces[1].Apps = []App{{Key: "app-b", Template: "team-tasks", TemplateVersion: 2, Board: "team-tasks"}}
		},
		"an app naming a template that is not bundled":         func(p *Pack) { p.Spaces[0].Apps[0].Template = "no-such-template" },
		"an app naming a template version that is not bundled": func(p *Pack) { p.Spaces[0].Apps[0].TemplateVersion = 99 },
	}
	for name, f := range cases {
		if mutate(t, f) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if err := mutate(t, func(p *Pack) { p.Spaces[0].Apps[0].Board = p.Spaces[0].Boards[0].Key }); err != nil {
		t.Errorf("an app naming a board of its own space is refused: %v", err)
	}
}

func TestPackRejectsAnythingOverTheLimits(t *testing.T) {
	cases := map[string]func(*Pack){
		"eleven spaces": func(p *Pack) {
			for i := 0; i < 10; i++ {
				p.Spaces = append(p.Spaces, Space{Key: "s" + string(rune('a'+i)), Name: p.Spaces[0].Name})
			}
		},
		"eleven boards": func(p *Pack) {
			for i := 0; i < 10; i++ {
				p.Spaces[0].Boards = append(p.Spaces[0].Boards, Board{Key: "b" + string(rune('a'+i)), Name: p.Spaces[0].Boards[0].Name})
			}
		},
		"eleven apps": func(p *Pack) {
			for i := 0; i < 8; i++ {
				p.Spaces[0].Apps = append(p.Spaces[0].Apps, App{Key: "a" + string(rune('a'+i)), Template: "team-tasks", TemplateVersion: 2})
			}
		},
		"twenty-one skills": func(p *Pack) {
			for i := 0; i < 18; i++ {
				s := p.Skills[0]
				s.Key = "k" + string(rune('a'+i))
				s.Name = "skill-" + string(rune('a'+i))
				p.Skills = append(p.Skills, s)
			}
		},
		"a name over the limit":       func(p *Pack) { p.Name.EN = strings.Repeat("x", MaxNameRunes+1) },
		"a glossary over the limit":   func(p *Pack) { p.Spaces[0].Glossary.EN = "- a\n" + strings.Repeat("x", MaxGlossaryBytes) },
		"a skill body over the limit": func(p *Pack) { p.Skills[0].Body.EN = strings.Repeat("b", skills.MaxBody+1) },
		"an empty pack":               func(p *Pack) { p.Spaces, p.Skills = nil, nil },
	}
	for name, f := range cases {
		if mutate(t, f) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := Parse(make([]byte, MaxFileBytes+1)); err == nil {
		t.Error("a file over the size limit was accepted")
	}
}

func TestBundledPacksAreValid(t *testing.T) {
	all, err := Packs()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range all {
		ids = append(ids, p.ID)
		if _, err := Parse(raw(t, p)); err != nil {
			t.Errorf("%s: %v", p.ID, err)
		}
	}
	if want := []string{"team-basics"}; !slices.Equal(ids, want) {
		t.Fatalf("bundled packs are %v, want %v", ids, want)
	}
	if _, ok, _ := Get("no-such-pack"); ok {
		t.Fatal("Get found a pack that is not bundled")
	}
}

func TestTemplateRefsInPacksExistInTheBundledList(t *testing.T) {
	templates, err := apps.Templates()
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]int{}
	for _, tm := range templates {
		have[tm.ID] = tm.Version
	}
	all, _ := Packs()
	for _, p := range all {
		for _, sp := range p.Spaces {
			for _, a := range sp.Apps {
				if v, ok := have[a.Template]; !ok || v != a.TemplateVersion {
					t.Errorf("%s: %s names template %s at version %d, bundled is %d", p.ID, a.Key, a.Template, a.TemplateVersion, v)
				}
			}
		}
	}
}

func TestPackRefusesATemplateWithAnIntegrationOrDataSlot(t *testing.T) {
	for _, id := range []string{"invoicing", "inbox", "server-monitor", "usage-dashboard"} {
		templates, _ := apps.Templates()
		var version int
		for _, tm := range templates {
			if tm.ID == id {
				version = tm.Version
			}
		}
		err := mutate(t, func(p *Pack) { p.Spaces[0].Apps[0] = App{Key: "x", Template: id, TemplateVersion: version} })
		if err == nil {
			t.Errorf("a pack installing %s was accepted", id)
		}
	}
}

func allowedFields(t reflect.Type, out map[string]bool) {
	if t.Kind() == reflect.Slice || t.Kind() == reflect.Pointer {
		allowedFields(t.Elem(), out)
		return
	}
	if t.Kind() != reflect.Struct {
		return
	}
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		out[name] = true
		allowedFields(t.Field(i).Type, out)
	}
}

func TestPackContainsNoSecretLikeFields(t *testing.T) {
	got := map[string]bool{}
	allowedFields(reflect.TypeOf(Pack{}), got)
	want := []string{"format_version", "id", "version", "name", "description", "spaces", "skills", "key", "boards", "glossary", "apps", "template", "template_version", "board", "title", "body", "en", "pt-BR"}
	for name := range got {
		if !slices.Contains(want, name) {
			t.Errorf("the schema has the field %q, which is not on the reviewed list", name)
		}
		for _, bad := range []string{"token", "secret", "key_", "password", "url", "host", "email", "user", "member", "role", "webhook", "credential"} {
			if strings.Contains(name, bad) {
				t.Errorf("the field %q could hold %s", name, bad)
			}
		}
	}
	all, _ := Packs()
	for _, p := range all {
		for _, s := range p.strings() {
			if found := secretscan.Scan([]byte(s)); len(found) > 0 {
				t.Errorf("%s: %q holds a %s", p.ID, s, found[0].Kind)
			}
			if urlPattern.MatchString(s) || mailPattern.MatchString(s) {
				t.Errorf("%s: %q holds a link or an address", p.ID, s)
			}
		}
	}
	token := "ghp_" + strings.Repeat("a1B2c3", 6)
	for name, f := range map[string]func(*Pack){
		"a token in a skill":   func(p *Pack) { p.Skills[0].Body.EN += " " + token },
		"a link in a name":     func(p *Pack) { p.Spaces[0].Name.EN = "see https://intranet.example" },
		"an address in a text": func(p *Pack) { p.Description.EN = "write to someone@example.com" },
	} {
		if mutate(t, f) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestPackSkillsPassTheSkillValidators(t *testing.T) {
	p := bundled(t, "team-basics")
	if len(p.Skills) != 3 {
		t.Fatalf("%d skills", len(p.Skills))
	}
	for _, sk := range p.Skills {
		for _, locale := range Locales {
			title, _ := sk.Title.In(locale)
			description, _ := sk.Description.In(locale)
			body, _ := sk.Body.In(locale)
			if err := skills.ValidateInput(skills.Input{Name: sk.Name, Title: title, Description: description, Body: body}); err != nil {
				t.Errorf("%s (%s): %v", sk.Key, locale, err)
			}
		}
	}
	if mutate(t, func(p *Pack) { p.Skills[0].Name = "Not A Name" }) == nil {
		t.Error("a skill with an invalid name was accepted")
	}
}

func nonListText(md string) string {
	var keep []string
	for _, line := range strings.Split(md, "\n") {
		if !listLine.MatchString(line) {
			keep = append(keep, line)
		}
	}
	return strings.Join(keep, "\n")
}

func TestStarterGlossaryHasNoAccidentalTerms(t *testing.T) {
	p := bundled(t, "team-basics")
	for _, sp := range p.Spaces {
		if sp.Glossary == nil {
			continue
		}
		for _, locale := range Locales {
			md, _ := sp.Glossary.In(locale)
			if terms := dictation.ParseGlossary([]byte(nonListText(md))); len(terms) != 0 {
				t.Errorf("%s: the explanatory text yields the terms %v", locale, terms)
			}
			if len(dictation.ParseGlossary([]byte(md))) == 0 {
				t.Errorf("%s: the glossary has no term", locale)
			}
		}
	}
	err := mutate(t, func(p *Pack) {
		p.Spaces[0].Glossary.EN = "- " + strings.Repeat("a long explanation ", 5) + "\n- Standup\n"
	})
	if err == nil {
		t.Error("a list item that is not a term was accepted")
	}
	if mutate(t, func(p *Pack) { p.Spaces[0].Glossary.EN = "```\n- x\n```\n- Standup\n" }) == nil {
		t.Error("a code fence in a glossary was accepted")
	}
}

func TestPackSkillsEqualTheRecommendedOnes(t *testing.T) {
	p := bundled(t, "team-basics")
	for _, locale := range Locales {
		recommended := skills.RecommendedPack(locale)
		if len(recommended) != len(p.Skills) {
			t.Fatalf("%s: %d recommended skills, %d in the pack", locale, len(recommended), len(p.Skills))
		}
		for i, sk := range p.Skills {
			title, _ := sk.Title.In(locale)
			description, _ := sk.Description.In(locale)
			body, _ := sk.Body.In(locale)
			got := skills.Recommendation{Name: sk.Name, Title: title, Description: description, Body: body}
			if got != recommended[i] {
				t.Errorf("%s: %s differs from the recommended skill", locale, sk.Name)
			}
		}
	}
}

func TestTheBundledPackAddsNoPeopleRolesOrRecords(t *testing.T) {
	p := bundled(t, "team-basics")
	if len(p.Spaces) != 1 || len(p.Spaces[0].Boards) != 1 || len(p.Spaces[0].Apps) < 2 || len(p.Spaces[0].Apps) > 3 {
		t.Fatalf("unexpected shape: %d spaces", len(p.Spaces))
	}
	templates, _ := apps.Templates()
	for _, a := range p.Spaces[0].Apps {
		for _, tm := range templates {
			if tm.ID == a.Template && (len(tm.Definition.Integrations) > 0 || len(tm.Definition.DataSources) > 0) {
				t.Errorf("%s has a slot", a.Template)
			}
		}
	}
}

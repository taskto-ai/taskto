package starterpacks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/dictation"
	"taskto.ai/taskto/internal/secretscan"
	"taskto.ai/taskto/internal/skills"
)

const (
	FormatVersion = 1

	MaxFileBytes     = 512 * 1024
	MaxSpaces        = 10
	MaxBoards        = 10
	MaxApps          = 10
	MaxSkills        = 20
	MaxNameRunes     = 80
	MaxDescription   = 400
	MaxGlossaryBytes = 16 * 1024
)

const (
	LocaleEN   = "en"
	LocalePTBR = "pt-BR"
)

var Locales = []string{LocaleEN, LocalePTBR}

var (
	idPattern   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	urlPattern  = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://`)
	mailPattern = regexp.MustCompile(`[^\s@]+@[^\s@]+\.[^\s@]+`)
	listLine    = regexp.MustCompile(`^\s{0,3}(?:[-*+]|\d{1,3}[.)])\s+\S`)
)

type Text struct {
	EN   string `json:"en"`
	PTBR string `json:"pt-BR"`
}

func (t Text) In(locale string) (string, bool) {
	switch locale {
	case LocaleEN:
		return t.EN, true
	case LocalePTBR:
		return t.PTBR, true
	}
	return "", false
}

type Board struct {
	Key  string `json:"key"`
	Name Text   `json:"name"`
}

type App struct {
	Key             string `json:"key"`
	Template        string `json:"template"`
	TemplateVersion int    `json:"template_version"`
	Board           string `json:"board,omitempty"`
}

type Space struct {
	Key      string  `json:"key"`
	Name     Text    `json:"name"`
	Boards   []Board `json:"boards"`
	Glossary *Text   `json:"glossary,omitempty"`
	Apps     []App   `json:"apps"`
}

type Skill struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Title       Text   `json:"title"`
	Description Text   `json:"description"`
	Body        Text   `json:"body"`
}

type Pack struct {
	FormatVersion int     `json:"format_version"`
	ID            string  `json:"id"`
	Version       int     `json:"version"`
	Name          Text    `json:"name"`
	Description   Text    `json:"description"`
	Spaces        []Space `json:"spaces"`
	Skills        []Skill `json:"skills"`
}

func Parse(raw []byte) (Pack, error) {
	if len(raw) > MaxFileBytes {
		return Pack{}, fmt.Errorf("the pack is over %d KiB", MaxFileBytes/1024)
	}
	var p Pack
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return Pack{}, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Pack{}, errors.New("the pack has more than one JSON value")
	}
	if err := p.check(); err != nil {
		return Pack{}, err
	}
	return p, nil
}

func (p Pack) check() error {
	if p.FormatVersion != FormatVersion {
		return fmt.Errorf("format_version is %d: this server reads %d", p.FormatVersion, FormatVersion)
	}
	if !idPattern.MatchString(p.ID) || p.Version < 1 {
		return errors.New("an id is lowercase letters, digits and -, and a version is from 1")
	}
	if err := checkText("name", p.Name, MaxNameRunes); err != nil {
		return err
	}
	if err := checkText("description", p.Description, MaxDescription); err != nil {
		return err
	}
	if len(p.Spaces) > MaxSpaces || len(p.Skills) > MaxSkills {
		return fmt.Errorf("a pack has at most %d spaces and %d skills", MaxSpaces, MaxSkills)
	}
	if len(p.Spaces) == 0 && len(p.Skills) == 0 {
		return errors.New("a pack holds at least a space or a skill")
	}
	keys := map[string]string{}
	claim := func(key, path string) error {
		if !idPattern.MatchString(key) {
			return fmt.Errorf("%s: the key %q is lowercase letters, digits and -", path, key)
		}
		if prev, ok := keys[key]; ok {
			return fmt.Errorf("%s: the key %q is already used by %s", path, key, prev)
		}
		keys[key] = path
		return nil
	}
	templates, err := apps.Templates()
	if err != nil {
		return err
	}
	for i, sp := range p.Spaces {
		if err := p.checkSpace(i, sp, claim, templates); err != nil {
			return err
		}
	}
	names := map[string]int{}
	for i, sk := range p.Skills {
		if err := checkSkill(i, sk, claim); err != nil {
			return err
		}
		if prev, ok := names[sk.Name]; ok {
			return fmt.Errorf("skills[%d]: the name %q is already used by skills[%d]", i, sk.Name, prev)
		}
		names[sk.Name] = i
	}
	return p.checkStrings()
}

func (p Pack) checkSpace(i int, sp Space, claim func(key, path string) error, templates []apps.Template) error {
	path := fmt.Sprintf("spaces[%d]", i)
	if err := claim(sp.Key, path); err != nil {
		return err
	}
	if err := checkText(path+".name", sp.Name, MaxNameRunes); err != nil {
		return err
	}
	if len(sp.Boards) > MaxBoards || len(sp.Apps) > MaxApps {
		return fmt.Errorf("%s: a space has at most %d boards and %d apps", path, MaxBoards, MaxApps)
	}
	boards := map[string]bool{}
	for j, b := range sp.Boards {
		bp := fmt.Sprintf("%s.boards[%d]", path, j)
		if err := claim(b.Key, bp); err != nil {
			return err
		}
		if err := checkText(bp+".name", b.Name, MaxNameRunes); err != nil {
			return err
		}
		boards[b.Key] = true
	}
	if sp.Glossary != nil {
		if err := checkGlossary(path+".glossary", *sp.Glossary); err != nil {
			return err
		}
	}
	for j, a := range sp.Apps {
		ap := fmt.Sprintf("%s.apps[%d]", path, j)
		if err := claim(a.Key, ap); err != nil {
			return err
		}
		if err := checkApp(ap, a, boards, templates); err != nil {
			return err
		}
	}
	return nil
}

func checkApp(path string, a App, boards map[string]bool, templates []apps.Template) error {
	if a.Board != "" && !boards[a.Board] {
		return fmt.Errorf("%s: the board %q is not in this space", path, a.Board)
	}
	for _, t := range templates {
		if t.ID != a.Template || t.Version != a.TemplateVersion {
			continue
		}
		if len(t.Definition.Integrations) > 0 || len(t.Definition.DataSources) > 0 {
			return fmt.Errorf("%s: the template %s reads outside services or server data, which a bundled pack does not install", path, a.Template)
		}
		return nil
	}
	return fmt.Errorf("%s: there is no bundled template %q at version %d", path, a.Template, a.TemplateVersion)
}

func checkSkill(i int, sk Skill, claim func(key, path string) error) error {
	path := fmt.Sprintf("skills[%d]", i)
	if err := claim(sk.Key, path); err != nil {
		return err
	}
	for _, locale := range Locales {
		title, _ := sk.Title.In(locale)
		description, _ := sk.Description.In(locale)
		body, _ := sk.Body.In(locale)
		if err := skills.ValidateInput(skills.Input{Name: sk.Name, Title: title, Description: description, Body: body}); err != nil {
			return fmt.Errorf("%s (%s): %w", path, locale, err)
		}
		if hasControl(body) {
			return fmt.Errorf("%s (%s): the body has a control character", path, locale)
		}
	}
	return nil
}

func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	})
}

func checkText(path string, t Text, maxRunes int) error {
	for _, locale := range Locales {
		v, _ := t.In(locale)
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("%s: the %s text is missing", path, locale)
		}
		if utf8.RuneCountInString(v) > maxRunes || !utf8.ValidString(v) {
			return fmt.Errorf("%s: the %s text is over %d characters or not valid text", path, locale, maxRunes)
		}
		if strings.ContainsFunc(v, unicode.IsControl) {
			return fmt.Errorf("%s: the %s text has a control character", path, locale)
		}
	}
	return nil
}

func checkGlossary(path string, t Text) error {
	for _, locale := range Locales {
		md, _ := t.In(locale)
		if strings.TrimSpace(md) == "" {
			return fmt.Errorf("%s: the %s text is missing", path, locale)
		}
		if len(md) > MaxGlossaryBytes || !utf8.ValidString(md) || strings.ContainsRune(md, 0) {
			return fmt.Errorf("%s: the %s text is over %d KiB or not valid text", path, locale, MaxGlossaryBytes/1024)
		}
		if hasControl(md) {
			return fmt.Errorf("%s: the %s text has a control character", path, locale)
		}
		if strings.Contains(md, "```") || strings.Contains(md, "~~~") || strings.HasPrefix(strings.TrimSpace(md), "---") {
			return fmt.Errorf("%s: the %s text has a code fence or front matter", path, locale)
		}
		items := 0
		for _, line := range strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
			if listLine.MatchString(line) {
				items++
			}
		}
		terms := dictation.ParseGlossary([]byte(md))
		if len(terms) != items {
			return fmt.Errorf("%s: %d list items of the %s text, but %d of them are terms a glossary accepts", path, items, locale, len(terms))
		}
	}
	return nil
}

func (p Pack) strings() []string {
	var out []string
	add := func(vs ...string) { out = append(out, vs...) }
	text := func(t Text) { add(t.EN, t.PTBR) }
	add(p.ID)
	text(p.Name)
	text(p.Description)
	for _, sp := range p.Spaces {
		add(sp.Key)
		text(sp.Name)
		if sp.Glossary != nil {
			text(*sp.Glossary)
		}
		for _, b := range sp.Boards {
			add(b.Key)
			text(b.Name)
		}
		for _, a := range sp.Apps {
			add(a.Key, a.Template, a.Board)
		}
	}
	for _, sk := range p.Skills {
		add(sk.Key, sk.Name)
		text(sk.Title)
		text(sk.Description)
		text(sk.Body)
	}
	return out
}

func (p Pack) checkStrings() error {
	for _, s := range p.strings() {
		if urlPattern.MatchString(s) || mailPattern.MatchString(s) {
			return errors.New("a pack holds no link or email address")
		}
		if found := secretscan.Scan([]byte(s)); len(found) > 0 {
			return fmt.Errorf("a pack holds no secret: a %s was found", found[0].Kind)
		}
	}
	return nil
}

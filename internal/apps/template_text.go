package apps

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

const (
	TemplateLocaleEN   = "en"
	TemplateLocalePTBR = "pt-BR"
)

var TemplateLocales = []string{TemplateLocaleEN, TemplateLocalePTBR}

type templateText struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Text        map[string]string `json:"text"`
	Places      map[string]string `json:"places"`
}

func (t Template) In(locale string) Template {
	if translated, ok := t.translations[locale]; ok {
		return translated
	}
	return t
}

func parseTemplateText(raw []byte) (templateText, error) {
	var tt templateText
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&tt); err != nil {
		return templateText{}, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return templateText{}, errors.New("the text has more than one JSON value")
	}
	return tt, nil
}

func (t Template) translated(tt templateText) (Template, error) {
	def, err := cloneDefinition(t.Definition)
	if err != nil {
		return Template{}, err
	}
	used := map[string]bool{}
	var problems []string
	err = def.eachText(func(place, text string) string {
		out, ok := tt.Places[place]
		if ok {
			used["places "+place] = true
		} else if out, ok = tt.Text[text]; ok {
			used["text "+text] = true
		}
		switch {
		case !ok:
			problems = append(problems, fmt.Sprintf("%s: %q has no translation", place, text))
		case strings.TrimSpace(out) == "":
			problems = append(problems, fmt.Sprintf("%s: the translation of %q is empty", place, text))
		case !slices.Equal(placeholders(text), placeholders(out)):
			problems = append(problems, fmt.Sprintf("%s: the translation of %q has other placeholders", place, text))
		}
		return out
	})
	if err != nil {
		return Template{}, err
	}
	for _, place := range sortedKeys(tt.Places) {
		if !used["places "+place] {
			problems = append(problems, fmt.Sprintf("places %q: the template has no such text", place))
		}
	}
	for _, text := range sortedKeys(tt.Text) {
		if !used["text "+text] {
			problems = append(problems, fmt.Sprintf("text %q: the template has no such text", text))
		}
	}
	if len(problems) > 0 {
		return Template{}, errors.New(strings.Join(problems, "; "))
	}
	t.translations = nil
	t.Name, t.Description, t.Definition = tt.Name, tt.Description, def
	return t, t.check()
}

var placeholder = regexp.MustCompile(`\{\{[^}]*\}\}`)

func placeholders(text string) []string {
	found := placeholder.FindAllString(text, -1)
	slices.Sort(found)
	return found
}

type visitText func(place, text string) string

func (d *Definition) eachText(visit visitText) error {
	if err := eachComponentText("", d.Components, visit); err != nil {
		return err
	}
	for _, screen := range d.Screens {
		if err := eachComponentText(screen.Name+"/", screen.Components, visit); err != nil {
			return err
		}
	}
	for _, field := range d.Collection.Fields {
		for _, option := range sortedKeys(field.OptionLabels) {
			field.OptionLabels[option] = visit("field."+field.Name+"."+option, field.OptionLabels[option])
		}
	}
	for _, name := range sortedKeys(d.Actions) {
		for i := range d.Actions[name].Effects {
			e := &d.Actions[name].Effects[i]
			place := fmt.Sprintf("action.%s.effects.%d.", name, i)
			for _, part := range []struct {
				name string
				text *string
			}{{"title", &e.Title}, {"body", &e.Body}, {"content", &e.Content}, {"description", &e.Description}, {"prompt", &e.Prompt}} {
				if *part.text != "" {
					*part.text = visit(place+part.name, *part.text)
				}
			}
		}
	}
	for i := range d.Reminders {
		r := &d.Reminders[i]
		r.Title = visit("reminder."+r.Name, r.Title)
	}
	if c := d.Contributions; c != nil {
		for i := range c.Widgets {
			w := &c.Widgets[i]
			w.Title = visit("widget."+w.ID, w.Title)
			for j := range w.Summaries {
				s := &w.Summaries[j]
				s.Label = visit("widget."+w.ID+"."+s.Summary, s.Label)
			}
		}
		if c.Pin != nil {
			c.Pin.Label = visit("pin", c.Pin.Label)
		}
	}
	return nil
}

var (
	componentTexts     = []string{"label", "text", "unit"}
	componentTextLists = map[string]string{"options": "label", "columns": "label", "details": "label", "tabs": "title"}
)

func eachComponentText(screen string, components []json.RawMessage, visit visitText) error {
	for i, raw := range components {
		var c map[string]any
		if err := json.Unmarshal(raw, &c); err != nil {
			return err
		}
		place := fmt.Sprintf("%s%v.", screen, c["id"])
		for _, prop := range componentTexts {
			if text, ok := c[prop].(string); ok {
				c[prop] = visit(place+prop, text)
			}
		}
		for _, list := range sortedKeys(componentTextLists) {
			prop := componentTextLists[list]
			items, _ := c[list].([]any)
			for j, item := range items {
				entry, _ := item.(map[string]any)
				if text, ok := entry[prop].(string); ok {
					entry[prop] = visit(fmt.Sprintf("%s%s.%d", place, list, j), text)
				}
			}
		}
		out, err := json.Marshal(c)
		if err != nil {
			return err
		}
		components[i] = out
	}
	return nil
}

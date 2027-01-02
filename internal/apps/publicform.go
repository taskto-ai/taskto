package apps

import (
	"errors"
	"maps"
	"slices"
	"strings"
)

const (
	ProblemScreenMissing = "screen_missing"
	ProblemShowsRecord   = "shows_record"
	ProblemBadComponent  = "bad_component"
	ProblemBadInput      = "bad_input"
	ProblemNotAllowed    = "component_not_allowed"
	ProblemButtons       = "button_count"
	ProblemButtonAction  = "button_action"
	ProblemContext       = "button_context"
	ProblemRequiredField = "required_field"
	ProblemBinding       = "binding"
	ProblemUnreachable   = "unreachable"
	ProblemNoInput       = "no_input"
	ProblemOutsideWrites = "input_outside_writes"
	ProblemInputInButton = "input_in_button"
)

type FormProblem struct {
	Code string
	msg  string
}

func (p *FormProblem) Error() string { return p.msg }

func problem(code, msg string) error { return &FormProblem{Code: code, msg: msg} }

func FormProblemCode(err error) string {
	var p *FormProblem
	if errors.As(err, &p) {
		return p.Code
	}
	return ""
}

type FormSpec struct {
	Screen Screen
	Fields []Field
	Shown  []Field
	Action string
}

func PublicForm(def Definition, screen string) (FormSpec, error) {
	s, ok := def.screen(screen)
	if !ok {
		return FormSpec{}, problem(ProblemScreenMissing, "screen not found")
	}
	if s.Record {
		return FormSpec{}, problem(ProblemShowsRecord, "screen shows a record")
	}
	fields := map[string]Field{}
	components := make([]map[string]any, 0, len(s.Components))
	var button map[string]any
	byID := map[string]map[string]any{}
	for _, raw := range s.Components {
		obj, err := decodeObject(raw)
		if err != nil {
			return FormSpec{}, problem(ProblemBadComponent, "invalid component")
		}
		components = append(components, obj)
		name, _ := obj["component"].(string)
		id, _ := obj["id"].(string)
		byID[id] = obj
		switch name {
		case "Row", "Column", "Card", "Tabs", "Divider", "Text", "Markdown", "Icon":
		case "TextField", "MarkdownInput", "CheckBox", "ChoicePicker", "Slider", "DateTimeInput":
			value, ok := obj["value"].(map[string]any)
			path, isPath := value["path"].(string)
			fieldName, found := strings.CutPrefix(path, "/"+DraftKey+"/")
			f, declared := def.Collection.field(fieldName)
			if !ok || !isPath || !found || len(value) != 1 || !declared || !publicInputType(name, f.Type, obj) {
				return FormSpec{}, problem(ProblemBadInput, "input must bind to a supported draft field")
			}
			if f.calculated() {
				continue
			}
			fields[fieldName] = f
		case "Button":
			if button != nil {
				return FormSpec{}, problem(ProblemButtons, "screen needs exactly one button")
			}
			button = obj
		default:
			return FormSpec{}, problem(ProblemNotAllowed, "component "+name+" is not allowed")
		}
	}
	if button == nil {
		return FormSpec{}, problem(ProblemButtons, "screen needs exactly one button")
	}
	if len(fields) == 0 {
		return FormSpec{}, problem(ProblemNoInput, "screen needs at least one input")
	}
	action, ok := button["action"].(map[string]any)
	event, eventOK := action["event"].(map[string]any)
	name, named := event["name"].(string)
	a, declared := def.Actions[name]
	if !ok || len(action) != 1 || !eventOK || !named || !declared || a.Kind != ActionInsert || a.Screen != "" || (a.Then != "" && a.Then != screen) || len(a.Effects) != 0 {
		return FormSpec{}, problem(ProblemButtonAction, "button must run an insert without effects or navigation")
	}
	for key := range event {
		if key != "name" && key != "context" {
			return FormSpec{}, problem(ProblemButtonAction, "invalid button event")
		}
	}
	context, ok := event["context"].(map[string]any)
	context = def.Collection.withoutCalculated(context)
	if !ok || len(context) != len(fields) {
		return FormSpec{}, problem(ProblemContext, "button context must submit the input fields")
	}
	for _, f := range def.Collection.Fields {
		if _, shown := fields[f.Name]; !shown && (f.Required || f.RequiredWhen != nil) {
			return FormSpec{}, problem(ProblemRequiredField, "required field "+f.Name+" is not in the form")
		}
	}
	for name := range fields {
		if a.Writes != nil && !slices.Contains(a.Writes, name) {
			return FormSpec{}, problem(ProblemOutsideWrites, "form input "+name+" is outside the action's writes")
		}
		v, ok := context[name].(map[string]any)
		if !ok || len(v) != 1 || v["path"] != "/"+DraftKey+"/"+name {
			return FormSpec{}, problem(ProblemContext, "button context must submit the input fields")
		}
	}
	readable := maps.Clone(fields)
	for _, f := range def.Collection.Fields {
		if f.calculated() && !slices.ContainsFunc(f.Calculation.Fields, func(name string) bool { _, in := readable[name]; return !in }) {
			readable[f.Name] = f
		}
	}
	for _, component := range components {
		if !publicPaths(component, readable) {
			return FormSpec{}, problem(ProblemBinding, "binding must read a form input")
		}
	}
	reached := reachable(s.Root, byID)
	for _, c := range components {
		if id, _ := c["id"].(string); !reached[id] {
			return FormSpec{}, problem(ProblemUnreachable, "a part of the screen can't be reached from its root")
		}
	}
	buttonID, _ := button["id"].(string)
	inButton := reachable(buttonID, byID)
	for id := range inButton {
		if _, edited := byID[id]["value"]; edited {
			return FormSpec{}, problem(ProblemInputInButton, "an input is inside the button")
		}
	}
	names := sortedKeys(fields)
	result := FormSpec{Screen: s, Action: name, Fields: make([]Field, 0, len(names))}
	for _, name := range names {
		result.Fields = append(result.Fields, fields[name])
	}
	result.Shown = shownCalculations(def.Collection, components)
	return result, nil
}

func shownCalculations(c Collection, components []map[string]any) []Field {
	needed := map[string]bool{}
	for _, component := range components {
		draftPaths(component, needed)
	}
	var shown []Field
	for _, f := range slices.Backward(c.Fields) {
		if !f.calculated() || !needed[f.Name] {
			continue
		}
		shown = append(shown, f)
		for _, name := range f.Calculation.Fields {
			needed[name] = true
		}
	}
	slices.Reverse(shown)
	return shown
}

func draftPaths(v any, found map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		if path, ok := x["path"].(string); ok {
			if name, in := strings.CutPrefix(path, "/"+DraftKey+"/"); in {
				found[name] = true
			}
		}
		for _, item := range x {
			draftPaths(item, found)
		}
	case []any:
		for _, item := range x {
			draftPaths(item, found)
		}
	}
}

func publicInputType(component, fieldType string, obj map[string]any) bool {
	switch component {
	case "TextField":
		if obj["variant"] == "number" {
			return fieldType == TypeNumber
		}
		return fieldType == TypeString
	case "MarkdownInput":
		return fieldType == TypeString
	case "CheckBox":
		return fieldType == TypeBoolean
	case "ChoicePicker":
		return fieldType == TypeChoice && obj["variant"] == "mutuallyExclusive"
	case "Slider":
		return fieldType == TypeNumber
	case "DateTimeInput":
		return fieldType == TypeDate && obj["enableTime"] != true
	}
	return false
}

func publicPaths(v any, fields map[string]Field) bool {
	switch x := v.(type) {
	case map[string]any:
		if p, exists := x["path"]; exists {
			path, ok := p.(string)
			name, found := strings.CutPrefix(path, "/"+DraftKey+"/")
			_, declared := fields[name]
			if !ok || !found || len(x) != 1 || !declared {
				return false
			}
		}
		for _, item := range x {
			if !publicPaths(item, fields) {
				return false
			}
		}
	case []any:
		for _, item := range x {
			if !publicPaths(item, fields) {
				return false
			}
		}
	}
	return true
}

func reachable(root string, byID map[string]map[string]any) map[string]bool {
	seen := map[string]bool{}
	var visit func(id string)
	visit = func(id string) {
		obj, ok := byID[id]
		if !ok || seen[id] {
			return
		}
		seen[id] = true
		for _, child := range childIDs(obj) {
			visit(child)
		}
	}
	visit(root)
	return seen
}

func childIDs(v any) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for key, item := range x {
			switch key {
			case "child":
				if id, ok := item.(string); ok {
					out = append(out, id)
				}
			case "children":
				if list, ok := item.([]any); ok {
					for _, c := range list {
						if id, ok := c.(string); ok {
							out = append(out, id)
						}
					}
				}
			default:
				out = append(out, childIDs(item)...)
			}
		}
	case []any:
		for _, item := range x {
			out = append(out, childIDs(item)...)
		}
	}
	return out
}

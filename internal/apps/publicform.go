package apps

import (
	"fmt"
	"slices"
	"strings"
)

type FormSpec struct {
	Screen Screen
	Fields []Field
	Action string
}

func PublicForm(def Definition, screen string) (FormSpec, error) {
	s, ok := def.screen(screen)
	if !ok {
		return FormSpec{}, fmt.Errorf("screen not found")
	}
	if s.Record {
		return FormSpec{}, fmt.Errorf("screen shows a record")
	}
	fields := map[string]Field{}
	components := make([]map[string]any, 0, len(s.Components))
	var button map[string]any
	for _, raw := range s.Components {
		obj, err := decodeObject(raw)
		if err != nil {
			return FormSpec{}, fmt.Errorf("invalid component")
		}
		components = append(components, obj)
		name, _ := obj["component"].(string)
		switch name {
		case "Row", "Column", "Card", "Tabs", "Modal", "Divider", "Text", "Markdown", "Icon":
		case "TextField", "MarkdownInput", "CheckBox", "ChoicePicker", "Slider", "DateTimeInput":
			value, ok := obj["value"].(map[string]any)
			path, isPath := value["path"].(string)
			fieldName, found := strings.CutPrefix(path, "/"+DraftKey+"/")
			f, declared := def.Collection.field(fieldName)
			if !ok || !isPath || !found || len(value) != 1 || !declared || !publicInputType(name, f.Type, obj) {
				return FormSpec{}, fmt.Errorf("input must bind to a supported draft field")
			}
			fields[fieldName] = f
		case "Button":
			if button != nil {
				return FormSpec{}, fmt.Errorf("screen needs exactly one button")
			}
			button = obj
		default:
			return FormSpec{}, fmt.Errorf("component %q is not allowed", name)
		}
	}
	if button == nil {
		return FormSpec{}, fmt.Errorf("screen needs exactly one button")
	}
	action, ok := button["action"].(map[string]any)
	event, eventOK := action["event"].(map[string]any)
	name, named := event["name"].(string)
	a, declared := def.Actions[name]
	if !ok || len(action) != 1 || !eventOK || !named || !declared || a.Kind != ActionInsert || a.Screen != "" || (a.Then != "" && a.Then != screen) || len(a.Effects) != 0 {
		return FormSpec{}, fmt.Errorf("button must run an insert without effects or navigation")
	}
	for key := range event {
		if key != "name" && key != "context" {
			return FormSpec{}, fmt.Errorf("invalid button event")
		}
	}
	context, ok := event["context"].(map[string]any)
	if !ok || len(context) != len(fields) {
		return FormSpec{}, fmt.Errorf("button context must submit the input fields")
	}
	for _, f := range def.Collection.Fields {
		if _, shown := fields[f.Name]; !shown && (f.Required || f.RequiredWhen != nil) {
			return FormSpec{}, fmt.Errorf("required field %q is not in the form", f.Name)
		}
	}
	for name := range fields {
		if a.Writes != nil && !slices.Contains(a.Writes, name) {
			return FormSpec{}, fmt.Errorf("form input %q is outside the action's writes", name)
		}
		v, ok := context[name].(map[string]any)
		if !ok || len(v) != 1 || v["path"] != "/"+DraftKey+"/"+name {
			return FormSpec{}, fmt.Errorf("button context must submit the input fields")
		}
	}
	for _, component := range components {
		if !publicPaths(component, fields) {
			return FormSpec{}, fmt.Errorf("binding must read a form input")
		}
	}
	names := sortedKeys(fields)
	result := FormSpec{Screen: s, Action: name, Fields: make([]Field, 0, len(names))}
	for _, name := range names {
		result.Fields = append(result.Fields, fields[name])
	}
	return result, nil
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

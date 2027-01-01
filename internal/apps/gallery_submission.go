package apps

import (
	"encoding/json"
	"fmt"
	"net/http"
)

type GallerySubmission struct {
	Revision     string          `json:"revision,omitempty"`
	Pending      bool            `json:"pending,omitempty"`
	Package      *GalleryPackage `json:"package,omitempty"`
	DraftVersion int64           `json:"draft_version"`
	Template     string          `json:"template,omitempty"`
	Omitted      int             `json:"omitted"`
}

func (s *Service) gallerySubmission(req request, r *http.Request) (any, error) {
	draft, err := s.previewDraft(r.Context(), req)
	if err != nil {
		return nil, err
	}
	return prepareSubmission(r.Context(), s.db, req, draft)
}

func submissionForm(version int64, collection Collection) (GallerySubmission, error) {
	out := GallerySubmission{DraftVersion: version}
	tpl := Template{TemplateVersion: calculationsTemplateVersion - 1, ID: "community-form", Version: 1, Name: "Entry form",
		Description: "Collect entries in a private form.", RecommendedSpace: "private"}
	def := &tpl.Definition
	def.DefinitionVersion = calculationsVersion - 1
	if collection.calculates() {
		tpl.TemplateVersion, def.DefinitionVersion = calculationsTemplateVersion, calculationsVersion
	}
	names := map[string]string{}
	def.Actions = map[string]Action{"save": {Kind: ActionInsert}}
	values := map[string]any{}
	var children []string
	var components []map[string]any
	for _, field := range collection.Fields {
		n := len(children) + 1
		name := fmt.Sprintf("field_%d", n)
		value := map[string]string{"path": "/draft/" + name}
		input := map[string]any{"id": name, "label": fmt.Sprintf("Field %d", n), "value": value}
		clean := Field{Name: name, Type: field.Type, Required: field.Required}
		switch field.Type {
		case TypeString:
			input["component"] = "TextField"
		case TypeNumber:
			input["component"], input["variant"] = "TextField", "number"
		case TypeBoolean:
			input["component"] = "CheckBox"
		case TypeDate:
			input["component"], input["enableDate"] = "DateTimeInput", true
		case TypeTime:
			input["component"], input["enableTime"] = "DateTimeInput", true
		case TypeChoice:
			clean.Options = []string{"A", "B"}
			input["component"], input["variant"] = "ChoicePicker", "mutuallyExclusive"
			input["options"] = []map[string]string{{"label": "A", "value": "A"}, {"label": "B", "value": "B"}}
		default:
			out.Omitted++
			continue
		}
		names[field.Name] = name
		if field.calculated() {
			clean.Calculation = field.Calculation
		} else {
			values[name] = value
		}
		def.Collection.Fields = append(def.Collection.Fields, clean)
		children = append(children, name)
		components = append(components, input)
	}
	for i, field := range def.Collection.Fields {
		if field.calculated() {
			def.Collection.Fields[i].Calculation = field.Calculation.renamed(names)
		}
	}
	if len(children) == 0 {
		return out, nil
	}
	components = append(components,
		map[string]any{"id": "root", "component": "Column", "children": append(children, "save")},
		map[string]any{"id": "save-label", "component": "Text", "text": "Save"},
		map[string]any{"id": "save", "component": "Button", "child": "save-label", "action": map[string]any{"event": map[string]any{"name": "save", "context": values}}},
	)
	for _, component := range components {
		raw, err := json.Marshal(component)
		if err != nil {
			return GallerySubmission{}, err
		}
		def.Components = append(def.Components, raw)
	}
	if err := tpl.check(); err != nil {
		return GallerySubmission{}, err
	}
	raw, err := json.MarshalIndent(tpl, "", "  ")
	if err != nil {
		return GallerySubmission{}, err
	}
	out.Template = string(raw)
	return out, nil
}

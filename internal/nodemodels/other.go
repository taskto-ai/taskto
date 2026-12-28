package nodemodels

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
)

type Stated struct {
	Context int64
	Tools   bool
	Images  bool
}

func (s Stated) Fits(p Program) bool {
	return s == Stated{} || p == Other && (s.Context == 0 || tokens(s.Context) != nil)
}

func (s Stated) fill(m Model) Model {
	if m.Context == nil && s.Context != 0 {
		stated := s.Context
		if m.ContextMax != nil {
			stated = min(stated, *m.ContextMax)
		}
		m.Context = &stated
	}
	if m.Tools == nil && s.Tools {
		m.Tools = &s.Tools
	}
	if m.Images == nil && s.Images {
		m.Images = &s.Images
	}
	return m
}

type otherEntry map[string]json.RawMessage

func said[T any](entry otherEntry, field string) T {
	var value, none T
	if json.Unmarshal(entry[field], &value) != nil {
		return none
	}
	return value
}

func (e otherEntry) runsElsewhere() bool {
	return said[string](e, "owned_by") == "remote" || said[string](e, "remote_host") != "" || said[string](e, "remote_model") != "" || runsInACloud(said[string](e, "id"))
}

func (e otherEntry) model() (m Model, answers bool) {
	id := said[string](e, "id")
	state := said[struct {
		Value string `json:"value"`
	}](e, "status").Value
	can := said[struct {
		In  []string `json:"input_modalities"`
		Out []string `json:"output_modalities"`
	}](e, "architecture")
	if state == "downloading" || state == "incomplete" || can.Out != nil && !slices.Contains(can.Out, "text") {
		return Model{}, false
	}
	inUse := said[struct {
		Context int64 `json:"n_ctx"`
		Trained int64 `json:"n_ctx_train"`
	}](e, "meta")
	m = Model{ID: id, Name: id, Context: tokens(inUse.Context), ContextMax: tokens(inUse.Trained)}
	length := tokens(said[int64](e, "context_length"))
	running := state == "loaded" || state == "sleeping"
	switch {
	case m.Context != nil:
	case running && length != nil:
		m.Context = length
	default:
		m.Context = tokens(said[int64](e, "max_model_len"))
	}
	if m.ContextMax == nil && !running {
		m.ContextMax = length
	}
	if can.In != nil {
		images := slices.Contains(can.In, "image")
		m.Images = &images
	}
	return m, true
}

func (d Declared) otherModels(ctx context.Context) ([]Model, error) {
	var listed struct {
		Data []otherEntry `json:"data"`
	}
	if err := d.read(ctx, http.MethodGet, openAIModelsPath, nil, &listed); err != nil {
		return nil, err
	}
	if listed.Data == nil {
		return nil, errReply
	}
	elsewhere := map[string]bool{}
	for _, e := range listed.Data {
		if e.runsElsewhere() {
			elsewhere[said[string](e, "id")] = true
		}
	}
	var models []Model
	for _, e := range listed.Data {
		if m, answers := e.model(); answers && !elsewhere[m.ID] {
			models = append(models, d.Stated.fill(m))
		}
	}
	return models, nil
}

package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

var ErrNotPublicForm = errors.New("the screen is not a public form")

type FormField struct {
	Name         string            `json:"name"`
	Type         string            `json:"type"`
	Required     bool              `json:"required"`
	MaxLength    int               `json:"max_length,omitempty"`
	Min          *float64          `json:"min,omitempty"`
	Max          *float64          `json:"max,omitempty"`
	Options      []string          `json:"options,omitempty"`
	OptionLabels map[string]string `json:"option_labels,omitempty"`
}

type PublicFormView struct {
	Components []json.RawMessage `json:"components" apitypes:"json,nonnull"`
	Fields     []FormField       `json:"fields" apitypes:"nonnull"`
}

func (s *Service) PublicFormTx(ctx context.Context, tx *sql.Tx, spaceID, appID int64, screen string) (PublicFormView, error) {
	ap, err := launchable(ctx, tx, spaceID, appID)
	if err != nil {
		return PublicFormView{}, err
	}
	if ap.liveDef == nil {
		return PublicFormView{}, ErrNotPublished
	}
	spec, err := PublicForm(*ap.liveDef, screen)
	if err != nil {
		return PublicFormView{}, errors.Join(ErrNotPublicForm, err)
	}
	view := PublicFormView{Components: spec.Screen.Components, Fields: make([]FormField, 0, len(spec.Fields))}
	if view.Components == nil {
		view.Components = []json.RawMessage{}
	}
	for _, f := range spec.Fields {
		view.Fields = append(view.Fields, FormField{Name: f.Name, Type: f.Type, Required: f.Required, MaxLength: f.MaxLength, Min: f.Min, Max: f.Max, Options: f.Options, OptionLabels: f.OptionLabels})
	}
	return view, nil
}

func (s *Service) SubmitPublicFormTx(ctx context.Context, tx *sql.Tx, publicationID, spaceID, appID int64, screen string, values map[string]any) error {
	_, err := s.insertPublicFormTx(ctx, tx, publicationID, spaceID, appID, screen, values)
	return err
}

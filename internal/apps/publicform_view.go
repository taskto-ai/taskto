package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/access"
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
	Calculation  *Calculation      `json:"calculation,omitempty"`
}

type PublicFormView struct {
	Root       string            `json:"root"`
	Revision   int64             `json:"revision"`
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
	view := PublicFormView{Root: spec.Screen.Root, Revision: ap.Live.Number, Components: spec.Screen.Components, Fields: make([]FormField, 0, len(spec.Fields))}
	if view.Components == nil {
		view.Components = []json.RawMessage{}
	}
	for _, f := range spec.Fields {
		view.Fields = append(view.Fields, FormField{Name: f.Name, Type: f.Type, Required: f.Required, MaxLength: f.MaxLength, Min: f.Min, Max: f.Max, Options: f.Options, OptionLabels: f.OptionLabels})
	}
	for _, f := range spec.Shown {
		view.Fields = append(view.Fields, FormField{Name: f.Name, Type: f.Type, Calculation: f.Calculation})
	}
	return view, nil
}

func (s *Service) SubmitPublicFormTx(ctx context.Context, tx *sql.Tx, publicationID, spaceID, appID int64, screen string, values map[string]any) error {
	_, err := s.insertPublicFormTx(ctx, tx, publicationID, spaceID, appID, screen, values)
	return err
}

type PublicFormList struct {
	Screens  []string          `json:"screens" apitypes:"nonnull"`
	Problems map[string]string `json:"problems" apitypes:"nonnull"`
}

func (s *Service) PublicForms(ctx context.Context, sp access.Space, actor Actor, appID int64) (PublicFormList, error) {
	list := PublicFormList{Screens: []string{}, Problems: map[string]string{}}
	err := s.access.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		cur, err := snap.Check(ctx, actor.UserID, sp.ID)
		if errors.Is(err, access.ErrNotFound) || (err == nil && (cur.Generation != sp.Generation || cur.WorkspaceID != sp.WorkspaceID)) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err = appAccessBy(ctx, snap, actor, sp.ID, appID); err != nil {
			return err
		}
		ap, err := launchable(ctx, tx, sp.ID, appID)
		if errors.Is(err, ErrOffline) || (err == nil && ap.liveDef == nil) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, screen := range ap.liveDef.Screens {
			if screen.Record {
				continue
			}
			if _, err := PublicForm(*ap.liveDef, screen.Name); err != nil {
				list.Problems[screen.Name] = FormProblemCode(err)
			} else {
				list.Screens = append(list.Screens, screen.Name)
			}
		}
		return nil
	})
	return list, err
}

func (s *Service) handlePublicForms(w http.ResponseWriter, r *http.Request) {
	req, ok := parse(w, r, true)
	if !ok {
		return
	}
	list, err := s.PublicForms(r.Context(), req.space, req.actor, req.app)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

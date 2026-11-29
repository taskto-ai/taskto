package agenttools

import (
	"context"
	"encoding/json"

	"taskto.ai/taskto/internal/skills"
)

type skillEntry struct {
	Name        string       `json:"name"`
	Title       string       `json:"title"`
	Description string       `json:"description"`
	Scope       skills.Scope `json:"scope"`
	SpaceID     *int64       `json:"space_id,omitempty"`
}

func (s *Service) listSkills(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct{}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	all, err := s.o.Skills.ForUser(ctx, c.Workspace, c.User)
	if err != nil {
		return nil, err
	}
	visible := skills.Visible(all)
	omitted := 0
	if len(visible) > skills.MaxListed {
		omitted = len(visible) - skills.MaxListed
		visible = visible[:skills.MaxListed]
	}
	out := struct {
		Skills  []skillEntry `json:"skills"`
		Omitted int          `json:"omitted"`
	}{Skills: make([]skillEntry, 0, len(visible)), Omitted: omitted}
	for _, sk := range visible {
		out.Skills = append(out.Skills, skillEntry{Name: sk.Name, Title: sk.Title, Description: sk.Description, Scope: sk.Scope, SpaceID: sk.SpaceID})
	}
	return out, nil
}

func (s *Service) readSkill(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		Name string `json:"name"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Name == "" {
		return nil, invalidf("name is required: a skill's name from list_skills")
	}
	all, err := s.o.Skills.ForUser(ctx, c.Workspace, c.User)
	if err != nil {
		return nil, err
	}
	sk, ok := skills.Find(all, a.Name)
	if !ok {
		return nil, skills.ErrNotFound
	}
	return struct {
		skillEntry
		Body string `json:"body"`
	}{skillEntry{Name: sk.Name, Title: sk.Title, Description: sk.Description, Scope: sk.Scope, SpaceID: sk.SpaceID}, sk.Body}, nil
}

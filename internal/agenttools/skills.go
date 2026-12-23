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
	all, err := s.o.Skills.ForAgent(ctx, c.Workspace, c.User, c.skillsConversation())
	if err != nil {
		return nil, err
	}
	visible := skills.Visible(all)
	out := skillList{Skills: make([]skillEntry, 0, min(len(visible), skills.MaxListed))}
	size := skillListFrame
	for _, sk := range visible {
		if len(out.Skills) == skills.MaxListed {
			break
		}
		entry := skillEntry{Name: sk.Name, Title: sk.Title, Description: sk.Description, Scope: sk.Scope, SpaceID: sk.SpaceID}
		raw, err := encode(entry)
		if err != nil {
			return nil, err
		}
		if size+len(raw)+1 > MaxResult {
			break
		}
		size += len(raw) + 1
		out.Skills = append(out.Skills, entry)
	}
	out.Omitted = len(visible) - len(out.Skills)
	return out, nil
}

type skillList struct {
	Skills  []skillEntry `json:"skills"`
	Omitted int          `json:"omitted"`
}

const skillListFrame = len(`{"skills":[],"omitted":000000}`)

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
	all, err := s.o.Skills.ForAgent(ctx, c.Workspace, c.User, c.skillsConversation())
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

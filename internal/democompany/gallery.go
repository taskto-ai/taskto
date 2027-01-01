package democompany

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

type Gallery struct {
	apps   map[string]galleryFile
	skills []gallerySkill
}

type gallerySkill struct {
	ID          string `json:"id"`
	Version     int    `json:"version"`
	Title       string `json:"title"`
	Description string `json:"description"`
	text        string
}

func (c *Company) ReadGallery(source fs.FS) (Gallery, error) {
	var manifest struct {
		Skills []gallerySkill `json:"skills"`
	}
	if err := readGalleryJSON(source, "manifest.json", &manifest); err != nil {
		return Gallery{}, err
	}
	g := Gallery{apps: make(map[string]galleryFile)}
	for _, id := range c.Skills {
		i := slices.IndexFunc(manifest.Skills, func(s gallerySkill) bool { return s.ID == id })
		if i < 0 {
			return Gallery{}, fmt.Errorf("manifest.json has no skill %q", id)
		}
		skill := manifest.Skills[i]
		name := fmt.Sprintf("skills/%s-%d.md", id, skill.Version)
		text, err := fs.ReadFile(source, name)
		if err != nil {
			return Gallery{}, err
		}
		skill.text = string(text)
		if strings.TrimSpace(skill.text) == "" {
			return Gallery{}, fmt.Errorf("%s is empty", name)
		}
		g.skills = append(g.skills, skill)
	}
	for _, space := range c.Spaces {
		for _, app := range space.Apps {
			if app.Gallery == "" {
				continue
			}
			name := "apps/" + app.Gallery + ".json"
			var file galleryFile
			if err := readGalleryJSON(source, name, &file); err != nil {
				return Gallery{}, err
			}
			if file.Name == "" || len(file.Definition) == 0 || string(file.Definition) == "null" {
				return Gallery{}, fmt.Errorf("%s needs a name and a definition", name)
			}
			g.apps[app.Gallery] = file
		}
	}
	return g, nil
}

func readGalleryJSON(source fs.FS, name string, into any) error {
	raw, err := fs.ReadFile(source, name)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

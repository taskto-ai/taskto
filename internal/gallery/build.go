package gallery

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/skills"
)

type sourceEntry struct {
	ID         string   `json:"id"`
	Version    int      `json:"version"`
	Categories []string `json:"categories"`
}

type sourceSkill struct {
	sourceEntry
	Title       string `json:"title"`
	Description string `json:"description"`
}

type manifest struct {
	Sequence    int64         `json:"sequence"`
	PublishedAt string        `json:"published_at"`
	ExpiresAt   string        `json:"expires_at"`
	Apps        []sourceEntry `json:"apps"`
	Skills      []sourceSkill `json:"skills"`
}

func readSource(dir *os.Root, path string, limit int64) ([]byte, error) {
	f, err := dir.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("invalid gallery file %s", path)
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(raw)) > limit {
		return nil, errTooLarge
	}
	return raw, err
}

func Build(dir *os.Root, previous []byte, now time.Time) ([]byte, error) {
	src, err := readSource(dir, "manifest.json", MaxCatalogBytes)
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := decodeStrict(src, &m); err != nil {
		return nil, err
	}
	if m.Apps == nil || m.Skills == nil || len(m.Apps) > MaxApps || len(m.Skills) > MaxSkills {
		return nil, errors.New("invalid apps or skills list")
	}
	if previous != nil {
		var prior catalog
		if len(previous) > MaxCatalogBytes || decodeStrict(previous, &prior) != nil || prior.Sequence < 1 || m.Sequence <= prior.Sequence {
			return nil, errors.New("expected a previous catalog with a lower sequence")
		}
	}
	c := catalog{Format: CatalogFormat, Sequence: m.Sequence, PublishedAt: m.PublishedAt, ExpiresAt: m.ExpiresAt, Apps: []entry{}, Skills: []skillEntry{}}
	for _, a := range m.Apps {
		if !idPattern.MatchString(a.ID) || a.Version < 1 {
			return nil, errors.New("invalid app id or version")
		}
		path := fmt.Sprintf(appPathFormat, a.ID, a.Version)
		raw, err := readSource(dir, path, MaxAppBytes)
		if err != nil {
			return nil, err
		}
		t, err := apps.ParseTemplate(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if t.ID != a.ID || t.Version != a.Version {
			return nil, fmt.Errorf("%s does not match the template", path)
		}
		c.Apps = append(c.Apps, entry{ID: a.ID, Version: a.Version, Categories: a.Categories, Name: t.Name, Description: t.Description, RecommendedSpace: t.RecommendedSpace, MinTemplateVersion: t.TemplateVersion, Path: path, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), Size: int64(len(raw))})
	}
	for _, a := range m.Skills {
		if !idPattern.MatchString(a.ID) || a.Version < 1 {
			return nil, errors.New("invalid skill id or version")
		}
		path := fmt.Sprintf("skills/%s-%d.md", a.ID, a.Version)
		raw, err := readSource(dir, path, skills.MaxBody)
		if err != nil {
			return nil, err
		}
		e := skillEntry{ID: a.ID, Version: a.Version, Categories: a.Categories, Title: a.Title, Description: a.Description, Path: path, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), Size: int64(len(raw))}
		if err := e.verify(raw); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		c.Skills = append(c.Skills, e)
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	if len(raw) > MaxCatalogBytes {
		return nil, errTooLarge
	}
	s := Service{now: func() time.Time { return now }}
	if _, err := s.parse(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func CheckBuild(dir *os.Root, expected []byte) error {
	raw, err := readSource(dir, catalogFile, MaxCatalogBytes)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, expected) {
		return errors.New("catalog differs from the manifest or file contents")
	}
	return nil
}

func Previous(path string) ([]byte, error) {
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return readSource(dir, filepath.Base(path), MaxCatalogBytes)
}

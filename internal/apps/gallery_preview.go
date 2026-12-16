package apps

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/access"
)

type GalleryUpdate struct {
	Status       string          `json:"status"`
	Installed    int             `json:"installed,omitempty"`
	Available    int             `json:"available,omitempty"`
	DraftVersion int64           `json:"draft_version"`
	Changes      []GalleryChange `json:"changes" apitypes:"nonnull"`
}

type GalleryChange struct {
	Path      string `json:"path"`
	Operation string `json:"operation"`
	Conflict  bool   `json:"conflict"`
	Review    bool   `json:"review"`
	Proposed  string `json:"proposed,omitempty"`
}

func (s *Service) previewDraft(ctx context.Context, req request) (App, error) {
	var draft App
	err := s.access.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		acc, err := appAccessBy(ctx, snap, req.actor, req.space.ID, req.app)
		if err != nil {
			return err
		}
		if err := need(acc, access.CapDesign); err != nil {
			return err
		}
		draft, err = app(ctx, tx, req.space.ID, req.app)
		return err
	})
	return draft, err
}

func (f GalleryFile) previewDefinition(id string) (Definition, bool) {
	template, err := f.checked(id)
	return template.Definition, err == nil
}

func (s *Service) galleryUpdate(req request, r *http.Request) (any, error) {
	ctx := r.Context()
	draft, err := s.previewDraft(ctx, req)
	if err != nil {
		return nil, err
	}
	origin, ok := strings.CutPrefix(draft.Origin, "gallery:")
	if !ok {
		return nil, ErrNotFound
	}
	id, version, _ := strings.Cut(origin, "@")
	base := GalleryFile{}
	base.Version, _ = strconv.Atoi(version)
	out := GalleryUpdate{Status: "unknown_base", DraftVersion: draft.Version, Changes: []GalleryChange{}}
	err = s.db.QueryRowContext(ctx, `SELECT source, sequence, template, sha256 FROM app_gallery_bases WHERE app_id = ?`, draft.ID).
		Scan(&base.Source, &base.Sequence, &base.Raw, &base.SHA256)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	installed, valid := base.previewDefinition(id)
	if !valid || origin != fmt.Sprintf("%s@%d", id, base.Version) {
		return out, nil
	}
	out.Installed = base.Version
	out.Status = "unavailable"
	if s.gallery == nil {
		return out, nil
	}
	file, err := s.gallery.GalleryTemplate(ctx, id)
	if errors.Is(err, ErrGalleryNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if file.Source != base.Source || file.Sequence < base.Sequence || file.Version < base.Version {
		return out, nil
	}
	next, valid := file.previewDefinition(id)
	if !valid {
		return out, nil
	}
	if file.Version == base.Version {
		if file.SHA256 == base.SHA256 {
			out.Status = "current"
		}
		return out, nil
	}
	if file.Sequence == base.Sequence {
		return out, nil
	}
	out.Status = "available"
	out.Available = file.Version
	out.Changes, err = galleryChanges(installed, draft.draftDef, next)
	return out, err
}

func galleryChanges(base, local, next Definition) ([]GalleryChange, error) {
	var trees [3]map[string]any
	for i, d := range []Definition{base, local, next} {
		raw, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&trees[i]); err != nil {
			return nil, err
		}
		tree := trees[i]
		delete(tree, "requires")
		fields := tree["collection"].(map[string]any)
		order := indexGalleryList(fields, "fields", "name")
		fields["order"] = order
		indexGalleryList(tree, "components", "id")
		indexGalleryList(tree, "screens", "name")
		screens, _ := tree["screens"].(map[string]any)
		for _, screen := range screens {
			indexGalleryList(screen.(map[string]any), "components", "id")
		}
	}
	changes := []GalleryChange{}
	compareGallery(&changes, "", trees[0], trees[1], trees[2])
	return changes, nil
}

func indexGalleryList(tree map[string]any, key, by string) []string {
	list, ok := tree[key].([]any)
	if !ok {
		return nil
	}
	entries := map[string]any{}
	order := []string{}
	for _, entry := range list {
		obj, ok := entry.(map[string]any)
		if !ok {
			return nil
		}
		name, ok := obj[by].(string)
		if !ok || entries[name] != nil {
			return nil
		}
		order = append(order, name)
		entries[name] = obj
	}
	tree[key] = entries
	return order
}

var galleryPathEscape = strings.NewReplacer("~", "~0", "/", "~1")

func compareGallery(changes *[]GalleryChange, path string, base, local, next any) {
	if reflect.DeepEqual(base, next) || reflect.DeepEqual(local, next) {
		return
	}
	review := false
	switch path {
	case "/integrations", "/data_sources", "/actions", "/schedules", "/reminders":
		review = true
	}
	a, aOK := base.(map[string]any)
	b, bOK := local.(map[string]any)
	c, cOK := next.(map[string]any)
	if !review && aOK && bOK && cOK {
		keys := maps.Clone(a)
		maps.Copy(keys, c)
		for _, k := range sortedKeys(keys) {
			segment := galleryPathEscape.Replace(k)
			compareGallery(changes, path+"/"+segment, a[k], b[k], c[k])
		}
		return
	}
	change := GalleryChange{Path: path, Operation: "change", Conflict: !reflect.DeepEqual(base, local), Review: review}
	if base == nil {
		change.Operation = "add"
	} else if next == nil {
		change.Operation = "remove"
	}
	if !review && next != nil {
		if value, err := json.Marshal(next); err == nil && len(value) <= 240 {
			change.Proposed = string(value)
		}
	}
	*changes = append(*changes, change)
}

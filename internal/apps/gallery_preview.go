package apps

import (
	"bytes"
	"context"
	"crypto/sha256"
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
	Revision     string          `json:"revision,omitempty"`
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
	plan, err := s.galleryPlan(ctx, draft, r.URL.Query().Get("details") == "1")
	return plan.preview, err
}

type galleryPlan struct {
	preview    GalleryUpdate
	id         string
	file, base GalleryFile
	trees      [3]map[string]any
}

func (s *Service) galleryPlan(ctx context.Context, draft App, details bool) (galleryPlan, error) {
	origin, ok := strings.CutPrefix(draft.Origin, "gallery:")
	if !ok {
		return galleryPlan{}, ErrNotFound
	}
	id, version, _ := strings.Cut(origin, "@")
	base := GalleryFile{}
	base.Version, _ = strconv.Atoi(version)
	out := GalleryUpdate{Status: "unknown_base", DraftVersion: draft.Version, Changes: []GalleryChange{}}
	err := s.db.QueryRowContext(ctx, `SELECT source, sequence, template, sha256 FROM app_gallery_bases WHERE app_id = ?`, draft.ID).
		Scan(&base.Source, &base.Sequence, &base.Raw, &base.SHA256)
	if errors.Is(err, sql.ErrNoRows) {
		return galleryPlan{preview: out}, nil
	}
	if err != nil {
		return galleryPlan{}, err
	}
	installed, valid := base.previewDefinition(id)
	if !valid || origin != fmt.Sprintf("%s@%d", id, base.Version) {
		return galleryPlan{preview: out}, nil
	}
	out.Installed = base.Version
	out.Status = "unavailable"
	if s.gallery == nil {
		return galleryPlan{preview: out}, nil
	}
	file, err := s.gallery.GalleryTemplate(ctx, id, nil)
	if errors.Is(err, ErrGalleryNotFound) {
		return galleryPlan{preview: out}, nil
	}
	if err != nil {
		return galleryPlan{}, err
	}
	if file.Source != base.Source || file.Sequence < base.Sequence || file.Version < base.Version {
		return galleryPlan{preview: out}, nil
	}
	next, valid := file.previewDefinition(id)
	if !valid {
		return galleryPlan{preview: out}, nil
	}
	if file.Version == base.Version {
		if file.SHA256 == base.SHA256 {
			out.Status = "current"
		}
		return galleryPlan{preview: out}, nil
	}
	if file.Sequence == base.Sequence {
		return galleryPlan{preview: out}, nil
	}
	out.Status = "available"
	out.Available = file.Version
	out.Revision = fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%d:%d:%s:%d:%s:%s:%d:%s", draft.ID, draft.Version, id, base.Sequence, base.SHA256, file.Source, file.Sequence, file.SHA256)))
	trees, err := galleryTrees(installed, draft.draftDef, next)
	if err != nil {
		return galleryPlan{}, err
	}
	compareGallery(&out.Changes, "", trees[0], trees[1], trees[2], details, nil)
	return galleryPlan{preview: out, id: id, file: file, base: base, trees: trees}, nil
}

func galleryTrees(base, local, next Definition) ([3]map[string]any, error) {
	var trees [3]map[string]any
	for i, d := range []Definition{base, local, next} {
		raw, err := json.Marshal(d)
		if err != nil {
			return trees, err
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&trees[i]); err != nil {
			return trees, err
		}
		tree := trees[i]
		delete(tree, "requires")
		fields := tree["collection"].(map[string]any)
		order := indexGalleryList(fields, "fields", "name")
		fields["order"] = order
		tree["component_order"] = indexGalleryList(tree, "components", "id")
		tree["screen_order"] = indexGalleryList(tree, "screens", "name")
		screens, _ := tree["screens"].(map[string]any)
		for _, screen := range screens {
			row := screen.(map[string]any)
			row["component_order"] = indexGalleryList(row, "components", "id")
		}
	}
	return trees, nil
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

type absent struct{}

func galleryValue(tree map[string]any, key string) any {
	if v, ok := tree[key]; ok {
		return v
	}
	return absent{}
}

func compareGallery(changes *[]GalleryChange, path string, base, local, next any, details bool, choices []string) any {
	if reflect.DeepEqual(base, next) || reflect.DeepEqual(local, next) {
		return local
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
			v := compareGallery(changes, path+"/"+segment, galleryValue(a, k), galleryValue(b, k), galleryValue(c, k), details, choices)
			if v == (absent{}) {
				delete(b, k)
			} else {
				b[k] = v
			}
		}
		return b
	}
	change := GalleryChange{Path: path, Operation: "change", Conflict: !reflect.DeepEqual(base, local), Review: review}
	if base == (absent{}) || base == nil {
		change.Operation = "add"
	} else if next == (absent{}) {
		change.Operation = "remove"
	}
	if (details || !review) && next != (absent{}) {
		if value, err := json.Marshal(next); err == nil && (details || len(value) <= 240) {
			change.Proposed = string(value)
		}
	}
	*changes = append(*changes, change)
	if choices != nil && choices[len(*changes)-1] == "gallery" {
		return next
	}
	return local
}

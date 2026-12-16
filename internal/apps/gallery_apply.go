package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

type galleryConfirmation struct {
	Revision string   `json:"revision"`
	Choices  []string `json:"choices"`
	Confirm  bool     `json:"confirm"`
}

func (s *Service) handleGalleryApply(w http.ResponseWriter, r *http.Request) {
	req, ok := parse(w, r, true)
	if !ok {
		return
	}
	var in galleryConfirmation
	if !readJSON(w, r, &in) {
		return
	}
	updated, err := s.applyGallery(r.Context(), req, in)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Service) applyGallery(ctx context.Context, req request, in galleryConfirmation) (App, error) {
	draft, err := s.previewDraft(ctx, req)
	if err != nil {
		return App{}, err
	}
	plan, err := s.galleryPlan(ctx, draft, false)
	if err != nil {
		return App{}, err
	}
	if !in.Confirm || plan.preview.Status != "available" || plan.preview.Revision != in.Revision || len(in.Choices) != len(plan.preview.Changes) {
		return App{}, ErrStale
	}
	for _, choice := range in.Choices {
		if choice != "local" && choice != "gallery" {
			return App{}, invalidf("choose local or gallery for each change")
		}
	}
	var changes []GalleryChange
	trees := plan.trees
	compareGallery(&changes, "", trees[0], trees[1], trees[2], false, in.Choices)
	def, err := restoreGallery(trees[1])
	if err != nil {
		return App{}, err
	}
	return s.updateApp(ctx, req.space, req.actor, req.app, Changes{Version: draft.Version, Definition: &def, gallery: &plan})
}

func restoreGallery(tree map[string]any) (Definition, error) {
	restoreGalleryList(tree["collection"].(map[string]any), "fields", "order")
	restoreGalleryList(tree, "components", "component_order")
	for _, row := range restoreGalleryList(tree, "screens", "screen_order") {
		restoreGalleryList(row, "components", "component_order")
	}
	raw, err := json.Marshal(tree)
	if err != nil {
		return Definition{}, err
	}
	var d Definition
	if err := json.Unmarshal(raw, &d); err != nil {
		return Definition{}, invalidf("incompatible gallery selections")
	}
	return d, nil
}

func restoreGalleryList(tree map[string]any, key, orderKey string) []map[string]any {
	order, _ := tree[orderKey].([]string)
	delete(tree, orderKey)
	entries, ok := tree[key].(map[string]any)
	if !ok {
		return nil
	}
	rows := make([]map[string]any, 0, len(entries))
	for _, name := range append(order, sortedKeys(entries)...) {
		if row, ok := entries[name].(map[string]any); ok {
			rows = append(rows, row)
			delete(entries, name)
		}
	}
	tree[key] = rows
	return rows
}

func (s *Service) advanceGallery(ctx context.Context, tx *sql.Tx, cur App, p galleryPlan) error {
	if cur.ArchivedAt != nil {
		return ErrStale
	}
	f, err := s.gallery.GalleryTemplate(ctx, p.id, tx)
	if errors.Is(err, ErrGalleryNotFound) {
		return ErrStale
	}
	if err != nil {
		return err
	}
	if f.Source != p.file.Source || f.Sequence != p.file.Sequence || f.SHA256 != p.file.SHA256 || f.Version != p.file.Version {
		return ErrStale
	}
	if _, err := f.checked(p.id); err != nil {
		return ErrStale
	}
	res, err := tx.ExecContext(ctx, `UPDATE app_gallery_bases SET sequence=?,template=?,sha256=?
 WHERE app_id=? AND source=? AND sequence=? AND sha256=? AND template=?`, f.Sequence, string(f.Raw), f.SHA256, cur.ID, f.Source, p.base.Sequence, p.base.SHA256, string(p.base.Raw))
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrStale
	}
	_, err = tx.ExecContext(ctx, `UPDATE apps SET origin=? WHERE id=?`, fmt.Sprintf("gallery:%s@%d", p.id, f.Version), cur.ID)
	return err
}

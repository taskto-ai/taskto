package apps

import (
	"context"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
)

// GallerySource returns the stored template bytes, which are checked on every install.
type GallerySource interface {
	GalleryTemplate(context.Context, string) ([]byte, error)
}

var ErrGalleryNotFound = errors.New("gallery app not found")

func (s *Service) WithGallery(source GallerySource) *Service { s.gallery = source; return s }

func (s *Service) installGallery(ctx context.Context, sp access.Space, a Actor, id string, in Install) (App, error) {
	if err := may(sp, access.Write); err != nil {
		return App{}, err
	}
	if s.gallery == nil {
		return App{}, &statusError{http.StatusNotFound, apierr.CodeAppGalleryNotFound, "no such gallery app", nil}
	}
	raw, err := s.gallery.GalleryTemplate(ctx, id)
	if errors.Is(err, ErrGalleryNotFound) {
		return App{}, &statusError{http.StatusNotFound, apierr.CodeAppGalleryNotFound, "no such gallery app", nil}
	}
	if err != nil {
		return App{}, err
	}
	t, err := ParseTemplate(raw)
	if err != nil {
		return App{}, err
	}
	if t.ID != id {
		return App{}, errors.New("stored gallery template ID does not match")
	}
	return s.installTemplate(ctx, sp, a, t, in, "gallery")
}

func (s *Service) handleGalleryInstall(w http.ResponseWriter, r *http.Request) {
	req, ok := parse(w, r, false)
	if !ok {
		return
	}
	var in Install
	if !readJSON(w, r, &in) {
		return
	}
	app, err := s.installGallery(r.Context(), req.space, req.actor, r.PathValue("galleryApp"), in)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, app)
}

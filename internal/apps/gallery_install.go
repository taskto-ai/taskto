package apps

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
)

type GalleryFile struct {
	Raw      []byte
	Source   string
	Sequence int64
	SHA256   string
	Version  int
}

func (f GalleryFile) checked(id string) (Template, error) {
	if fmt.Sprintf("%x", sha256.Sum256(f.Raw)) != f.SHA256 {
		return Template{}, errors.New("gallery template hash mismatch")
	}
	t, err := ParseTemplate(f.Raw)
	if err != nil {
		return Template{}, err
	}
	if t.ID != id || t.Version != f.Version {
		return Template{}, errors.New("gallery template identity mismatch")
	}
	return t, nil
}

type GallerySource interface {
	GalleryTemplate(context.Context, string, *sql.Tx) (GalleryFile, error)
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
	file, err := s.gallery.GalleryTemplate(ctx, id, nil)
	if errors.Is(err, ErrGalleryNotFound) || (err == nil && file.Source == "") {
		return App{}, &statusError{http.StatusNotFound, apierr.CodeAppGalleryNotFound, "no such gallery app", nil}
	}
	if err != nil {
		return App{}, err
	}
	t, err := file.checked(id)
	if err != nil {
		return App{}, err
	}
	return s.installTemplate(ctx, sp, a, t, in, &file, nil)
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

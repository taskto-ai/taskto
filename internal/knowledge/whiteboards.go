package knowledge

import (
	"github.com/go-git/go-git/v5/plumbing"

	"taskto.ai/taskto/internal/whiteboard/shapes"
)

func (r *repo) keepWhiteboard(path string, blob plumbing.Hash, movedFrom string) error {
	if r.whiteboards == nil || !shapes.IsPath(path) || blob.IsZero() {
		return nil
	}
	if !shapes.IsPath(movedFrom) {
		movedFrom = ""
	}
	content, err := r.blobBytes(blob)
	if err != nil {
		return err
	}
	return r.whiteboards.KeepImages(r.space, path, blob.String(), content, movedFrom)
}

func (r *repo) keepWhiteboards(edits []edit) error {
	for _, e := range edits {
		if err := r.keepWhiteboard(e.name, e.hash, e.from); err != nil {
			return err
		}
	}
	return nil
}

func (r *repo) forgetWhiteboards(paths []string) error {
	for _, path := range paths {
		if r.whiteboards == nil || !shapes.IsPath(path) {
			continue
		}
		head, err := r.head()
		if err != nil {
			return err
		}
		blob, err := r.blobAt(head, path)
		if err != nil {
			return err
		}
		var content []byte
		if !blob.IsZero() {
			if content, err = r.blobBytes(blob); err != nil {
				return err
			}
		}
		if err := r.whiteboards.ForgetImages(r.space, path, content); err != nil {
			return err
		}
	}
	return nil
}

package knowledge

import (
	"context"
	"fmt"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
)

type FolderDeletionPreview struct {
	Version     string `json:"version"`
	Count       int    `json:"count"`
	Unversioned int    `json:"unversioned"`
}

func folderContents(ctx context.Context, r *repo, sp access.Space, name string) (FolderDeletionPreview, []edit, error) {
	if err := ctx.Err(); err != nil {
		return FolderDeletionPreview{}, nil, err
	}
	head, err := r.head()
	if err != nil {
		return FolderDeletionPreview{}, nil, err
	}
	cur, err := r.entryAt(head, name)
	if err != nil {
		return FolderDeletionPreview{}, nil, err
	}
	if cur.Mode != filemode.Dir {
		return FolderDeletionPreview{}, nil, fmt.Errorf("%w: %s is not a folder", ErrInvalid, name)
	}
	preview := FolderDeletionPreview{Version: head.Hash.String()}
	personal := IsPersonalFile(sp, name)
	var edits []edit
	err = r.walk(cur.Hash, name, func(path string, entry object.TreeEntry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.isHidden(path) {
			return hiddenWrite(path, "")
		}
		if IsPersonalFile(sp, path) != personal {
			return fmt.Errorf("%w: folder crosses the Files & Docs and My files boundary", ErrInvalid)
		}
		_, ptr, err := r.describe(path, entry.Hash)
		if err != nil {
			return err
		}
		preview.Count++
		if ptr != nil {
			preview.Unversioned++
		}
		edits = append(edits, edit{name: path})
		return nil
	})
	return preview, edits, err
}

func (s *Store) PreviewFolderDeletion(ctx context.Context, sp access.Space, name string) (FolderDeletionPreview, error) {
	if err := checkPath(name); err != nil {
		return FolderDeletionPreview{}, err
	}
	var preview FolderDeletionPreview
	err := s.read(ctx, sp, func(r *repo) error {
		r.hide(ctx)
		var err error
		preview, _, err = folderContents(ctx, r, sp, name)
		return err
	})
	return preview, err
}

func (s *Store) DeleteFolder(ctx context.Context, sp access.Space, name, version string, by Author) (Result, error) {
	if err := s.checkWrite(sp, name, nil, by, ""); err != nil {
		return Result{}, err
	}
	if version == "" {
		return Result{}, fmt.Errorf("%w: folder version required", ErrInvalid)
	}
	if err := checkVersion(version); err != nil {
		return Result{}, err
	}
	var result Result
	err := s.write(ctx, sp, -1, false, func(r *repo) error {
		r.hide(ctx)
		preview, edits, err := folderContents(ctx, r, sp, name)
		if err != nil {
			return err
		}
		if preview.Version != version {
			return errorf(apierr.CodeDocChanged, pathParams(name), "%w: folder changed", ErrConflict)
		}
		if preview.Unversioned > 0 {
			if err := r.refuseIfHeld(name); err != nil {
				return err
			}
		}
		if s.removedBatch == nil {
			return fmt.Errorf("%w: folder removal log unavailable", ErrInvalid)
		}
		paths := make([]string, len(edits))
		for i, e := range edits {
			paths[i] = e.name
		}
		if err := s.removedBatch(sp, paths); err != nil {
			return err
		}
		head, err := r.head()
		if err != nil {
			return err
		}
		result.Commit, err = r.change(head, edits, by, "Delete "+name)
		if err == nil {
			s.markDrop(sp, name, nil)
			r.collect = preview.Unversioned > 0
		}
		return err
	})
	return result, err
}

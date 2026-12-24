package whiteboard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/retention"
)

var imageName = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (s *Service) sweepFolders(ctx context.Context, broken time.Time) error {
	spaces, err := s.sweptSpaces(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, sp := range spaces {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		if err := s.sweepFolder(ctx, sp, broken); err != nil && !errors.Is(err, access.ErrNotFound) {
			errs = append(errs, fmt.Errorf("images of space %d: %w", sp.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) sweptSpaces(ctx context.Context) ([]access.Space, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, workspace_id, generation FROM spaces WHERE archived_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []access.Space
	for rows.Next() {
		sp := access.Space{Access: access.Read}
		if err := rows.Scan(&sp.ID, &sp.WorkspaceID, &sp.Generation); err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

func (s *Service) sweepFolder(ctx context.Context, sp access.Space, broken time.Time) error {
	images, parts, err := s.strayFiles(ctx, sp)
	if err != nil || len(images)+len(parts) == 0 {
		return err
	}
	if stays, err := s.spaceStays(ctx, sp); err != nil || stays {
		return err
	}
	for _, id := range parts {
		if err := s.removeStray(ctx, sp, id, partOfImage, broken); err != nil {
			return err
		}
	}
	if len(images) == 0 {
		return nil
	}
	named, err := s.namesOf(ctx, sp, images)
	if err != nil {
		return err
	}
	for _, id := range images {
		picture, err := s.adoptStray(ctx, sp, id, named[id])
		if err != nil {
			return err
		}
		if picture || len(named[id].shown)+len(named[id].kept) > 0 {
			continue
		}
		if err := s.removeStray(ctx, sp, id, "", broken); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) strayFiles(ctx context.Context, sp access.Space) (images, parts []string, err error) {
	root, done, err := s.imageRoot(ctx, sp)
	if err != nil {
		return nil, nil, err
	}
	files, err := fs.ReadDir(root.FS(), imagesDir)
	done()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil || len(files) == 0 {
		return nil, nil, err
	}
	known, err := s.knownImages(ctx, sp)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range files {
		id, part := strings.CutSuffix(f.Name(), partOfImage)
		switch {
		case !imageName.MatchString(id) || f.IsDir():
		case part:
			parts = append(parts, id)
		case !known[id]:
			images = append(images, id)
		}
	}
	return images, parts, nil
}

func (s *Service) knownImages(ctx context.Context, sp access.Space) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM whiteboard_images WHERE space_id = ?`, sp.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	known := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		known[id] = true
	}
	return known, rows.Err()
}

func (s *Service) spaceStays(ctx context.Context, sp access.Space) (bool, error) {
	var there bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM spaces WHERE id = ? AND generation = ? AND archived_at IS NULL)`,
		sp.ID, sp.Generation).Scan(&there); err != nil || !there {
		return true, err
	}
	return retention.SpaceIsHeld(ctx, s.db, sp.ID, sp.Generation)
}

func (s *Service) namesOf(ctx context.Context, sp access.Space, ids []string) (map[string]naming, error) {
	versions, err := s.kb.WhiteboardsNaming(ctx, sp, ids)
	if err != nil {
		return nil, err
	}
	out := map[string]naming{}
	for _, id := range ids {
		logs, err := s.logsNaming(ctx, sp, id)
		if err != nil {
			return nil, err
		}
		out[id] = naming{shown: logs, kept: versions[id]}
	}
	return out, nil
}

func (s *Service) logsNaming(ctx context.Context, sp access.Space, id string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT w.path FROM whiteboards w JOIN whiteboard_ops o ON o.board_id = w.id
		WHERE w.space_id = ? AND w.generation = ? AND instr(o.ops, ?) > 0`, sp.ID, sp.Generation, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, rows.Err()
}

func (s *Service) adoptStray(ctx context.Context, sp access.Space, id string, by naming) (bool, error) {
	defer s.lockImage(sp.ID, id)()
	root, done, err := s.imageRoot(ctx, sp)
	if err != nil {
		return false, err
	}
	defer done()
	return s.adoptFile(ctx, root, sp, id, by)
}

func (s *Service) removeStray(ctx context.Context, sp access.Space, id, suffix string, before time.Time) error {
	defer s.lockImage(sp.ID, id)()
	root, done, err := s.imageRoot(ctx, sp)
	if err != nil {
		return err
	}
	defer done()
	if stays, err := s.spaceStays(ctx, sp); err != nil || stays {
		return err
	}
	name := imageFile(id) + suffix
	file, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !file.ModTime().Before(before)) {
		return nil
	}
	if err != nil {
		return err
	}
	return root.Remove(name)
}

type ImageCheck struct{ Images, Missing, WrongSize, Unneeded int64 }

func CheckImages(ctx context.Context, db *sql.DB, dataDir string) (ImageCheck, error) {
	rows, err := db.QueryContext(ctx, `SELECT i.space_id, s.workspace_id, i.generation, i.id, i.size, `+unusedSQL+`
		FROM whiteboard_images i JOIN spaces s ON s.id = i.space_id WHERE i.state = 'ready' ORDER BY i.space_id`, "", stamp(time.Now().Add(-UnusedImageAge)))
	if err != nil {
		return ImageCheck{}, err
	}
	defer rows.Close()
	var c ImageCheck
	var root *os.Root
	defer func() {
		if root != nil {
			_ = root.Close()
		}
	}()
	open := access.Space{}
	for rows.Next() {
		var sp access.Space
		var id string
		var size int64
		var unused bool
		if err := rows.Scan(&sp.ID, &sp.WorkspaceID, &sp.Generation, &id, &size, &unused); err != nil {
			return c, err
		}
		if sp != open {
			if root != nil {
				_ = root.Close()
			}
			if root, err = os.OpenRoot(sp.Dir(dataDir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return c, err
			}
			open = sp
		}
		c.Images++
		there, err := fileSize(root, id)
		switch {
		case err != nil:
			return c, err
		case there == size:
		case there >= 0:
			c.WrongSize++
		case unused:
			c.Unneeded++
		default:
			c.Missing++
		}
	}
	return c, rows.Err()
}

func fileSize(root *os.Root, id string) (int64, error) {
	if root == nil {
		return -1, nil
	}
	file, err := root.Lstat(imageFile(id))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return -1, nil
	case err != nil:
		return -1, err
	case !file.Mode().IsRegular():
		return -1, nil
	}
	return file.Size(), nil
}

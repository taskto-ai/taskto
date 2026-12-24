package whiteboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/picture"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/retention"
	"taskto.ai/taskto/internal/whiteboard/scene"
)

const (
	MaxImageBytes      = 10 << 20
	MaxImages          = 100
	MaxBoardImageBytes = 100 << 20
	MaxBoardPixels     = 200_000_000
	MaxImageSide       = 16_384

	UnusedImageAge = 7 * 24 * time.Hour
	brokenImageAge = 24 * time.Hour

	imagesDir       = access.ManagedDir + "/whiteboard-images"
	uploadsAtOnce   = 4
	imageRate       = 120
	imageWindow     = time.Minute
	imageHookWait   = 30 * time.Second
	imageWait       = 20 * time.Second
	partOfImage     = ".tmp"
	sweepAtOnce     = 500
	imageStampStyle = "2006-01-02T15:04:05.000Z"
)

var errNoImage = apierr.New(http.StatusNotFound, apierr.CodeWhiteboardImageMissing, "this whiteboard has no such image")

type Image struct {
	ID          string `json:"id"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
}

type ImageFile struct {
	*os.File
	Image
	Sum     string
	Created time.Time
}

type imageRow struct {
	Image
	state string
	kept  bool
	sum   string
	at    string
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func stamp(t time.Time) string { return t.UTC().Format(imageStampStyle) }

func imageFile(id string) string { return imagesDir + "/" + id }

func (s *Service) lockImage(space int64, id string) func() {
	h := fnv.New32a()
	_, _ = fmt.Fprintf(h, "%d/%s", space, id)
	mu := &s.imageLocks[h.Sum32()%uint32(len(s.imageLocks))]
	mu.Lock()
	return mu.Unlock
}

func (s *Service) imageRoot(ctx context.Context, sp access.Space) (*os.Root, func(), error) {
	release, err := s.kb.HoldSpace(ctx, sp)
	if err != nil {
		return nil, nil, err
	}
	root, err := access.OpenRoot(s.opts.DataDir, sp)
	if err != nil {
		release()
		return nil, nil, err
	}
	return root, func() { _ = root.Close(); release() }, nil
}

func (s *Service) admitUpload(user int64) (func(), error) {
	slow := apierr.New(http.StatusTooManyRequests, apierr.CodeWhiteboardImagesTooQuick, "too many images at once: slow down")
	if ok, _ := s.uploads.Take(fmt.Sprint(user)); !ok {
		return nil, slow
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.uploading[user] >= uploadsAtOnce {
		return nil, slow
	}
	s.uploading[user]++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.uploading[user]--; s.uploading[user] == 0 {
			delete(s.uploading, user)
		}
	}, nil
}

func imageType() error {
	return apierr.New(http.StatusUnsupportedMediaType, apierr.CodeWhiteboardImageType, "an image is a PNG, JPEG, WebP or GIF")
}

func imagePixels(format string) error {
	return apierr.New(http.StatusRequestEntityTooLarge, apierr.CodeWhiteboardImagePixels, "the image has too many pixels",
		apierr.Params{"max_megapixels": picture.MaxPixels[format] / 1_000_000, "max_side": MaxImageSide})
}

func imageTooLarge() error {
	return apierr.New(http.StatusRequestEntityTooLarge, apierr.CodeWhiteboardImageTooLarge,
		fmt.Sprintf("an image is at most %d bytes", MaxImageBytes), apierr.Params{"max_mib": MaxImageBytes >> 20})
}

type line struct {
	first   chan struct{}
	waiting int
}

func (s *Service) takeTurn(ctx context.Context, user int64) (func(), error) {
	s.mu.Lock()
	own := s.lines[user]
	if own == nil {
		own = &line{first: make(chan struct{}, 1)}
		s.lines[user] = own
	}
	own.waiting++
	s.mu.Unlock()
	var taken []chan struct{}
	done := func() {
		for _, gate := range slices.Backward(taken) {
			<-gate
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if own.waiting--; own.waiting == 0 {
			delete(s.lines, user)
		}
	}
	bounded, cancel := context.WithTimeout(ctx, s.opts.ImageWait)
	defer cancel()
	for _, gate := range []chan struct{}{own.first, s.decoding} {
		select {
		case gate <- struct{}{}:
			taken = append(taken, gate)
		case <-bounded.Done():
			done()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, apierr.New(http.StatusServiceUnavailable, apierr.CodeBusyRetry, "the server is busy with other images: try again in a moment")
		}
	}
	return done, nil
}

func (s *Service) clean(ctx context.Context, user int64, data []byte) (picture.Info, []byte, error) {
	done, err := s.takeTurn(ctx, user)
	if err != nil {
		return picture.Info{}, nil, err
	}
	defer done()
	info, err := picture.Inspect(data)
	if size := (*picture.SizeError)(nil); errors.As(err, &size) {
		return info, nil, imagePixels(info.Format)
	}
	if err != nil {
		return info, nil, imageType()
	}
	if max(info.Width, info.Height) > MaxImageSide {
		return info, nil, imagePixels(info.Format)
	}
	stored, err := picture.Strip(data, info.Format)
	if err != nil {
		return info, nil, imageType()
	}
	if again, err := picture.Inspect(stored); err != nil || again != info {
		return info, nil, imageType()
	}
	if info.Format != "webp" {
		if _, _, err := image.Decode(bytes.NewReader(stored)); err != nil {
			return info, nil, imageType()
		}
	}
	return info, stored, nil
}

func (s *Service) mayWrite(ctx context.Context, tx *sql.Tx, user int64, sp access.Space, path string) error {
	now, err := s.checker.CheckTx(ctx, tx, user, sp.ID)
	switch {
	case err != nil:
		return err
	case now.Generation != sp.Generation:
		return access.ErrNotFound
	case !now.Access.Allows(access.Write):
		return apierr.New(http.StatusForbidden, apierr.CodeSpaceReadOnly, knowledge.ErrReadOnly.Error())
	}
	return boardThere(ctx, tx, sp, path)
}

func boardThere(ctx context.Context, q queryer, sp access.Space, path string) error {
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM whiteboards WHERE space_id = ? AND generation = ? AND path = ? AND version <> ''`,
		sp.ID, sp.Generation, path).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return errGone
	}
	return err
}

func (s *Service) SaveImage(ctx context.Context, user int64, sp access.Space, path, id string, data []byte) (Image, error) {
	if s.opts.DataDir == "" {
		return Image{}, errors.New("whiteboard: images need a data directory")
	}
	b, err := s.board(ctx, sp, path)
	if err != nil {
		return Image{}, err
	}
	b.mu.Lock()
	held := b.state.Images()
	b.mu.Unlock()
	if len(held) >= MaxImages && !slices.Contains(held, id) {
		return Image{}, imagesLimit()
	}
	info, stored, err := s.clean(ctx, user, data)
	if err != nil {
		return Image{}, err
	}
	digest := sha256.Sum256(stored)
	row := imageRow{Image: Image{ID: id, ContentType: info.ContentType, Size: int64(len(stored)), Width: info.Width, Height: info.Height},
		state: "ready", sum: hex.EncodeToString(digest[:])}
	defer s.lockImage(sp.ID, id)()
	there, err := s.claimImage(ctx, user, sp, path, row)
	if err != nil {
		return Image{}, err
	}
	if there {
		return row.Image, s.repairImage(ctx, sp, row, stored)
	}
	if err := s.writeImage(ctx, sp, id, stored); err != nil {
		return Image{}, errors.Join(err, s.dropImage(context.WithoutCancel(ctx), sp, id))
	}
	if s.opts.AfterImageWrite != nil {
		s.opts.AfterImageWrite(id)
	}
	if err := s.publishImage(ctx, user, sp, path, id); err != nil {
		return Image{}, errors.Join(err, s.dropImage(context.WithoutCancel(ctx), sp, id))
	}
	return row.Image, nil
}

func (s *Service) claimImage(ctx context.Context, user int64, sp access.Space, path string, row imageRow) (there bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.mayWrite(ctx, tx, user, sp, path); err != nil {
		return false, err
	}
	var state, sum string
	var linked bool
	err = tx.QueryRowContext(ctx, `SELECT state, sha256, EXISTS (SELECT 1 FROM whiteboard_image_links l
		WHERE l.space_id = i.space_id AND l.image_id = i.id AND l.path = ?)
		FROM whiteboard_images i WHERE space_id = ? AND id = ?`, path, sp.ID, row.ID).Scan(&state, &sum, &linked)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return false, err
	case state == "ready" && linked && sum == row.sum:
		return true, nil
	case state == "ready":
		return false, apierr.New(http.StatusConflict, apierr.CodeWhiteboardImageConflict, "this id is of another image")
	default:
		if _, err := tx.ExecContext(ctx, `DELETE FROM whiteboard_images WHERE space_id = ? AND id = ?`, sp.ID, row.ID); err != nil {
			return false, err
		}
	}
	var reserved *quota.Reservation
	if s.opts.Quota != nil {
		if reserved, err = s.opts.Quota.Reserve(ctx, tx, sp, row.Size); err != nil {
			return false, err
		}
		defer reserved.Release()
	}
	if err := insertImage(ctx, tx, sp, row, "writing", s.opts.Now()); err != nil {
		return false, err
	}
	return false, s.opts.Quota.Commit(tx, []*quota.Reservation{reserved})
}

func insertImage(ctx context.Context, q queryer, sp access.Space, row imageRow, state string, now time.Time) error {
	_, err := q.ExecContext(ctx, `INSERT INTO whiteboard_images (space_id, generation, id, state, content_type, size, width, height, sha256, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, sp.ID, sp.Generation, row.ID, state, row.ContentType, row.Size, row.Width, row.Height, row.sum, stamp(now))
	return err
}

func (s *Service) writeImage(ctx context.Context, sp access.Space, id string, data []byte) error {
	root, done, err := s.imageRoot(ctx, sp)
	if err != nil {
		return err
	}
	defer done()
	if err := root.MkdirAll(imagesDir, 0o700); err != nil {
		return err
	}
	tmp := imageFile(id) + partOfImage
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(err, root.Remove(tmp))
	}
	return root.Rename(tmp, imageFile(id))
}

func (s *Service) repairImage(ctx context.Context, sp access.Space, row imageRow, data []byte) error {
	root, done, err := s.imageRoot(ctx, sp)
	if err != nil {
		return err
	}
	kept, err := root.Stat(imageFile(row.ID))
	done()
	if err == nil && kept.Size() == row.Size {
		return nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return s.writeImage(ctx, sp, row.ID, data)
}

func (s *Service) publishImage(ctx context.Context, user int64, sp access.Space, path, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.mayWrite(ctx, tx, user, sp, path); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE whiteboard_images SET state = 'ready' WHERE space_id = ? AND id = ?`, sp.ID, id); err != nil {
		return err
	}
	if err := linkImages(ctx, tx, sp, path, []string{id}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) dropImage(ctx context.Context, sp access.Space, id string) error {
	root, done, err := s.imageRoot(ctx, sp)
	if errors.Is(err, access.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	defer done()
	for _, name := range []string{imageFile(id) + partOfImage, imageFile(id)} {
		if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM whiteboard_images WHERE space_id = ? AND generation = ? AND id = ? AND state <> 'ready'`,
		sp.ID, sp.Generation, id)
	return err
}

func (s *Service) OpenImage(ctx context.Context, sp access.Space, path, id string) (*ImageFile, error) {
	if err := boardThere(ctx, s.db, sp, path); err != nil {
		return nil, err
	}
	return s.openImage(ctx, sp, path, id)
}

func (s *Service) openImage(ctx context.Context, sp access.Space, path, id string) (*ImageFile, error) {
	rows, err := boardImages(ctx, s.db, sp, path, []string{id})
	if err != nil {
		return nil, err
	}
	row, found := rows[id]
	if !found {
		return nil, errNoImage
	}
	root, done, err := s.imageRoot(ctx, sp)
	if err != nil {
		return nil, err
	}
	defer done()
	f, err := root.Open(imageFile(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoImage
	}
	if err != nil {
		return nil, err
	}
	created, err := time.Parse(imageStampStyle, row.at)
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return &ImageFile{File: f, Image: row.Image, Sum: row.sum, Created: created}, nil
}

func boardImages(ctx context.Context, q queryer, sp access.Space, path string, ids []string) (map[string]imageRow, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, `SELECT i.id, i.content_type, i.size, i.width, i.height, i.sha256, l.kept, i.created_at
		FROM whiteboard_image_links l JOIN whiteboard_images i ON i.space_id = l.space_id AND i.id = l.image_id
		WHERE l.space_id = ? AND l.path = ? AND i.generation = ? AND i.state = 'ready' AND l.image_id IN (SELECT value FROM json_each(?))`,
		sp.ID, path, sp.Generation, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]imageRow, len(ids))
	for rows.Next() {
		r := imageRow{state: "ready"}
		if err := rows.Scan(&r.ID, &r.ContentType, &r.Size, &r.Width, &r.Height, &r.sum, &r.kept, &r.at); err != nil {
			return nil, err
		}
		out[r.ID] = r
	}
	return out, rows.Err()
}

func linkImages(ctx context.Context, q queryer, sp access.Space, path string, ids []string) error {
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT OR IGNORE INTO whiteboard_image_links (space_id, path, image_id)
		SELECT space_id, ?, id FROM whiteboard_images WHERE space_id = ? AND generation = ? AND state = 'ready' AND id IN (SELECT value FROM json_each(?))`,
		path, sp.ID, sp.Generation, string(list))
	return err
}

func imagesLimit() error {
	return apierr.New(http.StatusRequestEntityTooLarge, apierr.CodeWhiteboardImagesLimit, "the whiteboard would be over its limits of images",
		apierr.Params{"max": MaxImages, "max_mib": MaxBoardImageBytes >> 20, "max_megapixels": MaxBoardPixels / 1_000_000})
}

func missing(ids []string, have map[string]imageRow) []string {
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { _, found := have[id]; return found })
}

func checkImages(ids []string, have map[string]imageRow) error {
	if len(missing(ids, have)) > 0 {
		return apierr.New(http.StatusConflict, apierr.CodeWhiteboardImageMissing, "an image isn't one of this whiteboard's: upload it to the whiteboard first")
	}
	return withinLimits(ids, have)
}

func withinLimits(ids []string, have map[string]imageRow) error {
	size, pixels := int64(0), int64(0)
	for _, r := range have {
		size += r.Size
		pixels += int64(r.Width) * int64(r.Height)
	}
	if len(ids) > MaxImages || size > MaxBoardImageBytes || pixels > MaxBoardPixels {
		return imagesLimit()
	}
	return nil
}

func (b *board) admitImages(ctx context.Context, tx *sql.Tx, next scene.Scene) error {
	before, after := b.state.Images(), next.Images()
	added := slices.DeleteFunc(slices.Clone(after), func(id string) bool { return slices.Contains(before, id) })
	if len(added) == 0 {
		return nil
	}
	have, err := boardImages(ctx, tx, b.sp, b.key.path, after)
	if err != nil {
		return err
	}
	if len(missing(added, have)) > 0 {
		return checkImages(added, have)
	}
	return withinLimits(after, have)
}

func (s *Service) KeepImages(sp access.Space, path, version string, content []byte, movedFrom string) error {
	ctx, cancel := context.WithTimeout(context.Background(), imageHookWait)
	defer cancel()
	if movedFrom != "" {
		if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO whiteboard_image_links (space_id, path, image_id)
			SELECT space_id, ?, image_id FROM whiteboard_image_links WHERE space_id = ? AND path = ?`, path, sp.ID, movedFrom); err != nil {
			return err
		}
	}
	state, err := scene.Parse(content)
	if err != nil {
		return nil
	}
	ids := state.Images()
	if len(ids) == 0 {
		return nil
	}
	have, err := boardImages(ctx, s.db, sp, path, ids)
	if err != nil {
		return err
	}
	b := s.cached(key{sp.ID, sp.Generation, path})
	own := b != nil && b.writing.Load() != nil && *b.writing.Load() == version
	if lost := missing(ids, have); len(lost) > 0 {
		root, err := access.OpenRoot(s.opts.DataDir, sp)
		if err != nil {
			return err
		}
		defer root.Close()
		if err := s.adoptFiles(ctx, root, sp, path, lost); err != nil {
			return err
		}
		if have, err = boardImages(ctx, s.db, sp, path, ids); err != nil {
			return err
		}
	}
	if !own && movedFrom == "" {
		if err := checkImages(ids, have); err != nil {
			return err
		}
	}
	return keep(ctx, s.db, sp, path, ids, have)
}

func keep(ctx context.Context, q queryer, sp access.Space, path string, ids []string, have map[string]imageRow) error {
	if !slices.ContainsFunc(ids, func(id string) bool { r, found := have[id]; return found && !r.kept }) {
		return nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `UPDATE whiteboard_image_links SET kept = 1
		WHERE space_id = ? AND path = ? AND kept = 0 AND image_id IN (SELECT value FROM json_each(?))`, sp.ID, path, string(list))
	return err
}

func (s *Service) ForgetImages(sp access.Space, path string, content []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), imageHookWait)
	defer cancel()
	ids := []string{}
	if state, err := scene.Parse(content); err == nil {
		ids = append(ids, state.Images()...)
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE whiteboard_image_links SET kept = 0
		WHERE space_id = ? AND path = ? AND kept = 1 AND image_id NOT IN (SELECT value FROM json_each(?))`, sp.ID, path, string(list))
	return err
}

func (s *Service) settleImages(ctx context.Context, sp access.Space, path string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	have, err := boardImages(ctx, s.db, sp, path, ids)
	if err != nil {
		return err
	}
	if len(missing(ids, have)) > 0 {
		if err := linkImages(ctx, s.db, sp, path, ids); err != nil {
			return err
		}
		if have, err = boardImages(ctx, s.db, sp, path, ids); err != nil {
			return err
		}
	}
	if lost := missing(ids, have); len(lost) > 0 {
		root, done, err := s.imageRoot(ctx, sp)
		if err != nil {
			return err
		}
		err = s.adoptFiles(ctx, root, sp, path, lost)
		done()
		if err != nil {
			return err
		}
		if have, err = boardImages(ctx, s.db, sp, path, ids); err != nil {
			return err
		}
	}
	return keep(ctx, s.db, sp, path, ids, have)
}

func (s *Service) adoptFiles(ctx context.Context, root *os.Root, sp access.Space, path string, ids []string) error {
	for _, id := range ids {
		if _, err := s.adoptFile(ctx, root, sp, id, naming{shown: []string{path}}); err != nil {
			return err
		}
	}
	return nil
}

type naming struct{ shown, kept []string }

func (s *Service) adoptFile(ctx context.Context, root *os.Root, sp access.Space, id string, by naming) (picture bool, err error) {
	row, err := readImage(root, id)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if errors.Is(err, errNotImage) {
		slog.Warn("whiteboard: a file among the images isn't one", "space", sp.ID)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var known bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM whiteboard_images WHERE space_id = ? AND id = ?)`, sp.ID, id).Scan(&known); err != nil || known {
		return true, err
	}
	if err := insertImage(ctx, tx, sp, row, "ready", s.opts.Now()); err != nil {
		return false, err
	}
	for _, path := range slices.Concat(by.shown, by.kept) {
		if err := linkImages(ctx, tx, sp, path, []string{id}); err != nil {
			return false, err
		}
	}
	for _, path := range by.kept {
		if err := keep(ctx, tx, sp, path, []string{id}, map[string]imageRow{id: row}); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

var errNotImage = errors.New("not an image")

func readImage(root *os.Root, id string) (imageRow, error) {
	kept, err := root.Stat(imageFile(id))
	if err != nil {
		return imageRow{}, err
	}
	if !kept.Mode().IsRegular() || kept.Size() > MaxImageBytes {
		return imageRow{}, errNotImage
	}
	data, err := root.ReadFile(imageFile(id))
	if err != nil {
		return imageRow{}, err
	}
	info, err := picture.Inspect(data)
	if err != nil {
		return imageRow{}, errNotImage
	}
	digest := sha256.Sum256(data)
	return imageRow{Image: Image{ID: id, ContentType: info.ContentType, Size: int64(len(data)), Width: info.Width, Height: info.Height}, sum: hex.EncodeToString(digest[:])}, nil
}

type unusedImage struct {
	sp access.Space
	id string
}

const unusedSQL = `(i.state = 'removing' OR (i.state = 'writing' AND i.created_at < ?) OR (i.state = 'ready' AND i.created_at < ?
	AND NOT EXISTS (SELECT 1 FROM whiteboard_image_links k WHERE k.space_id = i.space_id AND k.image_id = i.id AND k.kept = 1)
	AND NOT EXISTS (SELECT 1 FROM whiteboard_image_links l JOIN whiteboards w ON w.space_id = l.space_id AND w.path = l.path
		JOIN whiteboard_ops o ON o.board_id = w.id WHERE l.space_id = i.space_id AND l.image_id = i.id AND instr(o.ops, i.id) > 0)))`

func (s *Service) SweepImages(ctx context.Context) error {
	now := s.opts.Now()
	broken, unused := stamp(now.Add(-brokenImageAge)), stamp(now.Add(-UnusedImageAge))
	var last unusedImage
	errs := []error{s.sweepFolders(ctx, now.Add(-brokenImageAge))}
	for {
		due, err := s.dueImages(ctx, last, broken, unused)
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		for _, u := range due {
			if err := ctx.Err(); err != nil {
				return errors.Join(append(errs, err)...)
			}
			if err := s.sweepImage(ctx, u, broken, unused); err != nil {
				errs = append(errs, fmt.Errorf("image of space %d: %w", u.sp.ID, err))
			}
			last = u
		}
		if len(due) < sweepAtOnce {
			return errors.Join(errs...)
		}
	}
}

func (s *Service) dueImages(ctx context.Context, after unusedImage, broken, unused string) ([]unusedImage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.space_id, s.workspace_id, i.generation, i.id
		FROM whiteboard_images i JOIN spaces s ON s.id = i.space_id AND s.generation = i.generation
		WHERE s.archived_at IS NULL AND (i.space_id, i.id) > (?, ?) AND `+unusedSQL+`
		ORDER BY i.space_id, i.id LIMIT ?`, after.sp.ID, after.id, broken, unused, sweepAtOnce)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var due []unusedImage
	for rows.Next() {
		var u unusedImage
		if err := rows.Scan(&u.sp.ID, &u.sp.WorkspaceID, &u.sp.Generation, &u.id); err != nil {
			return nil, err
		}
		due = append(due, u)
	}
	return due, rows.Err()
}

func (s *Service) sweepImage(ctx context.Context, u unusedImage, broken, unused string) error {
	defer s.lockImage(u.sp.ID, u.id)()
	watched, err := s.imageWatched(ctx, u)
	if err != nil || watched {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if held, err := retention.SpaceIsHeld(ctx, tx, u.sp.ID, u.sp.Generation); err != nil || held {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE whiteboard_images AS i SET state = 'removing'
		WHERE i.space_id = ? AND i.generation = ? AND i.id = ? AND `+unusedSQL, u.sp.ID, u.sp.Generation, u.id, broken, unused)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.dropImage(ctx, u.sp, u.id)
}

func (s *Service) imageWatched(ctx context.Context, u unusedImage) (bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT w.id FROM whiteboard_image_links l JOIN whiteboards w ON w.space_id = l.space_id AND w.path = l.path
		WHERE l.space_id = ? AND l.image_id = ? AND w.generation = ?`, u.sp.ID, u.id, u.sp.Generation)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	watched := false
	for rows.Next() {
		b := &board{key: key{space: u.sp.ID, generation: u.sp.Generation}}
		if err := rows.Scan(&b.id); err != nil {
			return false, err
		}
		watched = watched || s.hub.Watched(b.topic())
	}
	return watched, rows.Err()
}

func (s *Service) MaintainImages(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := s.SweepImages(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("whiteboard: removing images no board needs", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) SettleBoard(ctx context.Context, sp access.Space, path, base string) string {
	s.mu.Lock()
	var open []*board
	for k, b := range s.open {
		if k.space == sp.ID && k.generation == sp.Generation && (k.path == path || within(k.path, path)) {
			open = append(open, b)
		}
	}
	s.mu.Unlock()
	for _, b := range open {
		b.mu.Lock()
		before := b.version
		b.mu.Unlock()
		s.flush(ctx, b)
		b.mu.Lock()
		if b.key.path == path && base == before && b.saved != "" {
			base = b.saved
		}
		b.mu.Unlock()
	}
	return base
}

func within(path, folder string) bool {
	return len(path) > len(folder) && path[:len(folder)] == folder && path[len(folder)] == '/'
}

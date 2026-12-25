package nodefolders

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

const (
	MaxOpenUploads   = 8
	UploadLifetime   = 24 * time.Hour
	MaxUploadSize    = cliworker.DefaultMaxUpload
	MaxStagingBytes  = cliworker.DefaultMaxStaging
	partSuffix       = ".part"
	metaSuffix       = ".json"
	doneSuffix       = ".done"
	readySuffix      = ".ready"
	areaFile         = ReservedDir + "/area"
	tempPrefix       = ".taskto-"
	tempSuffix       = ".tmp"
	abortMemory      = 10 * time.Minute
	maxAborts        = 4096
	uploadMaxMeta    = 4 << 10
	uploadDirMode    = 0o700
	uploadFileMode   = 0o600
	placedFileMode   = 0o644
	placedFolderMode = 0o755
)

type UploadSpec struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Overwrite bool   `json:"overwrite"`
}

type UploadState struct {
	ID     string `json:"id"`
	Offset int64  `json:"offset"`
}

type UploadProgress struct {
	Offset int64 `json:"offset"`
}

func (s UploadSpec) check(root *os.Root) (string, error) {
	rel, err := Resolve(root, s.Path)
	if err != nil || rel == "." {
		return "", ErrInvalid
	}
	if !ValidSHA256(s.SHA256) || s.Size < 0 {
		return "", ErrInvalid
	}
	if s.Size > MaxUploadSize {
		return "", ErrTooLarge
	}
	return rel, nil
}

func uploadID(folder string, s UploadSpec) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%d\x00%s\x00%t", folder, s.Path, s.Size, s.SHA256, s.Overwrite))
	return hex.EncodeToString(sum[:16])
}

type heldUpload struct {
	UploadSpec
	Area string `json:"area"`
}

type Uploads struct {
	mu    sync.Mutex
	locks map[string]*uploadLock
	seen  map[string]fs.FileInfo
	gone  map[string]time.Time
	now   func() time.Time
}

type uploadLock struct {
	sync.Mutex
	refs int
}

func NewUploads() *Uploads {
	return &Uploads{locks: map[string]*uploadLock{}, seen: map[string]fs.FileInfo{}, gone: map[string]time.Time{}, now: time.Now}
}

func (u *Uploads) Abort(attempt string) error {
	if !cliworker.ValidUploadID(attempt) {
		return ErrInvalid
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	now := u.now()
	for key, at := range u.gone {
		if now.Sub(at) > abortMemory {
			delete(u.gone, key)
		}
	}
	if len(u.gone) >= maxAborts {
		return ErrBusy
	}
	u.gone[attempt] = now
	return nil
}

func (u *Uploads) aborted(attempt string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	at, ok := u.gone[attempt]
	return ok && u.now().Sub(at) <= abortMemory
}

func (u *Uploads) remember(id string, info fs.FileInfo) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.seen[id] = info
}

func (u *Uploads) area(root *os.Root, id string) (string, error) {
	token, err := readArea(root)
	if errors.Is(err, errNoArea) {
		return "", ErrUploadMissing
	}
	if err != nil {
		return "", err
	}
	u.mu.Lock()
	want, ok := u.seen[id]
	u.mu.Unlock()
	if ok {
		if now, err := root.Lstat(ReservedDir); err != nil || !os.SameFile(now, want) {
			return "", ErrStagingForeign
		}
	}
	return token, nil
}

func (u *Uploads) lock(id string) func() {
	u.mu.Lock()
	l := u.locks[id]
	if l == nil {
		l = &uploadLock{}
		u.locks[id] = l
	}
	l.refs++
	u.mu.Unlock()
	l.Lock()
	return func() {
		l.Unlock()
		u.mu.Lock()
		if l.refs--; l.refs == 0 {
			delete(u.locks, id)
		}
		u.mu.Unlock()
	}
}

var stagedName = regexp.MustCompile(`^[0-9a-f]{32}\.(part|json|done|ready)$`)

var errNoArea = errors.New("the upload area has no owner mark")

func partName(id string) string  { return path.Join(ReservedDir, id+partSuffix) }
func metaName(id string) string  { return path.Join(ReservedDir, id+metaSuffix) }
func doneName(id string) string  { return path.Join(ReservedDir, id+doneSuffix) }
func readyName(id string) string { return path.Join(ReservedDir, id+readySuffix) }

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", ErrFailed
	}
	return hex.EncodeToString(b), nil
}

func stagingIsReal(root *os.Root) error {
	named, err := root.Lstat(ReservedDir)
	if errors.Is(err, fs.ErrNotExist) {
		return errNoArea
	}
	if err != nil {
		return refusal(err)
	}
	sub, err := root.OpenRoot(ReservedDir)
	if err != nil {
		return ErrStagingForeign
	}
	defer func() { _ = sub.Close() }()
	opened, err := sub.Stat(".")
	if err != nil || !os.SameFile(named, opened) {
		return ErrStagingForeign
	}
	return nil
}

func readArea(root *os.Root) (string, error) {
	if err := stagingIsReal(root); err != nil {
		return "", err
	}
	info, err := root.Lstat(areaFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", errNoArea
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > uploadMaxMeta {
		return "", ErrStagingForeign
	}
	f, err := root.Open(areaFile)
	if err != nil {
		return "", ErrStagingForeign
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, uploadMaxMeta))
	if err != nil || !cliworker.ValidUploadID(string(data)) {
		return "", ErrStagingForeign
	}
	return string(data), nil
}

func areaIsEmpty(root *os.Root) bool {
	dir, err := root.Open(ReservedDir)
	if err != nil {
		return false
	}
	defer func() { _ = dir.Close() }()
	_, err = dir.Readdirnames(1)
	return errors.Is(err, io.EOF)
}

func markArea(root *os.Root) (string, error) {
	token, err := randomHex(16)
	if err != nil {
		return "", err
	}
	if err := writeNew(root, areaFile, []byte(token)); err != nil {
		return "", ErrStagingForeign
	}
	return token, nil
}

func ensureArea(root *os.Root) (string, error) {
	err := root.Mkdir(ReservedDir, uploadDirMode)
	if err == nil {
		token, err := markArea(root)
		if err != nil {
			_ = root.Remove(ReservedDir)
		}
		return token, err
	}
	if !errors.Is(err, fs.ErrExist) {
		return "", refusal(err)
	}
	token, err := readArea(root)
	if err == nil {
		return token, nil
	}
	if !errors.Is(err, errNoArea) || !areaIsEmpty(root) {
		return "", ErrStagingForeign
	}
	return markArea(root)
}

func ownEntry(e fs.DirEntry) bool {
	return e.Type().IsRegular() && stagedName.MatchString(e.Name())
}

func (u *Uploads) sweep(root *os.Root) {
	dir, err := root.Open(ReservedDir)
	if err != nil {
		return
	}
	entries, _ := dir.ReadDir(-1)
	_ = dir.Close()
	for _, e := range entries {
		if !ownEntry(e) {
			continue
		}
		if info, err := e.Info(); err == nil && u.now().Sub(info.ModTime()) > UploadLifetime {
			_ = root.Remove(path.Join(ReservedDir, e.Name()))
		}
	}
}

func readHeld(root *os.Root, name string) (heldUpload, error) {
	f, err := root.Open(name)
	if err != nil {
		return heldUpload{}, err
	}
	defer func() { _ = f.Close() }()
	var held heldUpload
	data, err := io.ReadAll(io.LimitReader(f, uploadMaxMeta))
	if err != nil {
		return heldUpload{}, err
	}
	if err := json.Unmarshal(data, &held); err != nil {
		return heldUpload{}, err
	}
	return held, nil
}

func staged(root *os.Root) (open int, bytes int64) {
	dir, err := root.Open(ReservedDir)
	if err != nil {
		return 0, 0
	}
	entries, _ := dir.ReadDir(-1)
	_ = dir.Close()
	for _, e := range entries {
		if !ownEntry(e) || !strings.HasSuffix(e.Name(), metaSuffix) {
			continue
		}
		if held, err := readHeld(root, path.Join(ReservedDir, e.Name())); err == nil {
			open++
			bytes += held.Size
		}
	}
	return open, bytes
}

func partSize(root *os.Root, id string) (int64, error) {
	info, err := root.Lstat(partName(id))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, refusal(err)
	}
	if !info.Mode().IsRegular() {
		return 0, ErrFailed
	}
	return info.Size(), nil
}

func isRegular(root *os.Root, name string) bool {
	info, err := root.Lstat(name)
	return err == nil && info.Mode().IsRegular()
}

func (u *Uploads) Start(root *os.Root, write bool, folder string, spec UploadSpec) (UploadState, error) {
	if !write {
		return UploadState{}, ErrReadOnly
	}
	rel, err := spec.check(root)
	if err != nil {
		return UploadState{}, err
	}
	id := uploadID(folder, spec)
	defer u.lock(id)()
	token, err := readArea(root)
	switch {
	case err == nil:
		if state, ok := completed(root, id, token, spec, rel); ok {
			return state, nil
		}
	case !errors.Is(err, errNoArea):
		return UploadState{}, err
	}
	if info, err := root.Lstat(rel); err == nil {
		if !info.Mode().IsRegular() {
			return UploadState{}, ErrNotFile
		}
		if !spec.Overwrite {
			return UploadState{}, ErrExists
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return UploadState{}, refusal(err)
	}
	if token, err = ensureArea(root); err != nil {
		return UploadState{}, err
	}
	if info, err := root.Lstat(ReservedDir); err == nil {
		u.remember(id, info)
	}
	u.sweep(root)
	held, err := readHeld(root, metaName(id))
	switch {
	case err == nil:
		if held.Area != token || held.UploadSpec != spec {
			return UploadState{}, ErrStagingForeign
		}
		if isRegular(root, readyName(id)) {
			if size, err := partSize(root, id); err == nil && size == spec.Size {
				return UploadState{ID: id, Offset: spec.Size}, nil
			}
		}
		_ = root.Remove(readyName(id))
	case errors.Is(err, fs.ErrNotExist):
		_ = root.Remove(readyName(id))
		open, bytes := staged(root)
		if open >= MaxOpenUploads || bytes+spec.Size > MaxStagingBytes {
			return UploadState{}, ErrBusy
		}
		data, err := json.Marshal(heldUpload{UploadSpec: spec, Area: token})
		if err != nil {
			return UploadState{}, ErrFailed
		}
		if err := writeNew(root, metaName(id), data); err != nil {
			return UploadState{}, err
		}
	default:
		return UploadState{}, ErrFailed
	}
	_ = root.Remove(doneName(id))
	size, err := partSize(root, id)
	if err != nil {
		return UploadState{}, err
	}
	if size > spec.Size {
		_ = root.Remove(partName(id))
		size = 0
	}
	return UploadState{ID: id, Offset: size}, nil
}

func (u *Uploads) began(root *os.Root, f Folder, spec UploadSpec) bool {
	rel, err := spec.check(root)
	if err != nil || !f.Write {
		return false
	}
	id := uploadID(f.ID, spec)
	defer u.lock(id)()
	token, err := readArea(root)
	if err != nil {
		return false
	}
	if held, err := readHeld(root, metaName(id)); err == nil && held.UploadSpec == spec && held.Area == token {
		return true
	}
	_, done := completed(root, id, token, spec, rel)
	return done
}

func completed(root *os.Root, id, token string, spec UploadSpec, rel string) (UploadState, bool) {
	done, err := readHeld(root, doneName(id))
	if err != nil || done.UploadSpec != spec || done.Area != token {
		return UploadState{}, false
	}
	sum, size, err := hashFile(root, rel)
	if err != nil || sum != spec.SHA256 || size != spec.Size {
		return UploadState{}, false
	}
	return UploadState{ID: id, Offset: spec.Size}, true
}

func writeNew(root *os.Root, name string, data []byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, uploadFileMode)
	if err != nil {
		return refusal(err)
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(name)
		return ErrFailed
	}
	return nil
}

func loadHeld(root *os.Root, id, token string) (heldUpload, error) {
	held, err := readHeld(root, metaName(id))
	if errors.Is(err, fs.ErrNotExist) {
		return heldUpload{}, ErrUploadMissing
	}
	if err != nil {
		return heldUpload{}, ErrFailed
	}
	if held.Area != token {
		return heldUpload{}, ErrStagingForeign
	}
	return held, nil
}

func openPart(root *os.Root, id string) (*os.File, error) {
	info, err := root.Lstat(partName(id))
	if errors.Is(err, fs.ErrNotExist) {
		f, err := root.OpenFile(partName(id), os.O_WRONLY|os.O_CREATE|os.O_EXCL, uploadFileMode)
		return f, refusal(err)
	}
	if err != nil {
		return nil, refusal(err)
	}
	if !info.Mode().IsRegular() {
		return nil, ErrFailed
	}
	f, err := root.OpenFile(partName(id), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return nil, refusal(err)
	}
	if opened, err := f.Stat(); err != nil || !os.SameFile(opened, info) {
		_ = f.Close()
		return nil, ErrFailed
	}
	return f, nil
}

func (u *Uploads) Append(root *os.Root, write bool, id string, rng cliworker.ContentRange, body io.Reader) (UploadProgress, error) {
	if !write {
		return UploadProgress{}, ErrReadOnly
	}
	if !cliworker.ValidUploadID(id) {
		return UploadProgress{}, ErrUploadMissing
	}
	defer u.lock(id)()
	token, err := u.area(root, id)
	if err != nil {
		return UploadProgress{}, err
	}
	held, err := loadHeld(root, id, token)
	if err != nil {
		return UploadProgress{}, err
	}
	if rng.Total != held.Size {
		return UploadProgress{}, ErrInvalid
	}
	size, err := partSize(root, id)
	if err != nil {
		return UploadProgress{}, err
	}
	if rng.Start != size {
		return UploadProgress{}, &OffsetError{Held: size}
	}
	f, err := openPart(root, id)
	if err != nil {
		return UploadProgress{}, err
	}
	n, copyErr := io.Copy(f, io.LimitReader(body, rng.Length()))
	if closeErr := f.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil || n != rng.Length() {
		return UploadProgress{}, ErrFailed
	}
	return UploadProgress{Offset: size + n}, nil
}

func hashFile(root *os.Root, name string) (string, int64, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", 0, refusal(err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, refusal(err)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func (u *Uploads) Finish(root *os.Root, write bool, id string) (FileState, error) {
	if !write {
		return FileState{}, ErrReadOnly
	}
	if !cliworker.ValidUploadID(id) {
		return FileState{}, ErrUploadMissing
	}
	defer u.lock(id)()
	token, err := u.area(root, id)
	if err != nil {
		return FileState{}, err
	}
	held, err := loadHeld(root, id, token)
	if errors.Is(err, ErrUploadMissing) {
		return u.finished(root, id, token)
	}
	if err != nil {
		return FileState{}, err
	}
	if _, err := held.check(root); err != nil {
		return FileState{}, err
	}
	size, err := partSize(root, id)
	if err != nil {
		return FileState{}, err
	}
	if size == 0 && held.Size == 0 {
		if err := writeNew(root, partName(id), nil); err != nil && !errors.Is(err, ErrExists) {
			return FileState{}, err
		}
	} else if size != held.Size {
		return FileState{}, &OffsetError{Held: size}
	}
	sum, n, err := hashFile(root, partName(id))
	if err != nil {
		return FileState{}, err
	}
	if sum != held.SHA256 || n != held.Size {
		_ = root.Remove(partName(id))
		_ = root.Remove(metaName(id))
		_ = root.Remove(readyName(id))
		return FileState{}, ErrUploadHash
	}
	_ = root.Remove(readyName(id))
	if err := writeNew(root, readyName(id), nil); err != nil {
		return FileState{}, err
	}
	return FileState{Path: held.Path, Size: held.Size, SHA256: held.SHA256}, nil
}

func (u *Uploads) Commit(ctx context.Context, root *os.Root, write bool, id, attempt string) (FileState, error) {
	if !write {
		return FileState{}, ErrReadOnly
	}
	if !cliworker.ValidUploadID(id) || !cliworker.ValidUploadID(attempt) {
		return FileState{}, ErrInvalid
	}
	defer u.lock(id)()
	token, err := u.area(root, id)
	if err != nil {
		return FileState{}, err
	}
	held, err := loadHeld(root, id, token)
	if errors.Is(err, ErrUploadMissing) {
		return u.finished(root, id, token)
	}
	if err != nil {
		return FileState{}, err
	}
	rel, err := held.check(root)
	if err != nil {
		return FileState{}, err
	}
	if !isRegular(root, readyName(id)) {
		return FileState{}, ErrInvalid
	}
	staged, err := root.Open(partName(id))
	if err != nil {
		return FileState{}, refusal(err)
	}
	defer func() { _ = staged.Close() }()
	identity, err := staged.Stat()
	if err != nil {
		return FileState{}, ErrFailed
	}
	named, err := root.Lstat(partName(id))
	if err != nil || !identity.Mode().IsRegular() || identity.Size() != held.Size || !os.SameFile(identity, named) {
		return FileState{}, ErrChanged
	}
	h := sha256.New()
	if _, err := io.Copy(h, staged); err != nil {
		return FileState{}, refusal(err)
	}
	if hex.EncodeToString(h.Sum(nil)) != held.SHA256 {
		_ = staged.Close()
		_ = root.Remove(partName(id))
		_ = root.Remove(metaName(id))
		_ = root.Remove(readyName(id))
		return FileState{}, ErrUploadHash
	}
	if _, err := staged.Seek(0, io.SeekStart); err != nil {
		return FileState{}, ErrFailed
	}
	still := func() error {
		if ctx.Err() != nil || u.aborted(attempt) {
			return ErrFailed
		}
		return nil
	}
	if err := place(root, staged, identity, partName(id), rel, held.UploadSpec, still); err != nil {
		return FileState{}, err
	}
	_ = root.Remove(readyName(id))
	if err := root.Rename(metaName(id), doneName(id)); err != nil {
		_ = root.Remove(metaName(id))
	}
	return FileState{Path: held.Path, Size: held.Size, SHA256: held.SHA256}, nil
}

func (u *Uploads) finished(root *os.Root, id, token string) (FileState, error) {
	done, err := readHeld(root, doneName(id))
	if err != nil || done.Area != token {
		return FileState{}, ErrUploadMissing
	}
	rel, err := done.check(root)
	if err != nil {
		return FileState{}, ErrUploadMissing
	}
	sum, size, err := hashFile(root, rel)
	if err != nil || sum != done.SHA256 || size != done.Size {
		return FileState{}, ErrUploadMissing
	}
	return FileState{Path: done.Path, Size: size, SHA256: sum}, nil
}

var linkFile = func(root *os.Root, from, to string) error { return root.Link(from, to) }

var removeStaged = func(root *os.Root, name string) error { return root.Remove(name) }

func placedIs(root *os.Root, rel string, want fs.FileInfo) bool {
	info, err := root.Lstat(rel)
	return err == nil && os.SameFile(info, want)
}

func place(root *os.Root, staged *os.File, identity fs.FileInfo, part, rel string, spec UploadSpec, still func() error) error {
	if dir := path.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, placedFolderMode); err != nil {
			return refusal(err)
		}
	}
	if err := staged.Chmod(placedFileMode); err != nil {
		return refusal(err)
	}
	if spec.Overwrite {
		if info, err := root.Lstat(rel); err == nil && !info.Mode().IsRegular() {
			return ErrNotFile
		}
		if err := still(); err != nil {
			return err
		}
		_ = staged.Close()
		if err := root.Rename(part, rel); err != nil {
			return refusal(err)
		}
		if !placedIs(root, rel, identity) {
			return ErrChanged
		}
		return nil
	}
	if err := still(); err != nil {
		return err
	}
	err := linkFile(root, part, rel)
	if errors.Is(err, fs.ErrExist) {
		return ErrExists
	}
	if err == nil {
		if !placedIs(root, rel, identity) {
			_ = root.Remove(rel)
			return ErrChanged
		}
		_ = staged.Close()
		if err := removeStaged(root, part); err != nil {
			_ = root.Remove(rel)
			return ErrFailed
		}
		return nil
	}
	if err := copyPublish(root, staged, rel, spec, still); err != nil {
		return err
	}
	_ = staged.Close()
	_ = root.Remove(part)
	return nil
}

func copyPublish(root *os.Root, from *os.File, rel string, spec UploadSpec, still func() error) error {
	suffix, err := randomHex(8)
	if err != nil {
		return err
	}
	dirRel, base := path.Dir(rel), path.Base(rel)
	tempBase := tempPrefix + suffix + tempSuffix
	temp := path.Join(dirRel, tempBase)
	dst, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, uploadFileMode)
	if err != nil {
		return refusal(err)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), from)
	if err == nil {
		err = dst.Chmod(placedFileMode)
	}
	if err == nil {
		err = dst.Sync()
	}
	if closeErr := dst.Close(); err == nil {
		err = closeErr
	}
	if err != nil || n != spec.Size || hex.EncodeToString(h.Sum(nil)) != spec.SHA256 {
		_ = root.Remove(temp)
		return ErrChanged
	}
	if err := still(); err != nil {
		_ = root.Remove(temp)
		return err
	}
	dir, err := root.Open(dirRel)
	if err != nil {
		_ = root.Remove(temp)
		return refusal(err)
	}
	err = renameNew(dir, tempBase, base)
	_ = dir.Close()
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrExist):
		_ = root.Remove(temp)
		return ErrExists
	case errors.Is(err, errNoAtomicRename):
		return copyExclusive(root, temp, rel, spec)
	}
	_ = root.Remove(temp)
	return refusal(err)
}

func copyExclusive(root *os.Root, temp, rel string, spec UploadSpec) error {
	defer func() { _ = root.Remove(temp) }()
	src, err := root.Open(temp)
	if err != nil {
		return refusal(err)
	}
	defer func() { _ = src.Close() }()
	dst, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, placedFileMode)
	if err != nil {
		return refusal(err)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), src)
	if err == nil {
		err = dst.Sync()
	}
	if closeErr := dst.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(rel)
		return ErrFailed
	}
	if n != spec.Size || hex.EncodeToString(h.Sum(nil)) != spec.SHA256 {
		_ = root.Remove(rel)
		return ErrChanged
	}
	return nil
}

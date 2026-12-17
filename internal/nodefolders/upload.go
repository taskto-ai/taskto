package nodefolders

import (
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

type Uploads struct {
	mu    sync.Mutex
	locks map[string]*uploadLock
	now   func() time.Time
}

type uploadLock struct {
	sync.Mutex
	refs int
}

func NewUploads() *Uploads { return &Uploads{locks: map[string]*uploadLock{}, now: time.Now} }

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

func partName(id string) string  { return path.Join(ReservedDir, id+partSuffix) }
func metaName(id string) string  { return path.Join(ReservedDir, id+metaSuffix) }
func doneName(id string) string  { return path.Join(ReservedDir, id+doneSuffix) }
func readyName(id string) string { return path.Join(ReservedDir, id+readySuffix) }

func ensureStaging(root *os.Root) error {
	if err := root.Mkdir(ReservedDir, uploadDirMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return refusal(err)
	}
	info, err := root.Lstat(ReservedDir)
	if err != nil || !info.IsDir() {
		return ErrFailed
	}
	return nil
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

func readSpec(root *os.Root, name string) (UploadSpec, error) {
	f, err := root.Open(name)
	if err != nil {
		return UploadSpec{}, err
	}
	defer func() { _ = f.Close() }()
	var spec UploadSpec
	data, err := io.ReadAll(io.LimitReader(f, uploadMaxMeta))
	if err != nil {
		return UploadSpec{}, err
	}
	if err := json.Unmarshal(data, &spec); err != nil {
		return UploadSpec{}, err
	}
	return spec, nil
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
		if spec, err := readSpec(root, path.Join(ReservedDir, e.Name())); err == nil {
			open++
			bytes += spec.Size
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
	if state, ok := completed(root, id, spec, rel); ok {
		return state, nil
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
	if err := ensureStaging(root); err != nil {
		return UploadState{}, err
	}
	u.sweep(root)
	_ = root.Remove(doneName(id))
	_ = root.Remove(readyName(id))
	if _, err := root.Lstat(metaName(id)); errors.Is(err, fs.ErrNotExist) {
		open, bytes := staged(root)
		if open >= MaxOpenUploads || bytes+spec.Size > MaxStagingBytes {
			return UploadState{}, ErrBusy
		}
		data, err := json.Marshal(spec)
		if err != nil {
			return UploadState{}, ErrFailed
		}
		if err := writeNew(root, metaName(id), data); err != nil {
			return UploadState{}, err
		}
	} else if err != nil {
		return UploadState{}, refusal(err)
	}
	held, err := partSize(root, id)
	if err != nil {
		return UploadState{}, err
	}
	if held > spec.Size {
		_ = root.Remove(partName(id))
		held = 0
	}
	return UploadState{ID: id, Offset: held}, nil
}

func completed(root *os.Root, id string, spec UploadSpec, rel string) (UploadState, bool) {
	done, err := readSpec(root, doneName(id))
	if err != nil || done != spec {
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

func loadSpec(root *os.Root, id string) (UploadSpec, error) {
	spec, err := readSpec(root, metaName(id))
	if errors.Is(err, fs.ErrNotExist) {
		return UploadSpec{}, ErrUploadMissing
	}
	if err != nil {
		return UploadSpec{}, ErrFailed
	}
	return spec, nil
}

func (u *Uploads) Append(root *os.Root, write bool, id string, rng cliworker.ContentRange, body io.Reader) (UploadProgress, error) {
	if !write {
		return UploadProgress{}, ErrReadOnly
	}
	if !cliworker.ValidUploadID(id) {
		return UploadProgress{}, ErrUploadMissing
	}
	defer u.lock(id)()
	spec, err := loadSpec(root, id)
	if err != nil {
		return UploadProgress{}, err
	}
	if rng.Total != spec.Size {
		return UploadProgress{}, ErrInvalid
	}
	held, err := partSize(root, id)
	if err != nil {
		return UploadProgress{}, err
	}
	if rng.Start != held {
		return UploadProgress{}, &OffsetError{Held: held}
	}
	f, err := root.OpenFile(partName(id), os.O_WRONLY|os.O_CREATE|os.O_APPEND, uploadFileMode)
	if err != nil {
		return UploadProgress{}, refusal(err)
	}
	n, copyErr := io.Copy(f, io.LimitReader(body, rng.Length()))
	if closeErr := f.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil || n != rng.Length() {
		return UploadProgress{}, ErrFailed
	}
	return UploadProgress{Offset: held + n}, nil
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
	spec, err := loadSpec(root, id)
	if errors.Is(err, ErrUploadMissing) {
		return u.finished(root, id)
	}
	if err != nil {
		return FileState{}, err
	}
	if _, err := spec.check(root); err != nil {
		return FileState{}, err
	}
	held, err := partSize(root, id)
	if err != nil {
		return FileState{}, err
	}
	if held == 0 && spec.Size == 0 {
		if err := writeNew(root, partName(id), nil); err != nil && !errors.Is(err, ErrExists) {
			return FileState{}, err
		}
	} else if held != spec.Size {
		return FileState{}, &OffsetError{Held: held}
	}
	sum, size, err := hashFile(root, partName(id))
	if err != nil {
		return FileState{}, err
	}
	if sum != spec.SHA256 || size != spec.Size {
		_ = root.Remove(partName(id))
		_ = root.Remove(metaName(id))
		_ = root.Remove(readyName(id))
		return FileState{}, ErrUploadHash
	}
	_ = root.Remove(readyName(id))
	if err := writeNew(root, readyName(id), nil); err != nil {
		return FileState{}, err
	}
	return FileState{Path: spec.Path, Size: spec.Size, SHA256: spec.SHA256}, nil
}

func verified(root *os.Root, id string, spec UploadSpec) bool {
	ready, err := root.Lstat(readyName(id))
	if err != nil || !ready.Mode().IsRegular() {
		return false
	}
	part, err := root.Lstat(partName(id))
	return err == nil && part.Mode().IsRegular() && part.Size() == spec.Size && !part.ModTime().After(ready.ModTime())
}

func (u *Uploads) Commit(root *os.Root, write bool, id string) (FileState, error) {
	if !write {
		return FileState{}, ErrReadOnly
	}
	if !cliworker.ValidUploadID(id) {
		return FileState{}, ErrUploadMissing
	}
	defer u.lock(id)()
	spec, err := loadSpec(root, id)
	if errors.Is(err, ErrUploadMissing) {
		return u.finished(root, id)
	}
	if err != nil {
		return FileState{}, err
	}
	rel, err := spec.check(root)
	if err != nil {
		return FileState{}, err
	}
	if !verified(root, id, spec) {
		return FileState{}, ErrInvalid
	}
	if err := place(root, id, rel, spec.Overwrite); err != nil {
		return FileState{}, err
	}
	if info, err := root.Lstat(rel); err != nil || !info.Mode().IsRegular() || info.Size() != spec.Size {
		return FileState{}, ErrChanged
	}
	_ = root.Remove(readyName(id))
	if err := root.Rename(metaName(id), doneName(id)); err != nil {
		_ = root.Remove(metaName(id))
	}
	return FileState{Path: spec.Path, Size: spec.Size, SHA256: spec.SHA256}, nil
}

func (u *Uploads) finished(root *os.Root, id string) (FileState, error) {
	spec, err := readSpec(root, doneName(id))
	if err != nil {
		return FileState{}, ErrUploadMissing
	}
	rel, err := spec.check(root)
	if err != nil {
		return FileState{}, ErrUploadMissing
	}
	sum, size, err := hashFile(root, rel)
	if err != nil || sum != spec.SHA256 || size != spec.Size {
		return FileState{}, ErrUploadMissing
	}
	return FileState{Path: spec.Path, Size: size, SHA256: sum}, nil
}

var linkFile = func(root *os.Root, from, to string) error { return root.Link(from, to) }

func place(root *os.Root, id, rel string, overwrite bool) error {
	if dir := path.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, placedFolderMode); err != nil {
			return refusal(err)
		}
	}
	if err := root.Chmod(partName(id), placedFileMode); err != nil {
		return refusal(err)
	}
	if overwrite {
		if info, err := root.Lstat(rel); err == nil && !info.Mode().IsRegular() {
			return ErrNotFile
		}
		return refusal(root.Rename(partName(id), rel))
	}
	err := linkFile(root, partName(id), rel)
	if errors.Is(err, fs.ErrExist) {
		return ErrExists
	}
	if err == nil {
		_ = root.Remove(partName(id))
		return nil
	}
	return copyNew(root, partName(id), rel)
}

func copyNew(root *os.Root, from, to string) error {
	src, err := root.Open(from)
	if err != nil {
		return refusal(err)
	}
	defer func() { _ = src.Close() }()
	dst, err := root.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, placedFileMode)
	if err != nil {
		return refusal(err)
	}
	_, err = io.Copy(dst, src)
	if err == nil {
		err = dst.Sync()
	}
	if closeErr := dst.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(to)
		return ErrFailed
	}
	_ = root.Remove(from)
	return nil
}

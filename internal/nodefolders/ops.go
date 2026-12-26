package nodefolders

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"
	"strings"
)

var (
	ErrNotFound       = errors.New("no such file or folder in the shared folder")
	ErrOutside        = errors.New("the path leaves the shared folder")
	ErrInvalid        = errors.New("invalid request")
	ErrReadOnly       = errors.New("the shared folder is read-only")
	ErrExists         = errors.New("the file is already in the shared folder")
	ErrNotFile        = errors.New("the path is not a file")
	ErrNotDir         = errors.New("the path is not a folder")
	ErrDenied         = errors.New("the computer's own permissions refuse this")
	ErrTooLarge       = errors.New("the file is larger than the limit")
	ErrBusy           = errors.New("too many uploads are open on the computer")
	ErrPaused         = errors.New("the computer is paused")
	ErrUnsafeAccount  = errors.New("the computer's account can act as an administrator, or could not be checked")
	ErrFailed         = errors.New("the computer could not do that")
	ErrFolderGone     = errors.New("no such shared folder")
	ErrChanged        = errors.New("the file changed while it was read")
	ErrUploadHash     = errors.New("the upload's bytes are not the SHA-256 that was declared")
	ErrUploadMissing  = errors.New("the computer holds no such upload")
	ErrUploadOffset   = errors.New("the upload holds another offset")
	ErrStagingForeign = errors.New("the shared folder has an upload area that isn't the computer's own")
)

type OffsetError struct{ Held int64 }

func (e *OffsetError) Error() string { return fmt.Sprintf("%v: %d", ErrUploadOffset, e.Held) }

func (e *OffsetError) Is(target error) bool { return target == ErrUploadOffset }

func refusal(err error) error {
	var held *OffsetError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &held), errors.Is(err, ErrInvalid), errors.Is(err, ErrNotFound), errors.Is(err, ErrOutside), errors.Is(err, ErrExists),
		errors.Is(err, ErrNotFile), errors.Is(err, ErrNotDir), errors.Is(err, ErrDenied), errors.Is(err, ErrTooLarge), errors.Is(err, ErrBusy), errors.Is(err, ErrPaused), errors.Is(err, ErrUnsafeAccount),
		errors.Is(err, ErrReadOnly), errors.Is(err, ErrFolderGone), errors.Is(err, ErrFailed), errors.Is(err, ErrUploadHash), errors.Is(err, ErrUploadMissing), errors.Is(err, ErrChanged), errors.Is(err, ErrStagingForeign):
		return err
	case errors.Is(err, fs.ErrNotExist):
		return ErrNotFound
	case errors.Is(err, fs.ErrExist):
		return ErrExists
	case strings.Contains(err.Error(), "path escapes"):
		return ErrOutside
	case errors.Is(err, fs.ErrPermission):
		return ErrDenied
	}
	return ErrFailed
}

func List(root *os.Root, rel string) (Listing, error) {
	dir, err := root.Open(rel)
	if err != nil {
		return Listing{}, refusal(err)
	}
	defer func() { _ = dir.Close() }()
	info, err := dir.Stat()
	if err != nil {
		return Listing{}, refusal(err)
	}
	if !info.IsDir() {
		return Listing{}, ErrNotDir
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return Listing{}, refusal(err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	out := Listing{Entries: []Entry{}}
	for _, e := range entries {
		if rel == "." && e.Name() == ReservedDir || checkName(e.Name()) != nil {
			continue
		}
		if len(out.Entries) == MaxEntries {
			out.Truncated = true
			break
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		entry := Entry{Name: e.Name(), Kind: KindFile, Size: fi.Size(), Modified: fi.ModTime().Unix()}
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			entry.Kind, entry.Size = KindLink, 0
		case fi.IsDir():
			entry.Kind, entry.Size = KindDir, 0
		case !fi.Mode().IsRegular():
			continue
		}
		out.Entries = append(out.Entries, entry)
	}
	return out, nil
}

type Chunk struct {
	File   *os.File
	Size   int64
	Offset int64
	Length int64
	SHA256 string
}

func (c *Chunk) Section() *io.SectionReader { return io.NewSectionReader(c.File, c.Offset, c.Length) }

func (c *Chunk) Close() error { return c.File.Close() }

func OpenChunk(root *os.Root, rel string, offset, length int64) (*Chunk, error) {
	if rel == "." || offset < 0 || length < 1 || length > ReadChunk {
		return nil, ErrInvalid
	}
	info, err := root.Stat(rel)
	if err != nil {
		return nil, refusal(err)
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNotFile
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, refusal(err)
	}
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() {
		_ = f.Close()
		return nil, ErrNotFile
	}
	size := opened.Size()
	if offset > size {
		_ = f.Close()
		return nil, ErrInvalid
	}
	c := &Chunk{File: f, Size: size, Offset: offset, Length: min(length, size-offset)}
	h := sha256.New()
	if _, err := io.Copy(h, c.Section()); err != nil {
		_ = f.Close()
		return nil, refusal(err)
	}
	c.SHA256 = hex.EncodeToString(h.Sum(nil))
	return c, nil
}

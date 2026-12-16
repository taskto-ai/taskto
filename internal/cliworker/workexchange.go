package cliworker

import (
	"archive/tar"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/winsec"
)

type workFolder interface {
	write(path string, source io.Reader) error
	open(path string, dir bool) (*os.File, error)
	remove(path string, dir bool) error
}

type workExchange struct {
	ctx            context.Context
	folder         workFolder
	lim            FileLimits
	count, entries int
	total          int64
}

type checkedPaths map[string]string

func (paths checkedPaths) add(name string) error {
	return paths.check(name, true)
}

func (paths checkedPaths) check(name string, unique bool) error {
	if checkFilePath(name) != nil {
		return ErrFilesInvalid
	}
	parts := strings.Split(name, "/")
	for i, part := range parts {
		if winsec.CheckName(part) != nil {
			return ErrFilesInvalid
		}
		full := strings.Join(parts[:i+1], "/")
		key := strings.ToUpper(foldKey(full))
		if old, exists := paths[key]; exists && (old != full || unique && i == len(parts)-1) {
			return ErrFilesInvalid
		}
		paths[key] = full
	}
	return nil
}

func (x *workExchange) charge(size int64) error {
	if x.ctx.Err() != nil {
		return ErrFilesTimeout
	}
	if x.count >= x.lim.Files || size < 0 || size > x.lim.File || size > x.lim.Bytes-x.total {
		return ErrFilesLimit
	}
	x.total += size
	x.count++
	return nil
}

type workReader struct {
	ctx context.Context
	io.Reader
}

func (r workReader) Read(p []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, ErrFilesTimeout
	}
	return r.Reader.Read(p)
}

func (x *workExchange) put(remove []string, in io.Reader) (PutResult, error) {
	paths := checkedPaths{}
	if len(remove) > maxLimitFiles {
		return PutResult{}, ErrFilesLimit
	}
	for _, name := range remove {
		if paths.add(name) != nil {
			return PutResult{}, ErrFilesInvalid
		}
	}
	for _, name := range remove {
		if err := x.erase(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return PutResult{}, err
		}
	}
	out := PutResult{Written: []FileState{}}
	tr := tar.NewReader(workReader{x.ctx, in})
	clear(paths)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil || header.Typeflag != tar.TypeReg || header.Linkname != "" {
			return PutResult{}, ErrFilesInvalid
		}
		name, err := entryPath(header.Name)
		if err != nil || paths.add(name) != nil {
			return PutResult{}, ErrFilesInvalid
		}
		if err := x.charge(header.Size); err != nil {
			return PutResult{}, err
		}
		hash := sha256.New()
		if err := x.folder.write(name, io.TeeReader(tr, hash)); err != nil {
			return PutResult{}, ErrFilesInvalid
		}
		out.Written = append(out.Written, FileState{Path: name, Size: header.Size, SHA256: hex.EncodeToString(hash.Sum(nil))})
	}
}

func (x *workExchange) children(name string, visit func(string, bool) error) error {
	f, err := x.folder.open(name, true)
	if err != nil {
		return err
	}
	defer f.Close()
	remaining := x.lim.Files*4 - x.entries
	entries, err := f.ReadDir(remaining + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return ErrFilesInvalid
	}
	if len(entries) > remaining {
		return ErrFilesLimit
	}
	x.entries += len(entries)
	if name != "" {
		name += "/"
	}
	for _, e := range entries {
		full := name + e.Name()
		if x.ctx.Err() != nil {
			return ErrFilesTimeout
		}
		if checkFilePath(full) != nil || winsec.CheckName(e.Name()) != nil || e.Type()&fs.ModeSymlink != 0 {
			return ErrFilesInvalid
		}
		if err := visit(full, e.IsDir()); err != nil {
			return err
		}
	}
	return nil
}

func (x *workExchange) erase(name string) error {
	if x.ctx.Err() != nil {
		return ErrFilesTimeout
	}
	err := x.children(name, x.eraseEntry)
	if err == nil {
		return x.folder.remove(name, true)
	}
	if name == "" || errors.Is(err, fs.ErrNotExist) || !errors.Is(err, winsec.ErrObject) {
		return err
	}
	return x.folder.remove(name, false)
}

func (x *workExchange) eraseEntry(name string, dir bool) error {
	if dir {
		return x.erase(name)
	}
	return x.folder.remove(name, false)
}

func (x *workExchange) collect(manifest []FileState, out io.Writer) error {
	if len(manifest) > maxLimitFiles {
		return ErrFilesLimit
	}
	known := map[string]FileState{}
	paths := checkedPaths{}
	for _, item := range manifest {
		if paths.add(item.Path) != nil {
			return ErrFilesInvalid
		}
		known[item.Path] = item
	}
	bw := bufio.NewWriter(out)
	tw := tar.NewWriter(bw)
	var visit func(string, bool) error
	visit = func(name string, dir bool) error {
		if paths.check(name, false) != nil {
			return ErrFilesInvalid
		}
		if dir {
			return x.children(name, visit)
		}
		f, err := x.folder.open(name, false)
		if err != nil {
			return ErrFilesInvalid
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return ErrFilesInvalid
		}
		if err := x.charge(info.Size()); err != nil {
			return err
		}
		from := workReader{x.ctx, f}
		if old, ok := known[name]; ok {
			delete(known, name)
			h := sha256.New()
			if _, err := io.CopyN(h, from, info.Size()); err != nil {
				return ErrFilesInvalid
			}
			if old.Size == info.Size() && old.SHA256 == hex.EncodeToString(h.Sum(nil)) {
				return nil
			}
			if _, err := f.Seek(0, 0); err != nil {
				return ErrFilesInvalid
			}
		}
		if err := tw.WriteHeader(&tar.Header{Name: entryPrefix + name, Typeflag: tar.TypeReg, Size: info.Size(), Mode: 0600, ModTime: info.ModTime(), Format: tar.FormatPAX}); err != nil {
			return ErrFilesInvalid
		}
		_, err = io.CopyN(tw, from, info.Size())
		return err
	}
	if err := x.children("", visit); err != nil {
		return err
	}
	if x.ctx.Err() != nil {
		return ErrFilesTimeout
	}
	report := CollectReport{Gone: []string{}, Skipped: []Skipped{}}
	for name := range known {
		report.Gone = append(report.Gone, name)
	}
	slices.Sort(report.Gone)
	b, err := json.Marshal(report)
	if err != nil || len(b) > maxManifest {
		return ErrFilesLimit
	}
	if err := tw.WriteHeader(&tar.Header{Name: reportEntry, Typeflag: tar.TypeReg, Size: int64(len(b)), Mode: 0600}); err != nil {
		return err
	}
	if _, err := tw.Write(b); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return bw.Flush()
}

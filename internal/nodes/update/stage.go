package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
)

func newHash() hash.Hash { return sha256.New() }

func hexOf(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

type ProgramFile struct {
	Member  string
	Current string
	Staged  string
}

func ProgramFiles(t Target) []ProgramFile {
	if t.OS == "windows" {
		return []ProgramFile{
			{Member: "taskto.exe", Current: "taskto.exe", Staged: "taskto.new"},
			{Member: "taskto-node.exe", Current: "taskto-node.exe", Staged: "taskto-node.new"},
		}
	}
	return []ProgramFile{{Member: "taskto", Current: "taskto", Staged: "taskto.new"}}
}

type Staged struct {
	SHA256 string
	Sums   map[string]string
}

func Extract(archive *os.File, target Target, write func(member string, r io.Reader) error) error {
	want := Members(target)
	seen := map[string]bool{}
	take := func(name string, regular bool, open func() (io.Reader, error)) error {
		if !slices.Contains(want, name) || seen[name] || !regular {
			return fail(CodeArchiveInvalid, nil, "the archive holds an entry that is not expected")
		}
		seen[name] = true
		r, err := open()
		if err != nil {
			return fail(CodeArchiveInvalid, err, "the archive can't be read")
		}
		return write(name, io.LimitReader(r, MaxProgramBytes+1))
	}
	if target.OS == "windows" {
		info, err := archive.Stat()
		if err != nil {
			return err
		}
		zr, err := zip.NewReader(archive, info.Size())
		if err != nil {
			return fail(CodeArchiveInvalid, err, "the archive is not a zip")
		}
		for _, f := range zr.File {
			if f.UncompressedSize64 > MaxProgramBytes {
				return fail(CodeTooLarge, nil, "a program is larger than its limit")
			}
			err := take(f.Name, f.Mode().IsRegular(), func() (io.Reader, error) { return f.Open() })
			if err != nil {
				return err
			}
		}
	} else {
		gz, err := gzip.NewReader(archive)
		if err != nil {
			return fail(CodeArchiveInvalid, err, "the archive is not gzip")
		}
		tr := tar.NewReader(gz)
		for {
			header, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return fail(CodeArchiveInvalid, err, "the archive is not a tar")
			}
			if err := take(header.Name, header.Typeflag == tar.TypeReg, func() (io.Reader, error) { return tr, nil }); err != nil {
				return err
			}
		}
	}
	if len(seen) != len(want) {
		return fail(CodeArchiveInvalid, nil, "the archive lacks a program")
	}
	return nil
}

func writeStaged(root *os.Root, name string, r io.Reader) (string, error) {
	temp := ".staging-" + rand.Text()
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return "", err
	}
	sum := newHash()
	n, err := io.Copy(io.MultiWriter(file, sum), r)
	if err == nil && n > MaxProgramBytes {
		err = fail(CodeTooLarge, nil, "a program is larger than its limit")
	}
	if err == nil {
		err = file.Chmod(0o700)
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = root.Rename(temp, name)
	}
	if err != nil {
		_ = root.Remove(temp)
		return "", err
	}
	return hexOf(sum), nil
}

func VerifyStaged(root *os.Root, name, want string) error {
	file, err := root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return fail(CodeNotStaged, nil, "the new program is not there")
	}
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxProgramBytes {
		return fail(CodeNotStaged, err, "the new program is not a regular file")
	}
	sum := newHash()
	if _, err := io.Copy(sum, file); err != nil {
		return err
	}
	if hexOf(sum) != want {
		return fail(CodeHashMismatch, nil, "the new program is not the one that was checked")
	}
	return nil
}

func (s Source) Stage(ctx context.Context, rel Release, root *os.Root) (Staged, error) {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return Staged{}, err
	}
	temp := ".archive-" + hex.EncodeToString(random[:])
	file, err := root.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return Staged{}, err
	}
	defer func() {
		_ = file.Close()
		_ = root.Remove(temp)
	}()
	if _, err := s.fetchArchive(ctx, rel, file); err != nil {
		return Staged{}, err
	}
	if err := file.Sync(); err != nil {
		return Staged{}, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return Staged{}, err
	}
	files := ProgramFiles(s.Target)
	sums := map[string]string{}
	err = Extract(file, s.Target, func(member string, r io.Reader) error {
		i := slices.IndexFunc(files, func(p ProgramFile) bool { return p.Member == member })
		sum, err := writeStaged(root, files[i].Staged, r)
		sums[member] = sum
		return err
	})
	if err != nil {
		for _, p := range files {
			_ = root.Remove(p.Staged)
		}
		return Staged{}, err
	}
	for _, p := range files {
		if err := VerifyStaged(root, p.Staged, sums[p.Member]); err != nil {
			return Staged{}, err
		}
	}
	staged := Staged{SHA256: sums[files[0].Member], Sums: map[string]string{}}
	for _, p := range files {
		staged.Sums[p.Staged] = sums[p.Member]
	}
	return staged, nil
}

func PackTarGz(members map[string][]byte) ([]byte, error) {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for _, name := range slices.Sorted(maps.Keys(members)) {
		header := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(members[name])), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if err := tw.WriteHeader(header); err != nil {
			return nil, err
		}
		if _, err := tw.Write(members[name]); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func PackZip(members map[string][]byte) ([]byte, error) {
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, name := range slices.Sorted(maps.Keys(members)) {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(members[name]); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func Pack(t Target, program []byte) ([]byte, error) {
	members := map[string][]byte{}
	for _, name := range Members(t) {
		members[name] = program
	}
	if t.OS == "windows" {
		return PackZip(members)
	}
	return PackTarGz(members)
}

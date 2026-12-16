//go:build darwin

package cliworker

import (
	"crypto/sha256"
	"debug/macho"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	loadCodeSignature  = 0x1d
	maxSignatureBytes  = 16 << 20
	signatureDigestLen = sha256.Size
)

type fileStamp struct {
	dev   int32
	ino   uint64
	size  int64
	mtime unix.Timespec
}

func stampOf(st *unix.Stat_t) fileStamp {
	return fileStamp{dev: st.Dev, ino: st.Ino, size: st.Size, mtime: st.Mtim}
}

func folderStampOf(st *unix.Stat_t) fileStamp {
	return fileStamp{dev: st.Dev, ino: st.Ino}
}

type ancestor struct {
	path  string
	stamp fileStamp
}

type heldProgram struct {
	path      string
	execPath  string
	dir       int
	file      int
	dirStamp  fileStamp
	stamp     fileStamp
	ancestors []ancestor
	signature [signatureDigestLen]byte
}

var systemLinks = []string{"/var", "/tmp", "/etc"}

func resolveFolder(dir string) (string, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if real == dir {
		return real, nil
	}
	for _, link := range systemLinks {
		if (dir == link || strings.HasPrefix(dir, link+"/")) && real == "/private"+dir {
			return real, nil
		}
	}
	return "", errUntrustedProgram
}

func trustedAncestors(dir string) ([]ancestor, error) {
	var out []ancestor
	for current := filepath.Dir(dir); ; current = filepath.Dir(current) {
		var st unix.Stat_t
		if err := unix.Lstat(current, &st); err != nil || !trustedInfo(&st, true) {
			return nil, errUntrustedProgram
		}
		if writable, err := pathWritableByACL(current); err != nil || writable {
			return nil, errUntrustedProgram
		}
		out = append(out, ancestor{path: current, stamp: folderStampOf(&st)})
		if current == "/" {
			return out, nil
		}
	}
}

func openHeldProgram(path string) (*heldProgram, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errUntrustedProgram
	}
	folder, err := resolveFolder(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUntrustedProgram, err)
	}
	ancestors, err := trustedAncestors(folder)
	if err != nil {
		return nil, err
	}
	dir, err := unix.Open(folder, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUntrustedProgram, err)
	}
	held := &heldProgram{path: path, execPath: filepath.Join(folder, filepath.Base(path)), dir: dir, file: -1, ancestors: ancestors}
	var dst unix.Stat_t
	if err := unix.Fstat(dir, &dst); err != nil || !trustedInfo(&dst, true) {
		held.close()
		return nil, errUntrustedProgram
	}
	held.dirStamp = folderStampOf(&dst)
	fd, err := unix.Openat(dir, filepath.Base(path), unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		held.close()
		return nil, fmt.Errorf("%w: %w", errUntrustedProgram, err)
	}
	held.file = fd
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || !trustedInfo(&st, false) {
		held.close()
		return nil, errUntrustedProgram
	}
	held.stamp = stampOf(&st)
	if err := held.noWriteACL(); err != nil {
		held.close()
		return nil, err
	}
	if held.signature, err = signatureDigest(fd, st.Size); err != nil {
		held.close()
		return nil, fmt.Errorf("%w: %w", errUntrustedProgram, err)
	}
	return held, nil
}

func (p *heldProgram) noWriteACL() error {
	for _, fd := range []int{p.dir, p.file} {
		if writable, err := descriptorWritableByACL(fd); err != nil || writable {
			return errUntrustedProgram
		}
	}
	return nil
}

func (p *heldProgram) close() {
	if p.file >= 0 {
		unix.Close(p.file)
	}
	unix.Close(p.dir)
}

func (p *heldProgram) verify() error {
	var st unix.Stat_t
	if err := unix.Fstat(p.file, &st); err != nil || !trustedInfo(&st, false) || stampOf(&st) != p.stamp {
		return errUntrustedProgram
	}
	digest, err := signatureDigest(p.file, st.Size)
	if err != nil || digest != p.signature {
		return errUntrustedProgram
	}
	if err := unix.Fstat(p.dir, &st); err != nil || !trustedInfo(&st, true) || folderStampOf(&st) != p.dirStamp {
		return errUntrustedProgram
	}
	if err := p.noWriteACL(); err != nil {
		return err
	}
	for _, a := range p.ancestors {
		if err := unix.Lstat(a.path, &st); err != nil || !trustedInfo(&st, true) || folderStampOf(&st) != a.stamp {
			return errUntrustedProgram
		}
		if writable, err := pathWritableByACL(a.path); err != nil || writable {
			return errUntrustedProgram
		}
	}
	if err := unix.Lstat(filepath.Dir(p.execPath), &st); err != nil || folderStampOf(&st) != p.dirStamp {
		return errUntrustedProgram
	}
	if err := unix.Lstat(p.execPath, &st); err != nil || stampOf(&st) != p.stamp {
		return errUntrustedProgram
	}
	return nil
}

func (p *heldProgram) exec(argv, env []string) error {
	if err := p.verify(); err != nil {
		return err
	}
	return syscall.Exec(p.execPath, argv, env)
}

type descriptorReader int

func (fd descriptorReader) ReadAt(p []byte, off int64) (int, error) {
	total := 0
	for total < len(p) {
		n, err := unix.Pread(int(fd), p[total:], off+int64(total))
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.EOF
		}
		total += n
	}
	return total, nil
}

var errNoSignature = errors.New("no code signature")

func signatureDigest(fd int, size int64) ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	reader := io.NewSectionReader(descriptorReader(fd), 0, size)
	hash := sha256.New()
	var slices []*io.SectionReader
	if fat, err := macho.NewFatFile(reader); err == nil {
		for _, arch := range fat.Arches {
			slices = append(slices, io.NewSectionReader(reader, int64(arch.Offset), int64(arch.Size)))
		}
	} else if errors.Is(err, macho.ErrNotFat) {
		slices = append(slices, reader)
	} else {
		var format *macho.FormatError
		if errors.As(err, &format) {
			return contentDigest(reader)
		}
		return zero, err
	}
	for _, slice := range slices {
		blob, err := codeSignature(slice)
		if errors.Is(err, errNoSignature) {
			return contentDigest(reader)
		}
		if err != nil {
			return zero, err
		}
		hash.Write(blob)
	}
	var digest [sha256.Size]byte
	copy(digest[:], hash.Sum(nil))
	return digest, nil
}

func contentDigest(reader *io.SectionReader) ([sha256.Size]byte, error) {
	var digest [sha256.Size]byte
	hash := sha256.New()
	if _, err := io.Copy(hash, io.NewSectionReader(reader, 0, reader.Size())); err != nil {
		return digest, err
	}
	copy(digest[:], hash.Sum(nil))
	return digest, nil
}

func codeSignature(slice *io.SectionReader) ([]byte, error) {
	image, err := macho.NewFile(slice)
	if err != nil {
		var format *macho.FormatError
		if errors.As(err, &format) {
			return nil, errNoSignature
		}
		return nil, err
	}
	for _, load := range image.Loads {
		raw, ok := load.(macho.LoadBytes)
		if !ok || len(raw) < 16 || image.ByteOrder.Uint32(raw) != loadCodeSignature {
			continue
		}
		offset, length := int64(image.ByteOrder.Uint32(raw[8:])), int64(image.ByteOrder.Uint32(raw[12:]))
		if length <= 0 || length > maxSignatureBytes || offset+length > slice.Size() {
			return nil, errors.New("the code signature does not fit the file")
		}
		blob := make([]byte, length)
		if _, err := slice.ReadAt(blob, offset); err != nil {
			return nil, err
		}
		return blob, nil
	}
	return nil, errNoSignature
}

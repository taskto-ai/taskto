package nodefolders

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxLabel    = 64
	MaxFolders  = 16
	MaxPath     = 1024
	MaxEntries  = 500
	ReadChunk   = 8 << 20
	ReservedDir = ".taskto-uploads"
	maxRootPath = 4096
)

type Folder struct {
	ID    string
	Label string
	Path  string
	Write bool
}

type Info struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Write bool   `json:"write"`
}

type Entry struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
}

type Listing struct {
	Entries   []Entry `json:"entries" apitypes:"nonnull"`
	Truncated bool    `json:"truncated"`
}

type FileState struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Source interface {
	Folders() ([]Folder, error)
	Guard() *Guard
}

const (
	KindFile = "file"
	KindDir  = "dir"
	KindLink = "link"
)

var idPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

var sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func ValidID(id string) bool { return idPattern.MatchString(id) }

func ValidSHA256(sum string) bool { return sha256Pattern.MatchString(sum) }

func NewID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

var (
	errLabel = errors.New("a label is 1 to 64 characters with no control characters")
	errRoot  = errors.New("a shared folder is an absolute, clean path below the root")
)

func ValidLabel(label string) error {
	if label == "" || label != strings.TrimSpace(label) || !utf8.ValidString(label) || utf8.RuneCountInString(label) > MaxLabel {
		return errLabel
	}
	for _, r := range label {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return errLabel
		}
	}
	return nil
}

func ValidRoot(path string) error {
	if path == "" || len(path) > maxRootPath || !utf8.ValidString(path) || strings.ContainsRune(path, 0) ||
		!filepath.IsAbs(path) || filepath.Clean(path) != path || path == filepath.VolumeName(path)+string(filepath.Separator) ||
		checkRootShape(path) != nil {
		return errRoot
	}
	return nil
}

func (f Folder) Check() error {
	if !ValidID(f.ID) {
		return errors.New("a folder's id is 16 hexadecimal digits")
	}
	if err := ValidLabel(f.Label); err != nil {
		return err
	}
	return ValidRoot(f.Path)
}

func (f Folder) Info() Info { return Info{ID: f.ID, Label: f.Label, Write: f.Write} }

func Relative(path string) (string, error) {
	if path == "" {
		return ".", nil
	}
	if len(path) > MaxPath || !utf8.ValidString(path) || strings.ContainsAny(path, "\x00\\") || !fs.ValidPath(path) {
		return "", ErrInvalid
	}
	for _, part := range strings.Split(path, "/") {
		if part == ReservedDir || (path != "." && checkName(part) != nil) {
			return "", ErrInvalid
		}
	}
	return path, nil
}

func Resolve(root *os.Root, path string) (string, error) {
	rel, err := Relative(path)
	if err != nil {
		return "", err
	}
	if err := avoidStaging(root, rel); err != nil {
		return "", err
	}
	return rel, nil
}

func avoidStaging(root *os.Root, rel string) error {
	staging, err := root.Lstat(ReservedDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return refusal(err)
	}
	parts := strings.Split(rel, "/")
	for i := range parts {
		if isFile(root, strings.Join(parts[:i+1], "/"), staging) {
			return ErrInvalid
		}
	}
	return nil
}

func isFile(root *os.Root, name string, target fs.FileInfo) bool {
	info, err := root.Stat(name)
	return err == nil && os.SameFile(info, target)
}

func Within(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func Overlaps(a, b string) bool { return Within(a, b) || Within(b, a) }

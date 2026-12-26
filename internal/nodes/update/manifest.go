package update

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Code string

const (
	CodeUnreachable      Code = "update_unreachable"
	CodeSignatureInvalid Code = "update_signature_invalid"
	CodeManifestInvalid  Code = "update_manifest_invalid"
	CodeExpired          Code = "update_expired"
	CodeDevBuild         Code = "update_dev_build"
	CodeDowngrade        Code = "update_downgrade"
	CodeMajorChange      Code = "update_major_change"
	CodeProtocol         Code = "update_protocol"
	CodeUnsupported      Code = "update_unsupported"
	CodeMissingFile      Code = "update_missing_file"
	CodeHashMismatch     Code = "update_hash_mismatch"
	CodeSizeMismatch     Code = "update_size_mismatch"
	CodeTooLarge         Code = "update_too_large"
	CodeRedirect         Code = "update_redirect"
	CodeArchiveInvalid   Code = "update_archive_invalid"
	CodeNotStaged        Code = "update_not_staged"
	CodeNoPackages       Code = "update_no_packages"
	CodeProduct          Code = "update_other_product"
)

const (
	Protocol          = 1
	ManifestName      = "manifest.json"
	SignatureName     = "manifest.json.sig"
	SumsName          = "SHA256SUMS"
	InstallerShell    = "install-node.sh"
	InstallerPowerShl = "install-node.ps1"
	MaxManifestBytes  = 64 << 10
	MaxSignatureBytes = 1 << 10
	MaxSumsBytes      = 16 << 10
	MaxArchiveBytes   = 512 << 20
	MaxProgramBytes   = 1 << 30
	MaxKeys           = 2
	maxFiles          = 32
	maxVersionLength  = 100
	keyIDBytes        = 8
	timeLayout        = time.RFC3339
)

type Error struct {
	Code   Code
	Detail string
	Err    error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return string(e.Code) + ": " + e.Detail + ": " + e.Err.Error()
	}
	return string(e.Code) + ": " + e.Detail
}

func (e *Error) Unwrap() error { return e.Err }

func fail(code Code, err error, format string, args ...any) *Error {
	return &Error{Code: code, Detail: fmt.Sprintf(format, args...), Err: err}
}

func CodeOf(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

type Target struct{ OS, Arch string }

var Targets = []Target{
	{"linux", "amd64"},
	{"linux", "arm64"},
	{"darwin", "arm64"},
	{"windows", "amd64"},
	{"windows", "arm64"},
}

func (t Target) Supported() bool { return slices.Contains(Targets, t) }

func ArchiveName(version string, t Target) string {
	name := "taskto-node_" + version + "_" + t.OS + "_" + t.Arch
	if t.OS == "windows" {
		return name + ".zip"
	}
	return name + ".tar.gz"
}

func Members(t Target) []string {
	if t.OS == "windows" {
		return []string{"taskto.exe", "taskto-node.exe"}
	}
	return []string{"taskto"}
}

var versionPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

type Version struct{ Major, Minor, Patch int }

func ParseVersion(text string) (Version, bool) {
	groups := versionPattern.FindStringSubmatch(text)
	if groups == nil || len(text) > maxVersionLength {
		return Version{}, false
	}
	var parts [3]int
	for i := range parts {
		n, err := strconv.Atoi(groups[i+1])
		if err != nil || n > 1<<30 {
			return Version{}, false
		}
		parts[i] = n
	}
	return Version{parts[0], parts[1], parts[2]}, true
}

func (v Version) Compare(other Version) int {
	for _, pair := range [][2]int{{v.Major, other.Major}, {v.Minor, other.Minor}, {v.Patch, other.Patch}} {
		switch {
		case pair[0] < pair[1]:
			return -1
		case pair[0] > pair[1]:
			return 1
		}
	}
	return 0
}

func Older(node, server string) bool {
	a, okA := ParseVersion(node)
	b, okB := ParseVersion(server)
	return okA && okB && a.Compare(b) < 0
}

type File struct {
	Name   string `json:"name"`
	OS     string `json:"os,omitempty"`
	Arch   string `json:"arch,omitempty"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Manifest struct {
	Version     string `json:"version"`
	Protocol    int    `json:"protocol"`
	PublishedAt string `json:"published_at"`
	ExpiresAt   string `json:"expires_at"`
	Files       []File `json:"files"`
}

var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func isInstaller(name string) bool { return name == InstallerShell || name == InstallerPowerShl }

func (f File) check(version string) error {
	if !hashPattern.MatchString(f.SHA256) || f.Size < 1 || f.Size > MaxArchiveBytes {
		return fmt.Errorf("%q has a size or a hash that is not valid", f.Name)
	}
	if isInstaller(f.Name) {
		if f.OS != "" || f.Arch != "" {
			return fmt.Errorf("%q is for every system", f.Name)
		}
		return nil
	}
	target := Target{f.OS, f.Arch}
	if !target.Supported() || f.Name != ArchiveName(version, target) {
		return fmt.Errorf("%q is not the archive of a supported system", f.Name)
	}
	return nil
}

func decodeStrict(raw []byte, into any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one JSON value")
	}
	return nil
}

func checkTimes(publishedAt, expiresAt string, now time.Time) error {
	published, err := time.Parse(timeLayout, publishedAt)
	if err != nil {
		return fail(CodeManifestInvalid, nil, "published_at is not a time")
	}
	expires, err := time.Parse(timeLayout, expiresAt)
	if err != nil || !expires.After(published) {
		return fail(CodeManifestInvalid, nil, "expires_at is not a time after published_at")
	}
	if !now.Before(expires) {
		return fail(CodeExpired, nil, "the manifest expired")
	}
	return nil
}

func ParseManifest(raw []byte, now time.Time) (Manifest, error) {
	var m Manifest
	if err := decodeStrict(raw, &m); err != nil {
		return Manifest{}, fail(CodeManifestInvalid, err, "the manifest is not valid")
	}
	invalid := func(format string, args ...any) (Manifest, error) {
		return Manifest{}, fail(CodeManifestInvalid, nil, format, args...)
	}
	if _, ok := ParseVersion(m.Version); !ok {
		return invalid("the version is not vMAJOR.MINOR.PATCH")
	}
	if m.Protocol != Protocol {
		return Manifest{}, fail(CodeProtocol, nil, "the release speaks protocol %d, this program protocol %d", m.Protocol, Protocol)
	}
	if err := checkTimes(m.PublishedAt, m.ExpiresAt, now); err != nil {
		return Manifest{}, err
	}
	if len(m.Files) == 0 || len(m.Files) > maxFiles {
		return invalid("the file list has no entry or too many")
	}
	seen := map[string]bool{}
	for _, f := range m.Files {
		if err := f.check(m.Version); err != nil {
			return Manifest{}, fail(CodeManifestInvalid, err, "a file of the manifest is not valid")
		}
		if seen[f.Name] {
			return invalid("%q is listed twice", f.Name)
		}
		seen[f.Name] = true
	}
	return m, nil
}

func (m Manifest) FileFor(t Target) (File, bool) {
	for _, f := range m.Files {
		if f.OS == t.OS && f.Arch == t.Arch && f.Name == ArchiveName(m.Version, t) {
			return f, true
		}
	}
	return File{}, false
}

func (m Manifest) Complete() error {
	for _, t := range Targets {
		if _, ok := m.FileFor(t); !ok {
			return fmt.Errorf("no archive for %s/%s", t.OS, t.Arch)
		}
	}
	return nil
}

func VerifySignature(keys []ed25519.PublicKey, raw, signature []byte) (string, error) {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(signature)))
	if err != nil || len(decoded) != ed25519.SignatureSize {
		return "", fail(CodeSignatureInvalid, nil, "the signature is not a base64 Ed25519 signature")
	}
	for _, key := range keys {
		if ed25519.Verify(key, raw, decoded) {
			sum := sha256.Sum256(key)
			return hex.EncodeToString(sum[:keyIDBytes]), nil
		}
	}
	return "", fail(CodeSignatureInvalid, nil, "no pinned key made this signature")
}

func Sign(key ed25519.PrivateKey, raw []byte) []byte {
	return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw)) + "\n")
}

func ParseSums(raw []byte) (map[string]string, error) {
	sums := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSuffix(string(raw), "\n"), "\n") {
		hash, name, ok := strings.Cut(line, "  ")
		if !ok || !hashPattern.MatchString(hash) || name == "" || strings.ContainsAny(name, "/\\ \x00") {
			return nil, fail(CodeManifestInvalid, nil, "a line of SHA256SUMS is not a hash and a name")
		}
		if _, dup := sums[name]; dup {
			return nil, fail(CodeManifestInvalid, nil, "%q is listed twice", name)
		}
		sums[name] = hash
	}
	return sums, nil
}

func FormatSums(files []File) []byte {
	sorted := slices.SortedFunc(slices.Values(files), func(a, b File) int { return strings.Compare(a.Name, b.Name) })
	var out bytes.Buffer
	for _, f := range sorted {
		fmt.Fprintf(&out, "%s  %s\n", f.SHA256, f.Name)
	}
	return out.Bytes()
}

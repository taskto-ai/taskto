package update

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/egress"
)

const (
	DefaultBase    = "https://github.com/taskto-ai/taskto/releases"
	requestTimeout = 10 * time.Minute
	maxRedirects   = 4
	stallTimeout   = time.Minute
	fetchLimit     = 6 * time.Hour
)

var DefaultRedirectHosts = []string{"github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"}

var errNotThere = errors.New("not found")

var pinned = []string{"Yue8IvXoN7LpmCXl9/NG7eDQpgmiZuRP1bIZ0cZJS9U=", "HcecZr9+UMveGOuhE5vDR/3IyoXf+a/y7RNb5TCtmJA="}

func PinnedKeys() []ed25519.PublicKey {
	keys := make([]ed25519.PublicKey, 0, len(pinned))
	for _, text := range pinned {
		key, err := base64.StdEncoding.DecodeString(text)
		if err == nil && len(key) == ed25519.PublicKeySize {
			keys = append(keys, ed25519.PublicKey(key))
		}
	}
	return keys
}

func PinnedCount() int { return len(pinned) }

type Source struct {
	Base   string
	Client *http.Client
	Keys   []ed25519.PublicKey
	Hosts  []string
	Target Target
	Now    func() time.Time

	stall time.Duration
}

func NewSource() (Source, error) {
	policy, err := egress.Parse("public")
	if err != nil {
		return Source{}, err
	}
	return Source{
		Base:   DefaultBase,
		Client: policy.Client(requestTimeout),
		Keys:   PinnedKeys(),
		Hosts:  DefaultRedirectHosts,
		Target: Target{runtime.GOOS, runtime.GOARCH},
		Now:    time.Now,
	}, nil
}

type Release struct {
	Version string
	File    File
	Signed  bool
	KeyID   string
}

func (s Source) Signing() bool { return len(s.Keys) > 0 }

func (s Source) base() (*url.URL, error) {
	u, err := url.Parse(s.Base)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fail(CodeUnreachable, err, "the release address is not an https address")
	}
	return u, nil
}

func (s Source) checkRedirect(req *http.Request, via []*http.Request) error {
	base, err := s.base()
	if err != nil {
		return err
	}
	switch {
	case len(via) > maxRedirects:
		return fail(CodeRedirect, nil, "too many redirects")
	case req.URL.Scheme != "https" || req.URL.User != nil:
		return fail(CodeRedirect, nil, "a redirect left https")
	case !slices.Contains(s.Hosts, req.URL.Host) && req.URL.Host != base.Host:
		return fail(CodeRedirect, nil, "a redirect went to another host")
	case req.URL.Host == base.Host && !strings.HasPrefix(req.URL.Path, strings.TrimSuffix(base.Path, "/")+"/download/"):
		return fail(CodeRedirect, nil, "a redirect left the release downloads")
	}
	return nil
}

func (s Source) client() *http.Client {
	c := *s.Client
	c.CheckRedirect = s.checkRedirect
	return &c
}

func (s Source) latestURL(name string) string {
	return strings.TrimSuffix(s.Base, "/") + "/latest/download/" + name
}

func (s Source) versionURL(version, name string) string {
	return strings.TrimSuffix(s.Base, "/") + "/download/" + version + "/" + name
}

func (s Source) open(ctx context.Context, address string) (*http.Response, error) {
	if _, err := s.base(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, fail(CodeUnreachable, err, "the request could not be made")
	}
	resp, err := s.client().Do(req)
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			return nil, e
		}
		return nil, fail(CodeUnreachable, err, "the release could not be read")
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, fail(CodeUnreachable, errNotThere, "the release answered %d", resp.StatusCode)
		}
		return nil, fail(CodeUnreachable, nil, "the release answered %d", resp.StatusCode)
	}
	return resp, nil
}

func (s Source) read(ctx context.Context, address string, limit int64) ([]byte, error) {
	resp, err := s.open(ctx, address)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fail(CodeUnreachable, err, "the release could not be read")
	}
	if int64(len(body)) > limit {
		return nil, fail(CodeTooLarge, nil, "an answer is larger than its limit")
	}
	return body, nil
}

func (s Source) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}

func (s Source) Latest(ctx context.Context) (Release, error) {
	if !s.Target.Supported() {
		return Release{}, fail(CodeUnsupported, nil, "no release is built for %s/%s", s.Target.OS, s.Target.Arch)
	}
	if s.Signing() {
		return s.latestSigned(ctx)
	}
	return s.latestUnsigned(ctx)
}

func (s Source) latestSigned(ctx context.Context) (Release, error) {
	raw, err := s.read(ctx, s.latestURL(ManifestName), MaxManifestBytes)
	if err != nil {
		return Release{}, err
	}
	signature, err := s.read(ctx, s.latestURL(SignatureName), MaxSignatureBytes)
	if err != nil {
		return Release{}, err
	}
	keyID, err := VerifySignature(s.Keys, raw, signature)
	if err != nil {
		return Release{}, err
	}
	manifest, err := ParseManifest(raw, s.now())
	if err != nil {
		return Release{}, err
	}
	file, ok := manifest.FileFor(s.Target)
	if !ok {
		return Release{}, fail(CodeMissingFile, nil, "the release has no archive for %s/%s", s.Target.OS, s.Target.Arch)
	}
	return Release{Version: manifest.Version, File: file, Signed: true, KeyID: keyID}, nil
}

var archivePattern = regexp.MustCompile(`^taskto-node_(v[0-9.]+)_([a-z0-9]+)_([a-z0-9]+)\.(tar\.gz|zip)$`)

func (s Source) latestUnsigned(ctx context.Context) (Release, error) {
	raw, err := s.read(ctx, s.latestURL(SumsName), MaxSumsBytes)
	if err != nil {
		return Release{}, err
	}
	sums, err := ParseSums(raw)
	if err != nil {
		return Release{}, err
	}
	var found []Release
	for name, hash := range sums {
		groups := archivePattern.FindStringSubmatch(name)
		if groups == nil || groups[2] != s.Target.OS || groups[3] != s.Target.Arch {
			continue
		}
		if _, ok := ParseVersion(groups[1]); !ok || name != ArchiveName(groups[1], s.Target) {
			return Release{}, fail(CodeManifestInvalid, nil, "an archive name is not valid")
		}
		found = append(found, Release{Version: groups[1], File: File{Name: name, OS: s.Target.OS, Arch: s.Target.Arch, SHA256: hash}})
	}
	if len(found) != 1 {
		return Release{}, fail(CodeMissingFile, nil, "SHA256SUMS has %d archives for %s/%s", len(found), s.Target.OS, s.Target.Arch)
	}
	return found[0], nil
}

type Verdict int

const (
	Current Verdict = iota
	Newer
)

func Judge(running string, offered Release) (Verdict, error) {
	have, ok := ParseVersion(running)
	if !ok {
		return Current, fail(CodeDevBuild, nil, "this build is not a release (%s), so it is not updated", running)
	}
	next, ok := ParseVersion(offered.Version)
	if !ok {
		return Current, fail(CodeManifestInvalid, nil, "the offered version is not valid")
	}
	switch {
	case next.Major != have.Major:
		return Current, fail(CodeMajorChange, nil, "%s is another major version than %s: update it by hand", offered.Version, running)
	case next.Compare(have) < 0:
		return Current, fail(CodeDowngrade, nil, "%s is older than %s", offered.Version, running)
	case next.Compare(have) == 0:
		return Current, nil
	}
	return Newer, nil
}

func (s Source) fetchArchive(ctx context.Context, rel Release, dst io.Writer) (string, error) {
	resp, err := s.open(ctx, s.versionURL(rel.Version, rel.File.Name))
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	limit := int64(MaxArchiveBytes)
	if rel.File.Size > 0 {
		limit = rel.File.Size
	}
	sum := newHash()
	n, err := io.Copy(io.MultiWriter(dst, sum), io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return "", fail(CodeUnreachable, err, "the archive could not be read")
	}
	switch {
	case n > limit && rel.File.Size == 0:
		return "", fail(CodeTooLarge, nil, "the archive is larger than its limit")
	case rel.File.Size > 0 && n != rel.File.Size:
		return "", fail(CodeSizeMismatch, nil, "the archive is %d bytes, the manifest says %d", n, rel.File.Size)
	}
	got := hexOf(sum)
	if got != rel.File.SHA256 {
		return "", fail(CodeHashMismatch, nil, "the archive's SHA-256 is not the one the release lists")
	}
	return got, nil
}

func describe(rel Release) string {
	if rel.Signed {
		return fmt.Sprintf("%s (signed, key %s)", rel.Version, rel.KeyID)
	}
	return rel.Version + " (not signed)"
}

func (r Release) String() string { return describe(r) }

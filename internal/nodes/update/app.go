package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"time"
)

const (
	AppProduct       = "taskto-desktop"
	AppManifestName  = "desktop-manifest.json"
	AppSignatureName = "desktop-manifest.json.sig"
	AppSumsName      = "desktop-SHA256SUMS"

	appSignatureContext = "taskto-desktop manifest\n"
)

type AppKind string

const (
	AppImage AppKind = "appimage"
	AppDeb   AppKind = "deb"
	AppSetup AppKind = "setup"
	AppDmg   AppKind = "dmg"
)

type AppPackage struct {
	Kind   AppKind
	Target Target
}

var AppPackages = []AppPackage{
	{AppImage, Target{"linux", "amd64"}},
	{AppImage, Target{"linux", "arm64"}},
	{AppDeb, Target{"linux", "amd64"}},
	{AppDeb, Target{"linux", "arm64"}},
	{AppSetup, Target{"windows", "amd64"}},
	{AppSetup, Target{"windows", "arm64"}},
	{AppDmg, Target{"darwin", "arm64"}},
}

func (p AppPackage) Name(version string) string {
	arch := p.Target.Arch
	if arch == "amd64" {
		arch = "x64"
	}
	name := AppProduct + "_" + version + "_"
	switch p.Kind {
	case AppImage:
		return name + "linux_" + arch + ".AppImage"
	case AppDeb:
		return name + "linux_" + arch + ".deb"
	case AppSetup:
		return name + "windows_" + arch + "_setup.exe"
	case AppDmg:
		return name + "macos_" + arch + ".dmg"
	}
	return ""
}

type AppFile struct {
	Kind AppKind `json:"kind"`
	File
}

type AppManifest struct {
	Product     string    `json:"product"`
	Version     string    `json:"version"`
	Protocol    int       `json:"protocol"`
	PublishedAt string    `json:"published_at"`
	ExpiresAt   string    `json:"expires_at"`
	Files       []AppFile `json:"files"`
}

func SignApp(key ed25519.PrivateKey, raw []byte) []byte {
	return Sign(key, appSigned(raw))
}

func VerifyAppSignature(keys []ed25519.PublicKey, raw, signature []byte) (string, error) {
	return VerifySignature(keys, appSigned(raw), signature)
}

func appSigned(raw []byte) []byte { return append([]byte(appSignatureContext), raw...) }

func ParseAppManifest(raw []byte, now time.Time) (AppManifest, error) {
	var m AppManifest
	if err := decodeStrict(raw, &m); err != nil {
		return AppManifest{}, fail(CodeManifestInvalid, err, "the app's manifest is not valid")
	}
	if m.Product != AppProduct {
		return AppManifest{}, fail(CodeProduct, nil, "the manifest is not the desktop app's")
	}
	if _, ok := ParseVersion(m.Version); !ok {
		return AppManifest{}, fail(CodeManifestInvalid, nil, "the version is not vMAJOR.MINOR.PATCH")
	}
	if m.Protocol != Protocol {
		return AppManifest{}, fail(CodeProtocol, nil, "the release speaks protocol %d, this program protocol %d", m.Protocol, Protocol)
	}
	if err := checkTimes(m.PublishedAt, m.ExpiresAt, now); err != nil {
		return AppManifest{}, err
	}
	if len(m.Files) == 0 || len(m.Files) > maxFiles {
		return AppManifest{}, fail(CodeManifestInvalid, nil, "the file list has no entry or too many")
	}
	seen := map[string]bool{}
	for _, f := range m.Files {
		pkg := AppPackage{f.Kind, Target{f.OS, f.Arch}}
		if !slices.Contains(AppPackages, pkg) || f.Name != pkg.Name(m.Version) {
			return AppManifest{}, fail(CodeManifestInvalid, nil, "%q is not a package of the app", f.Name)
		}
		if !hashPattern.MatchString(f.SHA256) || f.Size < 1 || f.Size > MaxArchiveBytes {
			return AppManifest{}, fail(CodeManifestInvalid, nil, "%q has a size or a hash that is not valid", f.Name)
		}
		if seen[f.Name] {
			return AppManifest{}, fail(CodeManifestInvalid, nil, "%q is listed twice", f.Name)
		}
		seen[f.Name] = true
	}
	return m, nil
}

func (m AppManifest) FileFor(p AppPackage) (AppFile, bool) {
	i := slices.IndexFunc(m.Files, func(f AppFile) bool { return f.Kind == p.Kind && f.OS == p.Target.OS && f.Arch == p.Target.Arch })
	if i < 0 {
		return AppFile{}, false
	}
	return m.Files[i], true
}

type SignedApp struct {
	Manifest  []byte `json:"manifest"`
	Signature []byte `json:"signature"`
}

func (s Source) LatestApp(ctx context.Context, kind AppKind) (Release, SignedApp, error) {
	signed, err := s.fetchSignedApp(ctx)
	if err != nil {
		return Release{}, SignedApp{}, err
	}
	rel, err := s.ReadApp(signed, kind)
	return rel, signed, err
}

func (s Source) fetchSignedApp(ctx context.Context) (SignedApp, error) {
	if !s.Signing() {
		return SignedApp{}, fail(CodeSignatureInvalid, nil, "this build pins no key, so it takes no update")
	}
	raw, err := s.read(ctx, s.latestURL(AppManifestName), MaxManifestBytes)
	if errors.Is(err, errNotThere) {
		return SignedApp{}, fail(CodeNoPackages, nil, "the latest release has no packages of the app")
	}
	if err != nil {
		return SignedApp{}, err
	}
	signature, err := s.read(ctx, s.latestURL(AppSignatureName), MaxSignatureBytes)
	return SignedApp{raw, signature}, err
}

func (s Source) ReadApp(signed SignedApp, kind AppKind) (Release, error) {
	keyID, err := VerifyAppSignature(s.Keys, signed.Manifest, signed.Signature)
	if err != nil {
		return Release{}, err
	}
	manifest, err := ParseAppManifest(signed.Manifest, s.now())
	if err != nil {
		return Release{}, err
	}
	file, ok := manifest.FileFor(AppPackage{kind, s.Target})
	if !ok {
		return Release{}, fail(CodeMissingFile, nil, "the release has no %s for %s/%s", kind, s.Target.OS, s.Target.Arch)
	}
	return Release{Version: manifest.Version, File: file.File, Signed: true, KeyID: keyID}, nil
}

var previewPattern = regexp.MustCompile(`^0\.0\.0-preview\.[1-9][0-9]{0,4}\.g[0-9a-f]{12}$`)

func JudgeApp(running string, offered Release) (Verdict, error) {
	if !previewPattern.MatchString(running) {
		return Judge(running, offered)
	}
	if _, ok := ParseVersion(offered.Version); !ok {
		return Current, fail(CodeManifestInvalid, nil, "the offered version is not valid")
	}
	return Newer, nil
}

func (s Source) FetchFile(ctx context.Context, rel Release, root *os.Root, name string) error {
	temp := name + ".part"
	if err := root.Remove(temp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	err = s.fetchSlowly(ctx, rel, file)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = VerifyStaged(root, temp, rel.File.SHA256)
	}
	if err == nil {
		err = root.Rename(temp, name)
	}
	if err != nil {
		_ = root.Remove(temp)
	}
	return err
}

type progress struct {
	dst   io.Writer
	moved func()
}

func (p progress) Write(data []byte) (int, error) {
	p.moved()
	return p.dst.Write(data)
}

func (s Source) fetchSlowly(ctx context.Context, rel Release, dst io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	stall := s.stall
	if stall == 0 {
		stall = stallTimeout
	}
	watchdog := time.AfterFunc(stall, cancel)
	defer watchdog.Stop()
	patient := *s.Client
	patient.Timeout = 0
	s.Client = &patient
	_, err := s.fetchArchive(ctx, rel, progress{dst, func() { watchdog.Reset(stall) }})
	return err
}

func PackApp(key ed25519.PrivateKey, version string, packages *os.Root, which []AppPackage, now time.Time) (raw, signature, sums []byte, err error) {
	at := now.UTC()
	manifest := AppManifest{
		Product: AppProduct, Version: version, Protocol: Protocol,
		PublishedAt: at.Format(timeLayout), ExpiresAt: at.Add(manifestLifetime).Format(timeLayout),
	}
	var files []File
	for _, pkg := range which {
		entry, err := appEntry(packages, pkg, version)
		if err != nil {
			return nil, nil, nil, err
		}
		manifest.Files = append(manifest.Files, entry)
		files = append(files, entry.File)
	}
	raw, err = json.Marshal(manifest)
	if err != nil {
		return nil, nil, nil, err
	}
	if _, err := ParseAppManifest(raw, at); err != nil {
		return nil, nil, nil, err
	}
	return raw, SignApp(key, raw), FormatSums(files), nil
}

func appEntry(packages *os.Root, pkg AppPackage, version string) (AppFile, error) {
	name := pkg.Name(version)
	file, err := packages.Open(name)
	if err != nil {
		return AppFile{}, fmt.Errorf("the package %s is missing: %w", name, err)
	}
	defer func() { _ = file.Close() }()
	sum := sha256.New()
	size, err := io.Copy(sum, file)
	if err != nil {
		return AppFile{}, err
	}
	return AppFile{pkg.Kind, File{Name: name, OS: pkg.Target.OS, Arch: pkg.Target.Arch, Size: size, SHA256: hex.EncodeToString(sum.Sum(nil))}}, nil
}

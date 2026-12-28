package update

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const appVersion = "v1.3.0"

func appPackagesIn(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	for _, pkg := range AppPackages {
		if err := os.WriteFile(filepath.Join(dir, pkg.Name(version)), []byte("package "+pkg.Name(version)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func (f *fixture) publishApp(mutate func(*AppManifest)) {
	f.t.Helper()
	dir := appPackagesIn(f.t, appVersion)
	root, err := os.OpenRoot(dir)
	if err != nil {
		f.t.Fatal(err)
	}
	defer root.Close()
	raw, _, _, err := PackApp(f.priv, appVersion, root, AppPackages, time.Now())
	if err != nil {
		f.t.Fatal(err)
	}
	var m AppManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		f.t.Fatal(err)
	}
	if mutate != nil {
		mutate(&m)
	}
	if raw, err = json.Marshal(m); err != nil {
		f.t.Fatal(err)
	}
	f.files[AppManifestName], f.files[AppSignatureName] = raw, SignApp(f.priv, raw)
	for _, pkg := range AppPackages {
		f.files[pkg.Name(appVersion)] = []byte("package " + pkg.Name(appVersion))
	}
	f.latest = appVersion
}

func TestASlowDownloadMayTakeLongerThanARequestButNotStandStill(t *testing.T) {
	t.Parallel()
	for _, stands := range []bool{false, true} {
		body := []byte(strings.Repeat("x", 10))
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			for i := range body {
				_, _ = w.Write(body[i : i+1])
				_ = http.NewResponseController(w).Flush()
				if stands && i == 2 {
					<-r.Context().Done()
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
		}))
		t.Cleanup(server.Close)
		client := server.Client()
		client.Timeout = 500 * time.Millisecond
		sum := sha256.Sum256(body)
		rel := Release{Version: appVersion, File: File{Name: "a", Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])}}
		s := Source{Base: server.URL + "/releases", Client: client, Now: time.Now, stall: 2 * time.Second}
		begun := time.Now()
		err := s.FetchFile(t.Context(), rel, tempRoot(t), "package")
		if stands {
			if CodeOf(err) != CodeUnreachable || time.Since(begun) > 20*time.Second {
				t.Errorf("a download that stood still: %v after %s", err, time.Since(begun))
			}
		} else if err != nil {
			t.Errorf("a slow download failed: %v", err)
		}
	}
}

func TestTheAppsReleaseIsReadAndItsPackageFetched(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publishApp(nil)
	s := f.source(f.pub)
	rel, _, err := s.LatestApp(t.Context(), AppImage)
	if err != nil || rel.Version != appVersion || rel.File.Name != "taskto-desktop_v1.3.0_linux_x64.AppImage" || !rel.Signed {
		t.Fatalf("%+v, %v", rel, err)
	}
	root := tempRoot(t)
	if err := s.FetchFile(t.Context(), rel, root, "package"); err != nil {
		t.Fatal(err)
	}
	if got, err := root.ReadFile("package"); err != nil || string(got) != "package "+rel.File.Name {
		t.Fatalf("%q, %v", got, err)
	}
}

func TestAKeptReleaseIsCheckedAgainLikeANewOne(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publishApp(nil)
	s := f.source(f.pub)
	rel, signed, err := s.LatestApp(t.Context(), AppImage)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.ReadApp(signed, AppImage); err != nil || again != rel {
		t.Fatalf("%+v, %v", again, err)
	}
	other := signed
	other.Manifest = append(slices.Clone(signed.Manifest), '\n')
	if _, err := s.ReadApp(other, AppImage); CodeOf(err) != CodeSignatureInvalid {
		t.Errorf("other bytes: %v", err)
	}
	if _, err := f.source().ReadApp(signed, AppImage); CodeOf(err) != CodeSignatureInvalid {
		t.Errorf("no key: %v", err)
	}
	if _, err := s.ReadApp(SignedApp{}, AppImage); CodeOf(err) != CodeSignatureInvalid {
		t.Errorf("nothing kept: %v", err)
	}
	s.Now = func() time.Time { return time.Now().Add(20 * 365 * 24 * time.Hour) }
	if _, err := s.ReadApp(signed, AppImage); CodeOf(err) != CodeExpired {
		t.Errorf("years later: %v", err)
	}
}

func TestAPackageThatIsNotTheSignedOneIsNeverKept(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		served func([]byte) []byte
		want   Code
	}{
		"truncated":     {func(b []byte) []byte { return b[:len(b)-1] }, CodeSizeMismatch},
		"longer":        {func(b []byte) []byte { return append(slices.Clone(b), 'x') }, CodeSizeMismatch},
		"another file":  {func(b []byte) []byte { return bytes.Repeat([]byte("x"), len(b)) }, CodeHashMismatch},
		"nothing there": {func([]byte) []byte { return nil }, CodeSizeMismatch},
	} {
		f := newFixture(t)
		f.publishApp(nil)
		s := f.source(f.pub)
		rel, _, err := s.LatestApp(t.Context(), AppImage)
		if err != nil {
			t.Fatal(err)
		}
		f.files[rel.File.Name] = c.served(f.files[rel.File.Name])
		root := tempRoot(t)
		err = s.FetchFile(t.Context(), rel, root, "package")
		if CodeOf(err) != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
		if left, _ := os.ReadDir(root.Name()); len(left) != 0 {
			t.Errorf("%s: %d files were kept", name, len(left))
		}
	}
}

func TestAManifestTheAppMustNotTakeIsRefused(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		mutate func(*AppManifest)
		want   Code
	}{
		"another product": {func(m *AppManifest) { m.Product = "taskto-node" }, CodeProduct},
		"no product":      {func(m *AppManifest) { m.Product = "" }, CodeProduct},
		"expired": {func(m *AppManifest) {
			m.PublishedAt, m.ExpiresAt = "2020-01-01T00:00:00Z", time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
		}, CodeExpired},
		"another protocol": {func(m *AppManifest) { m.Protocol++ }, CodeProtocol},
		"a preview":        {func(m *AppManifest) { m.Version = "0.0.0-preview.7.g0123456789ab" }, CodeManifestInvalid},
		"another name":     {func(m *AppManifest) { m.Files[0].Name = "../" + m.Files[0].Name }, CodeManifestInvalid},
		"another system":   {func(m *AppManifest) { m.Files[0].OS = "windows" }, CodeManifestInvalid},
		"twice the same":   {func(m *AppManifest) { m.Files[1] = m.Files[0] }, CodeManifestInvalid},
		"no hash":          {func(m *AppManifest) { m.Files[0].SHA256 = "" }, CodeManifestInvalid},
		"no size":          {func(m *AppManifest) { m.Files[0].Size = 0 }, CodeManifestInvalid},
		"no such package":  {func(m *AppManifest) { m.Files = m.Files[1:] }, CodeMissingFile},
	} {
		f := newFixture(t)
		f.publishApp(c.mutate)
		if _, _, err := f.source(f.pub).LatestApp(t.Context(), AppImage); CodeOf(err) != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
}

func TestOnlyAPinnedKeysSignatureOfTheseBytesIsTaken(t *testing.T) {
	t.Parallel()
	other, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	f.publishApp(nil)
	if _, _, err := f.source(other).LatestApp(t.Context(), AppImage); CodeOf(err) != CodeSignatureInvalid {
		t.Errorf("another key: %v", err)
	}
	if _, _, err := f.source().LatestApp(t.Context(), AppImage); CodeOf(err) != CodeSignatureInvalid {
		t.Errorf("no key: %v", err)
	}
	f.files[AppManifestName] = append(f.files[AppManifestName], '\n')
	if _, _, err := f.source(f.pub).LatestApp(t.Context(), AppImage); CodeOf(err) != CodeSignatureInvalid {
		t.Errorf("other bytes: %v", err)
	}
}

func TestANodesManifestIsNeverTheAppsNorTheReverse(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publish(release{version: "v1.9.0", program: []byte("node")})
	f.publishApp(nil)
	node, nodeSignature := f.files[ManifestName], f.files[SignatureName]
	app, appSignature := f.files[AppManifestName], f.files[AppSignatureName]
	keys := []ed25519.PublicKey{f.pub}
	if _, err := VerifyAppSignature(keys, node, nodeSignature); CodeOf(err) != CodeSignatureInvalid {
		t.Errorf("the node's signature is the app's: %v", err)
	}
	if _, err := VerifySignature(keys, app, appSignature); CodeOf(err) != CodeSignatureInvalid {
		t.Errorf("the app's signature is the node's: %v", err)
	}
	if _, err := ParseAppManifest(node, time.Now()); CodeOf(err) != CodeProduct {
		t.Errorf("the node's manifest is read as the app's: %v", err)
	}
	if _, err := ParseManifest(app, time.Now()); CodeOf(err) != CodeManifestInvalid {
		t.Errorf("the app's manifest is read as the node's: %v", err)
	}
	f.files[AppManifestName], f.files[AppSignatureName] = node, nodeSignature
	if _, _, err := f.source(f.pub).LatestApp(t.Context(), AppImage); CodeOf(err) != CodeSignatureInvalid {
		t.Errorf("the app took the node's manifest: %v", err)
	}
	f.files[ManifestName], f.files[SignatureName] = app, appSignature
	if _, err := f.source(f.pub).Latest(t.Context()); CodeOf(err) != CodeSignatureInvalid {
		t.Errorf("the node took the app's manifest: %v", err)
	}
}

func TestAReleaseWithoutPackagesOfTheAppIsToldApart(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publish(release{version: "v1.2.3", program: []byte("node")})
	if _, _, err := f.source(f.pub).LatestApp(t.Context(), AppImage); CodeOf(err) != CodeNoPackages {
		t.Fatalf("%v", err)
	}
	f.publishApp(nil)
	delete(f.files, AppSignatureName)
	if _, _, err := f.source(f.pub).LatestApp(t.Context(), AppImage); CodeOf(err) != CodeUnreachable {
		t.Fatalf("a manifest without its signature: %v", err)
	}
	f.server.Close()
	if _, _, err := f.source(f.pub).LatestApp(t.Context(), AppImage); CodeOf(err) != CodeUnreachable {
		t.Fatalf("no server: %v", err)
	}
}

func TestTheAppNeverGoesBackAndAPreviewTakesTheFirstRelease(t *testing.T) {
	t.Parallel()
	const preview = "0.0.0-preview.57.g0123456789ab"
	for _, c := range []struct {
		running, offered string
		verdict          Verdict
		code             Code
	}{
		{"v1.2.3", "v1.2.4", Newer, ""},
		{"v1.2.3", "v1.2.3", Current, ""},
		{"v1.2.3", "v1.2.2", Current, CodeDowngrade},
		{"v1.2.3", "v2.0.0", Current, CodeMajorChange},
		{"dev", "v1.2.3", Current, CodeDevBuild},
		{"", "v1.2.3", Current, CodeDevBuild},
		{"0.0.0-preview.x", "v1.2.3", Current, CodeDevBuild},
		{preview, "v0.1.0", Newer, ""},
		{preview, "v3.0.0", Newer, ""},
		{preview, "0.0.0-preview.58.g0123456789ab", Current, CodeManifestInvalid},
	} {
		verdict, err := JudgeApp(c.running, Release{Version: c.offered})
		if verdict != c.verdict || CodeOf(err) != c.code {
			t.Errorf("%s to %s: %v, %v", c.running, c.offered, verdict, err)
		}
	}
}

func TestTheReleaseSignsExactlyTheSevenPackages(t *testing.T) {
	t.Parallel()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	run := func(dir, key string, pins ...ed25519.PublicKey) (string, error) {
		var out bytes.Buffer
		err := runPack([]string{"app", "-version", appVersion, "-packages", dir, "-key-env", "KEY"}, &out, &out, func(string) string { return key }, time.Now, pins)
		return out.String(), err
	}
	dir := appPackagesIn(t, appVersion)
	names, err := run(dir, keyText(priv), pub)
	if err != nil {
		t.Fatal(err)
	}
	listed := strings.Fields(names)
	if len(listed) != 10 || listed[9] != AppManifestName {
		t.Errorf("listed %q: the manifest must be the last to be uploaded", listed)
	}
	raw, err := os.ReadFile(filepath.Join(dir, AppManifestName))
	if err != nil {
		t.Fatal(err)
	}
	signature, err := os.ReadFile(filepath.Join(dir, AppSignatureName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyAppSignature([]ed25519.PublicKey{pub}, raw, signature); err != nil {
		t.Error(err)
	}
	if m, err := ParseAppManifest(raw, time.Now()); err != nil || len(m.Files) != len(AppPackages) {
		t.Errorf("%+v, %v", m, err)
	}
	if _, err := run(dir, keyText(priv), pub); err == nil {
		t.Error("a directory with more than the packages was signed")
	}
	for name, refused := range map[string]func() error{
		"no key":        func() error { _, err := run(appPackagesIn(t, appVersion), "", pub); return err },
		"another key":   func() error { _, err := run(appPackagesIn(t, appVersion), keyText(priv), other); return err },
		"no pinned key": func() error { _, err := run(appPackagesIn(t, appVersion), keyText(priv)); return err },
		"one missing": func() error {
			dir := appPackagesIn(t, appVersion)
			if err := os.Remove(filepath.Join(dir, AppPackages[2].Name(appVersion))); err != nil {
				t.Fatal(err)
			}
			_, err := run(dir, keyText(priv), pub)
			return err
		},
		"another version": func() error { _, err := run(appPackagesIn(t, "v1.2.9"), keyText(priv), pub); return err },
	} {
		if refused() == nil {
			t.Errorf("%s: signed", name)
		}
	}
}

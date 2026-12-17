package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var linux = Target{"linux", "amd64"}

type release struct {
	version string
	program []byte
	extra   map[string][]byte
	mutate  func(*Manifest)
	expires time.Time
}

type fixture struct {
	t       *testing.T
	pub     ed25519.PublicKey
	priv    ed25519.PrivateKey
	files   map[string][]byte
	server  *httptest.Server
	latest  string
	redirTo string
	hits    []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, pub: pub, priv: priv, files: map[string][]byte{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		f.hits = append(f.hits, r.URL.Path)
		if name, ok := strings.CutPrefix(r.URL.Path, "/releases/latest/download/"); ok {
			if f.redirTo != "" {
				w.Header().Set("Location", f.redirTo)
				w.WriteHeader(http.StatusFound)
				return
			}
			w.Header().Set("Location", "/releases/download/"+f.latest+"/"+name)
			w.WriteHeader(http.StatusFound)
			return
		}
		name, ok := strings.CutPrefix(r.URL.Path, "/releases/download/")
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, file, _ := strings.Cut(name, "/")
		body, ok := f.files[file]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	})
	f.server = httptest.NewTLSServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fixture) publish(r release) Manifest {
	f.t.Helper()
	archive, err := Pack(linux, r.program)
	if err != nil {
		f.t.Fatal(err)
	}
	if r.extra != nil {
		members := map[string][]byte{"taskto": r.program}
		for k, v := range r.extra {
			members[k] = v
		}
		if archive, err = PackTarGz(members); err != nil {
			f.t.Fatal(err)
		}
	}
	sum := sha256.Sum256(archive)
	name := ArchiveName(r.version, linux)
	expires := r.expires
	if expires.IsZero() {
		expires = time.Now().Add(24 * time.Hour)
	}
	m := Manifest{
		Version: r.version, Protocol: Protocol,
		PublishedAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
		ExpiresAt:   expires.UTC().Format(time.RFC3339),
		Files:       []File{{Name: name, OS: "linux", Arch: "amd64", Size: int64(len(archive)), SHA256: hex.EncodeToString(sum[:])}},
	}
	if r.mutate != nil {
		r.mutate(&m)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		f.t.Fatal(err)
	}
	f.files[ManifestName] = raw
	f.files[SignatureName] = Sign(f.priv, raw)
	f.files[name] = archive
	f.files[SumsName] = FormatSums(m.Files)
	f.latest = r.version
	return m
}

func (f *fixture) source(keys ...ed25519.PublicKey) Source {
	return Source{
		Base:   f.server.URL + "/releases",
		Client: f.server.Client(),
		Keys:   keys,
		Hosts:  nil,
		Target: linux,
		Now:    time.Now,
	}
}

func wantCode(t *testing.T, err error, code Code) {
	t.Helper()
	if CodeOf(err) != code {
		t.Fatalf("error = %v, want code %s", err, code)
	}
}

func TestSignedReleaseIsAcceptedAndStaged(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publish(release{version: "v1.2.3", program: []byte("new program")})
	s := f.source(f.pub)
	rel, err := s.Latest(context.Background())
	if err != nil || rel.Version != "v1.2.3" || !rel.Signed {
		t.Fatalf("Latest = %+v, %v", rel, err)
	}
	root := tempRoot(t)
	staged, err := s.Stage(context.Background(), rel, root)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("new program"))
	if staged.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("staged hash = %s", staged.SHA256)
	}
	body, err := root.ReadFile("taskto.new")
	if err != nil || string(body) != "new program" {
		t.Fatalf("taskto.new = %q, %v", body, err)
	}
	info, _ := root.Stat("taskto.new")
	if info.Mode().Perm() != 0o700 {
		t.Errorf("mode = %v, want 0700", info.Mode().Perm())
	}
	entries, _ := os.ReadDir(root.Name())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".archive-") {
			t.Errorf("%s was left behind", e.Name())
		}
	}
}

func TestSignatureFailuresAreRefusedBeforeTheManifestIsRead(t *testing.T) {
	t.Parallel()
	otherPub, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	for name, tc := range map[string]struct {
		prepare func(f *fixture)
		keys    func(f *fixture) []ed25519.PublicKey
		code    Code
	}{
		"another key signed it": {func(f *fixture) {
			f.files[SignatureName] = Sign(otherPriv, f.files[ManifestName])
		}, func(f *fixture) []ed25519.PublicKey { return []ed25519.PublicKey{f.pub} }, CodeSignatureInvalid},
		"the manifest was changed after signing": {func(f *fixture) {
			f.files[ManifestName] = append([]byte(" "), f.files[ManifestName]...)
		}, func(f *fixture) []ed25519.PublicKey { return []ed25519.PublicKey{f.pub} }, CodeSignatureInvalid},
		"the signature is not base64": {func(f *fixture) {
			f.files[SignatureName] = []byte("not a signature")
		}, func(f *fixture) []ed25519.PublicKey { return []ed25519.PublicKey{f.pub} }, CodeSignatureInvalid},
		"there is no signature": {func(f *fixture) {
			delete(f.files, SignatureName)
		}, func(f *fixture) []ed25519.PublicKey { return []ed25519.PublicKey{f.pub} }, CodeUnreachable},
		"the second pinned key signed it": {func(f *fixture) {
			f.files[SignatureName] = Sign(otherPriv, f.files[ManifestName])
		}, func(f *fixture) []ed25519.PublicKey { return []ed25519.PublicKey{f.pub, otherPub} }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.publish(release{version: "v1.2.3", program: []byte("x")})
			tc.prepare(f)
			_, err := f.source(tc.keys(f)...).Latest(context.Background())
			if tc.code == "" {
				if err != nil {
					t.Fatalf("Latest = %v", err)
				}
				return
			}
			wantCode(t, err, tc.code)
		})
	}
}

func TestAnUnparsableManifestIsNeverReadWhenTheSignatureFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publish(release{version: "v1.2.3", program: []byte("x")})
	f.files[ManifestName] = []byte("{not json")
	_, err := f.source(f.pub).Latest(context.Background())
	wantCode(t, err, CodeSignatureInvalid)
}

func TestManifestRules(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		mutate  func(*Manifest)
		expires time.Time
		code    Code
	}{
		"expired":           {expires: time.Now().Add(-time.Minute), code: CodeExpired},
		"another protocol":  {mutate: func(m *Manifest) { m.Protocol = 2 }, code: CodeProtocol},
		"a bad version":     {mutate: func(m *Manifest) { m.Version = "1.2.3" }, code: CodeManifestInvalid},
		"a leading zero":    {mutate: func(m *Manifest) { m.Version = "v01.2.3" }, code: CodeManifestInvalid},
		"no files":          {mutate: func(m *Manifest) { m.Files = nil }, code: CodeManifestInvalid},
		"a short hash":      {mutate: func(m *Manifest) { m.Files[0].SHA256 = "abc" }, code: CodeManifestInvalid},
		"a listed twice":    {mutate: func(m *Manifest) { m.Files = append(m.Files, m.Files[0]) }, code: CodeManifestInvalid},
		"a foreign archive": {mutate: func(m *Manifest) { m.Files[0].Name = "evil.tar.gz" }, code: CodeManifestInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.publish(release{version: "v1.2.3", program: []byte("x"), mutate: tc.mutate, expires: tc.expires})
			_, err := f.source(f.pub).Latest(context.Background())
			wantCode(t, err, tc.code)
		})
	}
}

func TestUnknownManifestFieldsAreRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publish(release{version: "v1.2.3", program: []byte("x")})
	raw := strings.Replace(string(f.files[ManifestName]), `{"version"`, `{"command":"rm","version"`, 1)
	f.files[ManifestName] = []byte(raw)
	f.files[SignatureName] = Sign(f.priv, f.files[ManifestName])
	_, err := f.source(f.pub).Latest(context.Background())
	wantCode(t, err, CodeManifestInvalid)
}

func TestJudgeNeverDowngradesNorChangesMajorNorUpdatesADevBuild(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		running, offered string
		verdict          Verdict
		code             Code
	}{
		"newer patch":    {"v1.2.3", "v1.2.4", Newer, ""},
		"newer minor":    {"v1.2.3", "v1.3.0", Newer, ""},
		"the same":       {"v1.2.3", "v1.2.3", Current, ""},
		"older patch":    {"v1.2.3", "v1.2.2", Current, CodeDowngrade},
		"older minor":    {"v1.3.0", "v1.2.9", Current, CodeDowngrade},
		"another major":  {"v1.2.3", "v2.0.0", Current, CodeMajorChange},
		"an older major": {"v2.0.0", "v1.9.9", Current, CodeMajorChange},
		"dev":            {"dev", "v1.2.4", Current, CodeDevBuild},
		"a commit":       {"0123abcd", "v1.2.4", Current, CodeDevBuild},
		"empty":          {"", "v1.2.4", Current, CodeDevBuild},
		"ten over nine":  {"v1.9.0", "v1.10.0", Newer, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			verdict, err := Judge(tc.running, Release{Version: tc.offered})
			if CodeOf(err) != tc.code || verdict != tc.verdict {
				t.Fatalf("Judge(%q, %q) = %v, %v; want %v, %q", tc.running, tc.offered, verdict, err, tc.verdict, tc.code)
			}
		})
	}
}

func TestOlder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		node, server string
		want         bool
	}{
		{"v1.2.3", "v1.2.4", true}, {"v1.2.4", "v1.2.4", false}, {"v1.3.0", "v1.2.4", false},
		{"dev", "v1.2.4", false}, {"v1.2.3", "dev", false}, {"unknown", "v1.0.0", false}, {"v1.9.0", "v1.10.0", true},
	} {
		if got := Older(tc.node, tc.server); got != tc.want {
			t.Errorf("Older(%q, %q) = %v, want %v", tc.node, tc.server, got, tc.want)
		}
	}
}

func TestAWrongHashOrSizeIsRefusedAndNothingIsStaged(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(m *Manifest)
		code   Code
	}{
		"hash":  {func(m *Manifest) { m.Files[0].SHA256 = strings.Repeat("0", 64) }, CodeHashMismatch},
		"size":  {func(m *Manifest) { m.Files[0].Size++ }, CodeSizeMismatch},
		"short": {func(m *Manifest) { m.Files[0].Size-- }, CodeSizeMismatch},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.publish(release{version: "v1.2.3", program: []byte("new program"), mutate: tc.change})
			s := f.source(f.pub)
			rel, err := s.Latest(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			root := tempRoot(t)
			_, err = s.Stage(context.Background(), rel, root)
			wantCode(t, err, tc.code)
			entries, _ := os.ReadDir(root.Name())
			if len(entries) != 0 {
				t.Errorf("left behind: %v", entries)
			}
		})
	}
}

func TestARedirectToAnotherHostIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publish(release{version: "v1.2.3", program: []byte("x")})
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("evil")) }))
	t.Cleanup(other.Close)
	f.redirTo = other.URL + "/manifest.json"
	_, err := f.source(f.pub).Latest(context.Background())
	wantCode(t, err, CodeRedirect)
}

func TestARedirectToAnAllowedAssetHostIsFollowed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publish(release{version: "v1.2.3", program: []byte("x")})
	address := f.server.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(address)
	transport := f.server.Client().Transport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	transport.TLSClientConfig.ServerName = "example.com"
	s := f.source(f.pub)
	s.Client = &http.Client{Transport: transport}
	s.Hosts = []string{"example.com:" + port}
	f.redirTo = "https://example.com:" + port + "/releases/download/v1.2.3/" + ManifestName
	if _, err := s.read(context.Background(), s.latestURL(ManifestName), MaxManifestBytes); err != nil {
		t.Fatalf("a redirect to an allowed host failed: %v", err)
	}
	f.redirTo = "https://other.example.com:" + port + "/releases/download/v1.2.3/" + ManifestName
	_, err := s.read(context.Background(), s.latestURL(ManifestName), MaxManifestBytes)
	wantCode(t, err, CodeRedirect)
}

func TestARedirectInsideTheReleaseHostThatLeavesTheDownloadsIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publish(release{version: "v1.2.3", program: []byte("x")})
	f.redirTo = "/elsewhere/manifest.json"
	_, err := f.source(f.pub).Latest(context.Background())
	wantCode(t, err, CodeRedirect)
}

func TestAnHTTPAddressIsRefused(t *testing.T) {
	t.Parallel()
	s := Source{Base: "http://example.invalid/releases", Client: http.DefaultClient, Keys: nil, Target: linux}
	_, err := s.Latest(context.Background())
	wantCode(t, err, CodeUnreachable)
}

func TestAnOversizedManifestIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publish(release{version: "v1.2.3", program: []byte("x")})
	f.files[ManifestName] = make([]byte, MaxManifestBytes+1)
	_, err := f.source(f.pub).Latest(context.Background())
	wantCode(t, err, CodeTooLarge)
}

func TestAnUnsupportedSystemHasNoRelease(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publish(release{version: "v1.2.3", program: []byte("x")})
	s := f.source(f.pub)
	s.Target = Target{"darwin", "amd64"}
	_, err := s.Latest(context.Background())
	wantCode(t, err, CodeUnsupported)
}

func TestUnsignedModeReadsTheSumsAndSaysItIsNotSigned(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	m := f.publish(release{version: "v1.2.3", program: []byte("new program")})
	s := f.source()
	rel, err := s.Latest(context.Background())
	if err != nil || rel.Signed || rel.Version != "v1.2.3" || rel.File.SHA256 != m.Files[0].SHA256 {
		t.Fatalf("Latest = %+v, %v", rel, err)
	}
	if !strings.Contains(rel.String(), "not signed") {
		t.Errorf("String = %q", rel.String())
	}
	root := tempRoot(t)
	if _, err := s.Stage(context.Background(), rel, root); err != nil {
		t.Fatal(err)
	}
	f.files[ArchiveName("v1.2.3", linux)] = []byte("tampered")
	_, err = s.Stage(context.Background(), rel, root)
	wantCode(t, err, CodeHashMismatch)
}

func TestAnArchiveWithAnUnexpectedMemberIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publish(release{version: "v1.2.3", program: []byte("x"), extra: map[string][]byte{"../evil": []byte("y")}})
	s := f.source(f.pub)
	rel, err := s.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	root := tempRoot(t)
	_, err = s.Stage(context.Background(), rel, root)
	wantCode(t, err, CodeArchiveInvalid)
	if _, err := root.Lstat("taskto.new"); err == nil {
		t.Error("taskto.new was left behind")
	}
}

func TestAnArchiveWithoutTheProgramIsRefused(t *testing.T) {
	t.Parallel()
	archive, err := PackTarGz(map[string][]byte{"readme": []byte("x")})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "a.tar.gz")
	if err := os.WriteFile(file, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	handle, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Close() }()
	err = Extract(handle, linux, func(string, io.Reader) error { return nil })
	wantCode(t, err, CodeArchiveInvalid)
}

func TestWindowsArchiveHoldsBothPrograms(t *testing.T) {
	t.Parallel()
	win := Target{"windows", "amd64"}
	archive, err := Pack(win, []byte("exe"))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "a.zip")
	if err := os.WriteFile(file, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	handle, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = handle.Close() }()
	var seen []string
	if err := Extract(handle, win, func(member string, _ io.Reader) error { seen = append(seen, member); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("members = %v", seen)
	}
}

func TestPinnedKeysAreValidAndAtMostTwo(t *testing.T) {
	t.Parallel()
	if PinnedCount() > MaxKeys {
		t.Fatalf("%d keys are pinned, at most %d", PinnedCount(), MaxKeys)
	}
	if len(PinnedKeys()) != PinnedCount() {
		t.Fatal("a pinned key is not a base64 Ed25519 public key")
	}
}

func TestVerifyStagedRefusesAnotherFile(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	if err := root.WriteFile("taskto.new", []byte("a"), 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("b"))
	wantCode(t, VerifyStaged(root, "taskto.new", hex.EncodeToString(sum[:])), CodeHashMismatch)
	wantCode(t, VerifyStaged(root, "missing", "x"), CodeNotStaged)
	good := sha256.Sum256([]byte("a"))
	if err := VerifyStaged(root, "taskto.new", hex.EncodeToString(good[:])); err != nil {
		t.Fatal(err)
	}
}

func TestSignedManifestRoundTripsThroughTheTools(t *testing.T) {
	t.Parallel()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	raw := []byte(`{"a":1}`)
	if _, err := VerifySignature([]ed25519.PublicKey{pub}, raw, Sign(priv, raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySignature([]ed25519.PublicKey{pub}, []byte(`{"a":2}`), Sign(priv, raw)); !errors.Is(err, err) || CodeOf(err) != CodeSignatureInvalid {
		t.Fatalf("err = %v", err)
	}
}

func TestSums(t *testing.T) {
	t.Parallel()
	good := strings.Repeat("a", 64)
	if _, err := ParseSums([]byte(good + "  taskto-node_v1.0.0_linux_amd64.tar.gz\n")); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", good + " one-space\n", "zz  name\n", good + "  a/b\n", good + "  x\n" + good + "  x\n"} {
		if _, err := ParseSums([]byte(bad)); err == nil {
			t.Errorf("ParseSums(%q) succeeded", bad)
		}
	}
}

func tempRoot(t *testing.T) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

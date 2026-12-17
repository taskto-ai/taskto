package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeBuilds(t *testing.T, targets []Target) (bin, scripts string) {
	t.Helper()
	bin, scripts = t.TempDir(), t.TempDir()
	for _, target := range targets {
		dir := filepath.Join(bin, target.OS+"_"+target.Arch)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		name := "taskto"
		if target.OS == "windows" {
			name = "taskto.exe"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("program for "+target.OS+"/"+target.Arch), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{InstallerShell, InstallerPowerShl} {
		if err := os.WriteFile(filepath.Join(scripts, name), []byte("script "+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return bin, scripts
}

func keyText(priv ed25519.PrivateKey) string { return base64.StdEncoding.EncodeToString(priv.Seed()) }

func pack(t *testing.T, targets []Target, keyEnv, key string, now time.Time, pins ...ed25519.PublicKey) (out string, stderr string, err error) {
	t.Helper()
	bin, scripts := fakeBuilds(t, targets)
	out = t.TempDir()
	var names []string
	for _, target := range targets {
		names = append(names, target.OS+"/"+target.Arch)
	}
	args := []string{"build", "-version", "v1.4.0", "-bin", bin, "-scripts", scripts, "-out", out, "-targets", strings.Join(names, ",")}
	if keyEnv != "" {
		args = append(args, "-key-env", keyEnv)
	}
	var stdout, errs bytes.Buffer
	err = runPack(args, &stdout, &errs, func(name string) string {
		if name == keyEnv {
			return key
		}
		return ""
	}, func() time.Time { return now }, pins)
	return out, errs.String(), err
}

func TestDryRunBuildsAssetsThatTheUpdaterAccepts(t *testing.T) {
	t.Parallel()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	out, _, err := pack(t, Targets, "KEY", keyText(priv), time.Now(), pub)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{SumsName, ManifestName, SignatureName, InstallerShell, InstallerPowerShl, ArchiveName("v1.4.0", Target{"darwin", "arm64"}), ArchiveName("v1.4.0", Target{"windows", "arm64"})} {
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Errorf("%s is missing: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(out, ArchiveName("v1.4.0", Target{"darwin", "amd64"}))); err == nil {
		t.Error("a darwin/amd64 archive was built")
	}
	served := map[string][]byte{}
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if served[e.Name()], err = os.ReadFile(filepath.Join(out, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := served[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	for _, target := range Targets {
		s := Source{Base: server.URL + "/releases", Client: server.Client(), Keys: []ed25519.PublicKey{pub}, Target: target, Now: time.Now}
		rel, err := s.Latest(context.Background())
		if err != nil || rel.Version != "v1.4.0" || !rel.Signed {
			t.Fatalf("%v: Latest = %+v, %v", target, rel, err)
		}
		if verdict, err := Judge("v1.3.9", rel); err != nil || verdict != Newer {
			t.Fatalf("%v: Judge = %v, %v", target, verdict, err)
		}
		root := tempRoot(t)
		if _, err := s.Stage(context.Background(), rel, root); err != nil {
			t.Fatalf("%v: Stage: %v", target, err)
		}
		for _, p := range ProgramFiles(target) {
			body, err := root.ReadFile(p.Staged)
			if err != nil || string(body) != "program for "+target.OS+"/"+target.Arch {
				t.Errorf("%v: %s = %q, %v", target, p.Staged, body, err)
			}
		}
	}
}

func TestAReleaseWithoutAKeyIsOnlyChecksumsAndWarns(t *testing.T) {
	t.Parallel()
	out, warning, err := pack(t, Targets, "KEY", "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, ManifestName)); err == nil {
		t.Error("a manifest was written without a key")
	}
	if !strings.Contains(warning, "::warning::") {
		t.Errorf("no warning: %q", warning)
	}
	sums, err := os.ReadFile(filepath.Join(out, SumsName))
	if err != nil || !strings.Contains(string(sums), ArchiveName("v1.4.0", Target{"linux", "amd64"})) {
		t.Fatalf("SHA256SUMS = %q, %v", sums, err)
	}
	parsed, err := ParseSums(sums)
	if err != nil || len(parsed) != 7 {
		t.Fatalf("ParseSums = %v, %v", parsed, err)
	}
}

func TestAKeyThatIsNotAKeyIsRefused(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"not base64!!", base64.StdEncoding.EncodeToString([]byte("short"))} {
		if _, _, err := pack(t, Targets, "KEY", bad, time.Now()); err == nil {
			t.Errorf("key %q was accepted", bad)
		}
	}
}

func TestABuildThatLacksATargetFails(t *testing.T) {
	t.Parallel()
	bin, scripts := fakeBuilds(t, Targets[:2])
	err := RunPack([]string{"build", "-version", "v1.4.0", "-bin", bin, "-scripts", scripts, "-out", t.TempDir()}, &bytes.Buffer{}, &bytes.Buffer{}, func(string) string { return "" }, time.Now)
	if err == nil {
		t.Fatal("a build without every target succeeded")
	}
}

func TestBuildRefusesABadVersionAndAnUnsupportedTarget(t *testing.T) {
	t.Parallel()
	bin, scripts := fakeBuilds(t, Targets)
	for _, args := range [][]string{
		{"build", "-version", "1.4.0", "-bin", bin, "-scripts", scripts, "-out", t.TempDir()},
		{"build", "-version", "v1.4.0", "-bin", bin, "-scripts", scripts, "-out", t.TempDir(), "-targets", "darwin/amd64"},
		{"build", "-version", "v1.4.0", "-bin", bin, "-scripts", scripts},
		{"bogus"},
		{},
	} {
		if err := RunPack(args, &bytes.Buffer{}, &bytes.Buffer{}, func(string) string { return "" }, time.Now); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
}

func TestKeygenMakesAKeyPairThatSigns(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := RunPack([]string{"keygen"}, &out, &bytes.Buffer{}, func(string) string { return "" }, time.Now); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("keygen printed %q", out.String())
	}
	private := lines[0][strings.LastIndex(lines[0], ": ")+2:]
	public := lines[1][strings.LastIndex(lines[1], ": ")+2:]
	priv, err := privateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	pubBytes, _ := base64.StdEncoding.DecodeString(public)
	raw := []byte("manifest")
	if _, err := VerifySignature([]ed25519.PublicKey{pubBytes}, raw, Sign(priv, raw)); err != nil {
		t.Fatal(err)
	}
}

func TestAnExpiredManifestMadeInThePastIsRefusedByTheReader(t *testing.T) {
	t.Parallel()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	out, _, err := pack(t, Targets, "KEY", keyText(priv), time.Now().Add(-2*manifestLifetime), priv.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(out, ManifestName))
	_, err = ParseManifest(raw, time.Now())
	wantCode(t, err, CodeExpired)
}

func TestPinnedKeysMakeAMissingOrForeignSigningKeyAFailure(t *testing.T) {
	t.Parallel()
	pinnedPub, _, _ := ed25519.GenerateKey(rand.Reader)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	bin, scripts := fakeBuilds(t, Targets)
	for name, key := range map[string]string{"no key": "", "another key": keyText(other)} {
		err := runPack([]string{"build", "-version", "v1.4.0", "-bin", bin, "-scripts", scripts, "-out", t.TempDir(), "-key-env", "KEY"},
			&bytes.Buffer{}, &bytes.Buffer{}, func(string) string { return key }, time.Now, []ed25519.PublicKey{pinnedPub})
		if err == nil {
			t.Errorf("%s: the build succeeded", name)
		}
	}
}

func TestAnUnsignedDryRunWorksWhateverKeysAreOrAreNotPinned(t *testing.T) {
	t.Parallel()
	pinnedPub, _, _ := ed25519.GenerateKey(rand.Reader)
	bin, scripts := fakeBuilds(t, Targets)
	for _, pins := range [][]ed25519.PublicKey{nil, {pinnedPub}} {
		out := t.TempDir()
		err := runPack([]string{"build", "-unsigned", "-version", "v1.4.0", "-bin", bin, "-scripts", scripts, "-out", out},
			&bytes.Buffer{}, &bytes.Buffer{}, func(string) string { return "" }, time.Now, pins)
		if err != nil {
			t.Fatalf("pins %d: %v", len(pins), err)
		}
		if _, err := os.Stat(filepath.Join(out, ManifestName)); err == nil {
			t.Error("a dry run wrote a manifest")
		}
		if _, err := os.Stat(filepath.Join(out, SumsName)); err != nil {
			t.Error(err)
		}
	}
}

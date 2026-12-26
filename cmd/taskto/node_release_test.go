package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodes/update"
)

func releaseJobs(t *testing.T) map[string]string {
	t.Helper()
	_, text, found := strings.Cut(readRepoFile(t, ".github/workflows/release.yml"), "\njobs:")
	if !found {
		t.Fatal("release.yml has no jobs")
	}
	jobs := map[string]string{}
	starts := regexp.MustCompile(`(?m)^  ([a-z-]+):$`).FindAllStringSubmatchIndex(text, -1)
	for i, at := range starts {
		end := len(text)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		jobs[text[at[2]:at[3]]] = text[at[0]:end]
	}
	if len(jobs) != 5 {
		t.Fatalf("release.yml has %d jobs: check what each may do", len(jobs))
	}
	return jobs
}

func TestTheDesktopAppIsSignedOnlyAfterItWasBuiltAndCheckedApart(t *testing.T) {
	t.Parallel()
	jobs := releaseJobs(t)
	if build := jobs["desktop-packages"]; !strings.Contains(build, "\n    needs: release\n") || !strings.Contains(build, "\n    permissions:\n      contents: read\n    uses: ./.github/workflows/desktop-packages.yml\n    with:\n      version: ${{ inputs.version }}\n") {
		t.Errorf("the packages are built with more than they need:\n%s", build)
	}
	job := jobs["desktop-assets"]
	for _, want := range []string{
		"needs: [release, desktop-packages]", "environment: node-release", "contents: write", "group: desktop-assets-",
		"SUMS_SHA256: ${{ needs.desktop-packages.outputs.sums_sha256 }}", "bash .github/scripts/desktop-release.sh",
	} {
		if !strings.Contains(job, want) {
			t.Errorf("the desktop-assets job lacks %q", want)
		}
	}
	for _, never := range []string{"git push", "gh release create", "gh release delete", "--clobber", "actions: write", "workflow run", "group: release\n", "desktop/packaging/"} {
		if strings.Contains(job, never) {
			t.Errorf("the desktop-assets job has %q", never)
		}
	}
	for _, step := range strings.Split(job, "\n      - ") {
		if strings.Contains(step, "secrets.") && (strings.Contains(step, "gh ") || !strings.Contains(step, "desktop-release.sh")) {
			t.Errorf("a step that doesn't sign has the key:\n%s", step)
		}
		if strings.Contains(step, "uses:") && !regexp.MustCompile(`uses: \S+@[0-9a-f]{40} #`).MatchString(step) {
			t.Errorf("an action is not pinned to a commit:\n%s", step)
		}
	}
	packages, manifest := strings.Index(job, `gh release upload "$VERSION" ./*`), strings.Index(job, `gh release upload "$VERSION" "$RUNNER_TEMP/desktop-manifest.json"`)
	if packages < 0 || manifest < packages {
		t.Error("the manifest isn't the last file uploaded")
	}
}

func TestOnlyTheCheckedDesktopPackagesAreSigned(t *testing.T) {
	needTools(t, "bash", "go", "sha256sum")
	pack := func(t *testing.T) (dir, digest string) {
		t.Helper()
		dir = t.TempDir()
		var sums strings.Builder
		for _, pkg := range update.AppPackages {
			data := []byte("package " + pkg.Name("v9.9.9"))
			sum := sha256.Sum256(data)
			sums.WriteString(hex.EncodeToString(sum[:]) + "  " + pkg.Name("v9.9.9") + "\n")
			if err := os.WriteFile(filepath.Join(dir, pkg.Name("v9.9.9")), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(sums.String()))
		return dir, hex.EncodeToString(sum[:])
	}
	sign := func(dir, digest string) string {
		cmd := exec.Command("bash", ".github/scripts/desktop-release.sh", "v9.9.9", dir, digest)
		cmd.Dir = "../.."
		cmd.Env = append(os.Environ(), "NODE_RELEASE_SIGNING_KEY=")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Errorf("packages were released without a key: %s", out)
		}
		return string(out)
	}
	dir, digest := pack(t)
	if out := sign(dir, digest); !strings.Contains(out, "never released unsigned") {
		t.Errorf("the checked packages did not reach the signing: %s", out)
	}
	dir, _ = pack(t)
	if out := sign(dir, strings.Repeat("0", 64)); !strings.Contains(out, "not the one the packages job wrote") {
		t.Errorf("another list of packages: %s", out)
	}
	dir, digest = pack(t)
	if err := os.WriteFile(filepath.Join(dir, update.AppPackages[0].Name("v9.9.9")), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := sign(dir, digest); !strings.Contains(out, "not the one that was built") {
		t.Errorf("a changed package: %s", out)
	}
}

func TestReleaseWorkflowBuildsTheNodeAssetsInAProtectedEnvironmentAfterTheRelease(t *testing.T) {
	t.Parallel()
	wf := readRepoFile(t, ".github/workflows/release.yml")
	jobs := releaseJobs(t)
	job := jobs["node-assets"]
	for _, want := range []string{
		"needs: [release, node-darwin]",
		"environment: node-release",
		"NODE_RELEASE_SIGNING_KEY: ${{ secrets.NODE_RELEASE_SIGNING_KEY }}",
		"bash .github/scripts/node-release.sh",
		`gh release upload "$VERSION"`,
		"contents: write",
	} {
		if !strings.Contains(job, want) {
			t.Errorf("the node-assets job lacks %q", want)
		}
	}
	for _, never := range []string{"git push", "git/refs", "git/tags", "gh release create", "gh release delete", "--clobber", "actions: write", "workflow run", "secrets.GITHUB"} {
		if strings.Contains(job, never) {
			t.Errorf("the node-assets job has %q", never)
		}
	}
	if strings.Count(wf, "secrets.NODE_RELEASE_SIGNING_KEY") != 2 {
		t.Error("the signing key is read by more than the two signing jobs")
	}
	for name, text := range jobs {
		if signs := name == "node-assets" || name == "desktop-assets"; !signs && (strings.Contains(text, "secrets") || strings.Contains(text, "environment:")) {
			t.Errorf("the job %s can read the signing key", name)
		}
	}
	for _, line := range strings.Split(job, "\n") {
		if strings.Contains(line, "${{ inputs.") && !regexp.MustCompile(`^\s+[A-Z_]+: \$\{\{ inputs\.[a-z_]+ \}\}$`).MatchString(line) {
			t.Errorf("the node-assets job uses an input outside an env: %s", line)
		}
	}
	for _, line := range strings.Split(job, "\n") {
		if strings.Contains(line, "uses:") && !regexp.MustCompile(`@[0-9a-f]{40} #`).MatchString(line) {
			t.Errorf("an action is not pinned to a commit: %s", line)
		}
	}
}

func TestNodeReleaseTargetsAreExactlyFiveAndNeverDarwinAmd64(t *testing.T) {
	t.Parallel()
	script := readRepoFile(t, ".github/scripts/node-release.sh")
	for _, want := range []string{"linux/amd64", "linux/arm64", "darwin/arm64", "windows/amd64", "windows/arm64", "CGO_ENABLED=0", "-trimpath"} {
		if !strings.Contains(script, want) {
			t.Errorf("node-release.sh lacks %q", want)
		}
	}
	if strings.Contains(script, "darwin/amd64") {
		t.Error("node-release.sh builds darwin/amd64")
	}
	if len(update.Targets) != 5 || (update.Target{OS: "darwin", Arch: "amd64"}).Supported() {
		t.Errorf("the supported targets are %v", update.Targets)
	}
}

func TestNodeReleaseDryRunProducesAssetsTheUpdaterAccepts(t *testing.T) {
	needTools(t, "bash", "go")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	out := t.TempDir()
	target := runtime.GOOS + "/" + runtime.GOARCH
	if !(update.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}).Supported() {
		t.Skip("no release is built for this system")
	}
	cmd := exec.Command("bash", filepath.Join(root, ".github", "scripts", "node-release.sh"), "v9.9.9", out)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "NODE_RELEASE_TARGETS="+target, "NODE_RELEASE_SIGNING_KEY=", "NODE_RELEASE_UNSIGNED=1", "NODE_RELEASE_PACKAGE=./cmd/taskto/testdata/nodestub")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	archive := filepath.Join(out, update.ArchiveName("v9.9.9", update.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}))
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatalf("the archive is missing: %v\n%s", err, output)
	}
	sums, err := os.ReadFile(filepath.Join(out, update.SumsName))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := update.ParseSums(sums)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if parsed[filepath.Base(archive)] != hex.EncodeToString(sum[:]) {
		t.Errorf("SHA256SUMS does not list the archive's hash: %v", parsed)
	}
	for _, name := range []string{update.InstallerShell, update.InstallerPowerShl} {
		if _, ok := parsed[name]; !ok {
			t.Errorf("%s is not in SHA256SUMS", name)
		}
	}
}

func installerFixture(t *testing.T, program string, wrongHash bool) (base string, binDir string) {
	t.Helper()
	target := update.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
	if target.OS == "darwin" && target.Arch != "arm64" || !target.Supported() {
		t.Skip("no release is built for this system")
	}
	dir := t.TempDir()
	releases := filepath.Join(dir, "releases")
	download := filepath.Join(releases, "latest", "download")
	if err := os.MkdirAll(download, 0o755); err != nil {
		t.Fatal(err)
	}
	archive, err := update.Pack(target, []byte(program))
	if err != nil {
		t.Fatal(err)
	}
	name := update.ArchiveName("v1.2.3", target)
	versioned := filepath.Join(releases, "download", "v1.2.3")
	if err := os.MkdirAll(versioned, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive)
	hash := hex.EncodeToString(sum[:])
	if wrongHash {
		hash = strings.Repeat("0", 64)
	}
	sums := hash + "  " + name + "\n"
	for _, d := range []string{download, versioned} {
		if err := os.WriteFile(filepath.Join(d, update.SumsName), []byte(sums), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(versioned, name), archive, 0o644); err != nil {
		t.Fatal(err)
	}
	return "file://" + releases, dir
}

func runInstaller(t *testing.T, base string, args ...string) (string, error) {
	t.Helper()
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	cmd := exec.Command("sh", append([]string{filepath.Join(root, "deploy", "install-node.sh")}, args...)...)
	cmd.Env = append(os.Environ(), "TASKTO_RELEASE_BASE="+base)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestInstallNodeScriptChecksTheArchiveThenRunsInstallAndPair(t *testing.T) {
	needTools(t, "sh", "curl", "tar")
	if os.Geteuid() == 0 {
		t.Skip("the installer refuses root")
	}
	record := filepath.Join(t.TempDir(), "calls")
	program := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + record + "\n"
	base, _ := installerFixture(t, program, false)
	out, err := runInstaller(t, base, "--server", "https://tasks.example.com", "--code", "ABCD")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	calls, _ := os.ReadFile(record)
	if string(calls) != "node install\nnode pair --server https://tasks.example.com --code ABCD\n" {
		t.Errorf("the program was called with %q", calls)
	}
}

func TestInstallNodeScriptRunsNothingWhenTheHashDoesNotMatch(t *testing.T) {
	needTools(t, "sh", "curl", "tar")
	if os.Geteuid() == 0 {
		t.Skip("the installer refuses root")
	}
	record := filepath.Join(t.TempDir(), "calls")
	program := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + record + "\n"
	base, _ := installerFixture(t, program, true)
	out, err := runInstaller(t, base, "--server", "https://tasks.example.com")
	if err == nil || !strings.Contains(out, "SHA-256") {
		t.Fatalf("err %v, out %q", err, out)
	}
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Error("the downloaded program ran although its hash did not match")
	}
}

func TestInstallNodeScriptRefusesWhatItShould(t *testing.T) {
	needTools(t, "sh", "curl", "tar")
	if os.Geteuid() == 0 {
		t.Skip("the installer refuses root")
	}
	base, _ := installerFixture(t, "#!/bin/sh\n", false)
	for name, args := range map[string][]string{
		"no server":            {},
		"a plain http server":  {"--server", "http://tasks.example.com"},
		"an unknown option":    {"--server", "https://tasks.example.com", "--yes"},
		"a bad version":        {"--server", "https://tasks.example.com", "--version", "1.2"},
		"a missing value":      {"--server", "https://tasks.example.com", "--code"},
		"a version not listed": {"--server", "https://tasks.example.com", "--version", "v9.9.9"},
	} {
		if out, err := runInstaller(t, base, args...); err == nil {
			t.Errorf("%s: the installer succeeded: %s", name, out)
		}
	}
	if out, err := runInstaller(t, "http://example.com/releases", "--server", "https://tasks.example.com"); err == nil || !strings.Contains(out, "https") {
		t.Errorf("a plain http release address: %v, %s", err, out)
	}
}

func TestInstallNodeScriptsAreSelfContainedAndNeverPipeAScriptIntoAShell(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"deploy/install-node.sh", "deploy/install-node.ps1"} {
		text := readRepoFile(t, name)
		for _, never := range []string{"| sh", "| bash", "|sh", "|bash", "sudo ", "Invoke-Expression", "iex ", "eval "} {
			for _, line := range strings.Split(text, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "#") {
					continue
				}
				if strings.Contains(line, never) {
					t.Errorf("%s runs %q: %s", name, never, line)
				}
			}
		}
	}
	shell := readRepoFile(t, "deploy/install-node.sh")
	if !strings.HasPrefix(shell, "#!/bin/sh\n") || strings.Contains(shell, "[[") || strings.Contains(shell, "local ") {
		t.Error("install-node.sh is not plain POSIX sh")
	}
	if !strings.Contains(shell, `"$(id -u)" -ne 0`) || !strings.Contains(readRepoFile(t, "deploy/install-node.ps1"), "Administrator") {
		t.Error("an installer does not refuse a privileged account")
	}
	for _, name := range []string{"deploy/install-node.sh", "deploy/install-node.ps1"} {
		text := readRepoFile(t, name)
		if !strings.Contains(text, "SHA256") && !strings.Contains(text, "sha256") {
			t.Errorf("%s does not check a hash", name)
		}
	}
}

func TestInstallNodeScriptIsPOSIXShellClean(t *testing.T) {
	needTools(t, "dash")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	out, err := exec.Command("dash", "-n", filepath.Join(root, "deploy", "install-node.sh")).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestInstallNodeScriptRefusesALinkAsTheProgramAndRunsNothing(t *testing.T) {
	needTools(t, "sh", "curl", "tar")
	if os.Geteuid() == 0 {
		t.Skip("the installer refuses root")
	}
	base, dir := installerFixture(t, "#!/bin/sh\n", false)
	outside := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "outside.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+outside+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	gz := gzip.NewWriter(&raw)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "taskto", Typeflag: tar.TypeSymlink, Linkname: script, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gz.Close()
	target := update.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
	name := update.ArchiveName("v1.2.3", target)
	versioned := filepath.Join(dir, "releases", "download", "v1.2.3")
	if err := os.WriteFile(filepath.Join(versioned, name), raw.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw.Bytes())
	sums := hex.EncodeToString(sum[:]) + "  " + name + "\n"
	for _, d := range []string{versioned, filepath.Join(dir, "releases", "latest", "download")} {
		if err := os.WriteFile(filepath.Join(d, update.SumsName), []byte(sums), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runInstaller(t, base, "--server", "https://tasks.example.com")
	if err == nil || !strings.Contains(out, "regular file") {
		t.Fatalf("err %v, out %q", err, out)
	}
	if _, err := os.Stat(outside); !errors.Is(err, os.ErrNotExist) {
		t.Error("the link's target ran")
	}
}

func TestInstallNodeScriptNeedsCurlWithAnHTTPSOnlyRedirectPolicyAndHasNoWgetPath(t *testing.T) {
	t.Parallel()
	text := readRepoFile(t, "deploy/install-node.sh")
	if strings.Contains(text, "wget") {
		t.Error("install-node.sh has a wget path")
	}
	for _, want := range []string{"--proto '=https,file'", "--proto-redir '=https'", "--max-redirs 4"} {
		if !strings.Contains(text, want) {
			t.Errorf("install-node.sh lacks %q", want)
		}
	}
}

func TestInstallNodePowerShellRefusesUntilTheWindowsNodeCanRunItsCommands(t *testing.T) {
	t.Parallel()
	text := readRepoFile(t, "deploy/install-node.ps1")
	refuse := strings.Index(text, `Stop-Install "the Windows node is not available yet`)
	download := strings.Index(text, "Invoke-WebRequest")
	install := strings.Index(text, "& $program node install")
	if refuse < 0 || download < 0 || install < 0 || refuse > download || refuse > install {
		t.Errorf("the refusal (%d) does not come before the download (%d) and the install (%d)", refuse, download, install)
	}
}

func TestReleaseWorkflowKeepsTheServerReleaseLockAwayFromTheNodeJob(t *testing.T) {
	t.Parallel()
	wf := readRepoFile(t, ".github/workflows/release.yml")
	if strings.Contains(strings.SplitN(wf, "\njobs:\n", 2)[0], "concurrency:") {
		t.Error("the whole workflow holds the release lock, so a node approval left waiting blocks later releases")
	}
	jobs := releaseJobs(t)
	release, node := jobs["release"], jobs["node-assets"]
	if !strings.Contains(release, "concurrency:\n      group: release\n") {
		t.Error("the release job lost its lock")
	}
	if strings.Contains(node, "group: release\n") || !strings.Contains(node, "group: node-assets-") {
		t.Error("the node job is in the release group")
	}
	if strings.Contains(release, "needs:") {
		t.Error("the server's release waits for another job")
	}
	if strings.Contains(jobs["node-darwin"]+node, "desktop") {
		t.Error("the node's assets wait for the desktop app")
	}
}

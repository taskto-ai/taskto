package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func jobOf(t *testing.T, workflow, name string) string {
	t.Helper()
	start := strings.Index(workflow, "\n  "+name+":\n")
	if start < 0 {
		t.Fatalf("no job %s", name)
	}
	rest := workflow[start+1:]
	if next := regexp.MustCompile(`\n  [a-z][a-z0-9-]*:\n`).FindStringIndex(rest[1:]); next != nil {
		return rest[:next[0]+1]
	}
	return rest
}

func TestReleaseWorkflowSignsTheMacProgramOnAMacRunnerAndHandsItToTheAssetsJob(t *testing.T) {
	t.Parallel()
	wf := readRepoFile(t, ".github/workflows/release.yml")
	darwin := jobOf(t, wf, "node-darwin")
	for _, want := range []string{
		"needs: release",
		"runs-on: macos-",
		"bash .github/scripts/node-darwin-build.sh",
		"actions/upload-artifact@",
		"name: node-darwin-arm64",
		"if-no-files-found: error",
	} {
		if !strings.Contains(darwin, want) {
			t.Errorf("the node-darwin job lacks %q", want)
		}
	}
	for _, never := range []string{"secrets.", "environment:", "gh release", "git push", "contents: write"} {
		if strings.Contains(darwin, never) {
			t.Errorf("the node-darwin job has %q", never)
		}
	}
	assets := jobOf(t, wf, "node-assets")
	for _, want := range []string{
		"actions/download-artifact@",
		"name: node-darwin-arm64",
		"NODE_RELEASE_DARWIN_BINARY: ${{ runner.temp }}/node-darwin/taskto",
	} {
		if !strings.Contains(assets, want) {
			t.Errorf("the node-assets job lacks %q", want)
		}
	}
	if strings.Index(assets, "download-artifact") > strings.Index(assets, "bash .github/scripts/node-release.sh") {
		t.Error("the signed program is taken after the assets are built")
	}
	pinned := regexp.MustCompile(`@[0-9a-f]{40} #`)
	for _, line := range strings.Split(wf, "\n") {
		if strings.Contains(line, "uses:") && !pinned.MatchString(line) {
			t.Errorf("an action is not pinned to a commit: %s", line)
		}
	}
}

func TestOnlyCIMacOSBuildsWithTheTagThatFakesTheSystemIntegrityReply(t *testing.T) {
	t.Parallel()
	const tag = "taskto_ci_sip"
	for _, name := range []string{
		".github/workflows/release.yml", ".github/workflows/images.yml", ".github/workflows/ci.yml",
		".github/scripts/node-release.sh", ".github/scripts/node-darwin-build.sh", "Dockerfile", "Makefile",
	} {
		if strings.Contains(readRepoFile(t, name), tag) {
			t.Errorf("%s builds with the CI-only tag %s", name, tag)
		}
	}
	ci := readRepoFile(t, ".github/workflows/ci-macos.yml")
	if strings.Count(ci, tag) != 1 || !strings.Contains(ci, "-tags nospeechlib,"+tag+" -o \"$RUNNER_TEMP/taskto-tagged\"") {
		t.Errorf("CI macOS does not build exactly one program with %s", tag)
	}
	if strings.Contains(ci, "-tags nospeechlib -o \"$RUNNER_TEMP/taskto-plain\"") == false {
		t.Error("CI macOS has no program built without the tag, which the test shows refusing SIP off")
	}
	tagged := readRepoFile(t, "internal/nodes/sip_ci_darwin.go")
	if !strings.HasPrefix(tagged, "//go:build "+tag+"\n") {
		t.Error("the file that fakes the check is not behind its tag")
	}
}

func TestCIMacOSRunsTheReleasesSigningScriptAndTheFullInstall(t *testing.T) {
	t.Parallel()
	ci := readRepoFile(t, ".github/workflows/ci-macos.yml")
	for _, want := range []string{
		"bash .github/scripts/node-darwin-build.sh",
		"bash .github/scripts/macos-e2e-tests.sh",
		"macos-ci-leftovers.sh clean",
		".github/scripts/node-darwin-build.sh'",
		".github/scripts/macos-e2e-tests.sh'",
		".github/workflows/release.yml'",
	} {
		if !strings.Contains(ci, want) {
			t.Errorf("CI macOS lacks %q", want)
		}
	}
	signature := jobOf(t, ci, "node-program-signature")
	for _, want := range []string{"runtime", "Identifier=ai.taskto.node", "get-task-allow"} {
		if !strings.Contains(signature, want) {
			t.Errorf("the signature job does not check %q", want)
		}
	}
}

func TestNodeDarwinBuildSignsAdHocWithTheRuntimeAndChecksWhatItMade(t *testing.T) {
	t.Parallel()
	script := readRepoFile(t, ".github/scripts/node-darwin-build.sh")
	for _, want := range []string{
		"CGO_ENABLED=0 GOOS=darwin GOARCH=arm64",
		"-trimpath",
		"codesign --force --options runtime --identifier \"$identifier\" -s -",
		"identifier=ai.taskto.node",
		"codesign --verify --strict",
		"get-task-allow",
		"apple silicon",
	} {
		if !strings.Contains(strings.ToLower(script), strings.ToLower(want)) {
			t.Errorf("node-darwin-build.sh lacks %q", want)
		}
	}
	if strings.Contains(script, "-s -w -X main.version") == false {
		t.Error("the program does not carry its version")
	}
}

func TestNodeDarwinBuildProducesAProgramWhoseSignatureHasTheRuntimeFlag(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("only macOS on Apple silicon can sign the program")
	}
	needTools(t, "bash", "go", "codesign")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	out := filepath.Join(t.TempDir(), "taskto")
	cmd := exec.Command("bash", filepath.Join(root, ".github", "scripts", "node-darwin-build.sh"), "v9.9.9", out)
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	details, err := exec.Command("codesign", "-d", "--verbose=4", out).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, details)
	}
	if !regexp.MustCompile(`flags=0x[0-9a-f]+\([^)]*runtime`).Match(details) || !strings.Contains(string(details), "Identifier=ai.taskto.node") {
		t.Errorf("the signature has no runtime flag or the wrong identifier:\n%s", details)
	}
	version, err := exec.Command(out, "--version").Output()
	if err != nil || strings.TrimSpace(string(version)) != "v9.9.9" {
		t.Errorf("the program says %q: %v", version, err)
	}
}

func TestNodeReleaseRefusesToShipTheMacProgramUnsigned(t *testing.T) {
	needTools(t, "bash", "go")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	dir := t.TempDir()
	real := filepath.Join(dir, "taskto")
	if err := os.WriteFile(real, []byte("program"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	for name, binary := range map[string]string{"none": "", "missing": filepath.Join(dir, "absent"), "a link": link, "a folder": dir} {
		cmd := exec.Command("bash", filepath.Join(root, ".github", "scripts", "node-release.sh"), "v9.9.9", t.TempDir())
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "NODE_RELEASE_TARGETS=darwin/arm64", "NODE_RELEASE_SIGNING_KEY=", "NODE_RELEASE_UNSIGNED=", "NODE_RELEASE_DARWIN_BINARY="+binary)
		output, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(output), "node-darwin-build.sh signed") {
			t.Errorf("%s: %v\n%s", name, err, output)
		}
	}
}

func fakeE2ERun(t *testing.T, testBinary string) (string, error) {
	t.Helper()
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	dir := t.TempDir()
	sudo := filepath.Join(dir, "sudo")
	if err := os.WriteFile(sudo, []byte("#!/bin/sh\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "program")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "test.binary")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n"+testBinary), 0o755); err != nil {
		t.Fatal(err)
	}
	library := filepath.Join(dir, "library")
	if err := os.Mkdir(library, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join(root, ".github", "scripts", "macos-e2e-tests.sh"), binary, program, program)
	cmd.Env = append(os.Environ(), "PRIVILEGED_SUDO="+sudo, "E2E_ROOT_DIR="+library, "E2E_OWNER=")
	out, err := cmd.CombinedOutput()
	if _, statErr := os.Stat(filepath.Join(library, "taskto-ci-programs")); !os.IsNotExist(statErr) {
		t.Errorf("the programs were left behind: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(library, "taskto-ci-csrutil")); !os.IsNotExist(statErr) {
		t.Errorf("the fake csrutil was left behind: %v", statErr)
	}
	return string(out), err
}

const fullRunOutput = `echo "--- PASS: TestFullInstall/a_Mac_with_System_Integrity_Protection_off_is_refused (0.1s)"
echo "    --- PASS: TestFullInstall/the_first_install (1s)"
echo "    --- PASS: TestFullInstall/the_same_install_again_after_an_uninstall (1s)"
echo "--- PASS: TestFullInstall (2s)"
`

func TestTheFullInstallScriptPassesOnlyWhenEveryPartRanAndPassed(t *testing.T) {
	needTools(t, "bash")
	if out, err := fakeE2ERun(t, fullRunOutput); err != nil {
		t.Fatalf("a full pass was refused: %v\n%s", err, out)
	}
	cases := map[string]string{
		"a failing test":            fullRunOutput + "exit 1\n",
		"a skipped part":            strings.Replace(fullRunOutput, "--- PASS: TestFullInstall/the_first_install", "--- SKIP: TestFullInstall/the_first_install", 1),
		"a missing part":            strings.Replace(fullRunOutput, `echo "    --- PASS: TestFullInstall/the_first_install (1s)"`+"\n", "", 1),
		"a skip beside four passes": fullRunOutput + "echo '    --- SKIP: TestFullInstall/another (0s)'\n",
		"no test at all":            "echo 'testing: warning: no tests to run'\necho PASS\n",
	}
	for name, body := range cases {
		if out, err := fakeE2ERun(t, body); err == nil {
			t.Errorf("%s was accepted:\n%s", name, out)
		}
	}
}

func TestTheFullInstallScriptMakesTheFakeSIPReplyTheEnabledOneAndTheProgramsRootsOnly(t *testing.T) {
	needTools(t, "bash")
	body := `cat "$TASKTO_E2E_PROGRAM" >/dev/null
d=$(dirname "$TASKTO_E2E_PROGRAM")
test "$(basename "$d")" = taskto-ci-programs || { echo "programs in $d"; exit 1; }
reply=$("$(dirname "$d")/taskto-ci-csrutil/csrutil")
test "$reply" = "System Integrity Protection status: enabled." || { echo "reply: $reply"; exit 1; }
test -x "$TASKTO_E2E_PLAIN_PROGRAM" || exit 1
` + fullRunOutput
	if out, err := fakeE2ERun(t, body); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func runNodeDarwinBuildWithFakes(t *testing.T, signature, entitlements string) (string, error) {
	t.Helper()
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	dir := t.TempDir()
	tools := map[string]string{
		"uname":    "#!/bin/sh\nif [ \"$1\" = -s ]; then echo Darwin; else echo arm64; fi\n",
		"go":       "#!/bin/sh\nwhile [ $# -gt 0 ]; do if [ \"$1\" = -o ]; then : >\"$2\"; fi; shift; done\n",
		"codesign": "#!/bin/sh\ncase \"$*\" in\n*--entitlements*) cat \"$TEST_ENTITLEMENTS\";;\n*--verbose=4*) cat \"$TEST_SIGNATURE\" >&2;;\nesac\n",
	}
	for name, body := range tools {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	signatureFile, entitlementsFile := filepath.Join(dir, "signature.txt"), filepath.Join(dir, "entitlements.txt")
	if err := os.WriteFile(signatureFile, []byte(signature), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entitlementsFile, []byte(entitlements), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join(root, ".github", "scripts", "node-darwin-build.sh"), "v9.9.9", filepath.Join(dir, "out"))
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "TEST_SIGNATURE="+signatureFile, "TEST_ENTITLEMENTS="+entitlementsFile)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

const (
	goodSignature = "Identifier=ai.taskto.node\nCodeDirectory v=20500 size=900 flags=0x10002(adhoc,runtime) hashes=20+7 location=embedded\n"
	noRuntime     = "Identifier=ai.taskto.node\nCodeDirectory v=20400 size=900 flags=0x20002(adhoc,linker-signed) hashes=20+7 location=embedded\n"
	otherName     = "Identifier=taskto-1234\nCodeDirectory v=20500 size=900 flags=0x10002(adhoc,runtime) hashes=20+7 location=embedded\n"
)

func TestNodeDarwinBuildFailsUnlessTheSignatureIsValidHardenedAndNamed(t *testing.T) {
	needTools(t, "bash")
	if out, err := runNodeDarwinBuildWithFakes(t, goodSignature, ""); err != nil {
		t.Fatalf("a good signature was refused: %v\n%s", err, out)
	}
	for name, tc := range map[string]struct{ signature, entitlements, want string }{
		"no runtime flag":   {noRuntime, "", "hardened runtime"},
		"another name":      {otherName, "", "identifier"},
		"get-task-allow":    {goodSignature, "<key>com.apple.security.get-task-allow</key>", "get-task-allow"},
		"flag in the words": {"Identifier=ai.taskto.node\nCodeDirectory flags=0x2(adhoc) hashes=1 runtime\n", "", "hardened runtime"},
	} {
		out, err := runNodeDarwinBuildWithFakes(t, tc.signature, tc.entitlements)
		if err == nil || !strings.Contains(out, tc.want) {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
}

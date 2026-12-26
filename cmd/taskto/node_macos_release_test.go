package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
		"retention-days: 30",
		"sha256: ${{ steps.verified.outputs.sha256 }}",
		"nodepack verify-darwin",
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
		"NODE_RELEASE_DARWIN_SHA256: ${{ needs.node-darwin.outputs.sha256 }}",
		"environment: node-release",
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
		if strings.Contains(line, "uses:") && strings.TrimSpace(line) != "uses: ./.github/workflows/desktop-packages.yml" && !pinned.MatchString(line) {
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
		"macos-ci-leftovers.sh claim-install",
		"macos-ci-leftovers.sh check-install",
		"macos-without-sudo.sh --restore",
		"macos-ci-leftovers.sh clean-install",
		"nodepack verify-darwin",
		".github/scripts/macos-without-sudo.sh'",
		".github/scripts/node-darwin-build.sh'",
		".github/scripts/macos-e2e-tests.sh'",
		".github/workflows/release.yml'",
	} {
		if !strings.Contains(ci, want) {
			t.Errorf("CI macOS lacks %q", want)
		}
	}
	if strings.Count(ci, "clean-install") != 1 || !strings.Contains(jobOf(t, ci, "go-macos-full-install"), "macos-ci-leftovers.sh clean-install") {
		t.Error("the removal of the node's real install is not the full-install job's alone")
	}
	for _, job := range []string{"go-macos", "go-macos-privileged"} {
		if strings.Contains(jobOf(t, ci, job), "-install") {
			t.Errorf("the job %s cleans the node's production names", job)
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

func TestNodeReleaseRefusesAMacProgramThatIsNotSignedOrNotTheOneTheSigningJobVerified(t *testing.T) {
	needTools(t, "bash", "go")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	dir := t.TempDir()
	program := filepath.Join(dir, "taskto")
	content := []byte("a regular file that is no program")
	if err := os.WriteFile(program, content, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	right := hex.EncodeToString(sum[:])
	for name, tc := range map[string]struct{ digest, want string }{
		"a regular file with no signature":     {right, "not a Mach-O"},
		"no digest from the signing job":       {"", "SHA-256 differs"},
		"another digest than the verified one": {strings.Repeat("0", 64), "SHA-256 differs"},
		"a digest of another case or length":   {strings.ToUpper(right), "SHA-256 differs"},
	} {
		cmd := exec.Command("bash", filepath.Join(root, ".github", "scripts", "node-release.sh"), "v9.9.9", t.TempDir())
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "NODE_RELEASE_TARGETS=darwin/arm64", "NODE_RELEASE_SIGNING_KEY=", "NODE_RELEASE_UNSIGNED=", "NODE_RELEASE_DARWIN_BINARY="+program, "NODE_RELEASE_DARWIN_SHA256="+tc.digest)
		output, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(output), tc.want) {
			t.Errorf("%s: %v\n%s", name, err, output)
		}
	}
}

const (
	rulesAsTheyShip = "Defaults env_reset\n%admin ALL=(ALL) ALL\n"
	rulesWithout    = "Defaults env_reset\n%admin ALL=(ALL) ALL\ntester ALL=(ALL) NOPASSWD: ALL\n"
	installedPlist  = "LaunchDaemons/ai.taskto.node.plist"
)

type e2eRun struct {
	body    string
	program string
	rules   string
	probe   string
	pty     string
	noClaim bool
	claim   string
}

const e2eClaimOwner = "run 7 attempt 1 job go-macos-full-install\n"

type e2eResult struct {
	out     string
	err     error
	library string
	rules   string
}

func runE2E(t *testing.T, run e2eRun) e2eResult {
	t.Helper()
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	dir := t.TempDir()
	write := func(name, body string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	sudo := write("sudo", "#!/bin/sh\nexec \"$@\"\n", 0o755)
	if run.program == "" {
		run.program = "exit 0\n"
	}
	program := write("program", "#!/bin/sh\n"+run.program, 0o755)
	binary := write("test.binary", "#!/bin/sh\n"+run.body, 0o755)
	if run.rules == "" {
		run.rules = rulesWithout
	}
	rules := write("sudoers", run.rules, 0o640)
	if err := os.Mkdir(filepath.Join(dir, "sudoers.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	visudo := write("visudo", "#!/bin/sh\nexit 0\n", 0o755)
	if run.probe == "" {
		run.probe = "exit 1\n"
	}
	probe := write("probe", "#!/bin/sh\n"+run.probe, 0o755)
	if run.pty == "" {
		run.pty = "FAKE_PTY=1 exec \"$@\"\n"
	}
	pty := write("pty", "#!/bin/sh\n"+run.pty, 0o755)
	library := filepath.Join(dir, "library")
	if err := os.Mkdir(library, 0o755); err != nil {
		t.Fatal(err)
	}
	claim := filepath.Join(dir, "install.claim")
	if run.claim == "" {
		run.claim = e2eClaimOwner
	}
	if !run.noClaim {
		write("install.claim", run.claim, 0o600)
	}
	cmd := exec.Command("bash", filepath.Join(root, ".github", "scripts", "macos-e2e-tests.sh"), binary, program, program)
	cmd.Env = append(os.Environ(), "GITHUB_RUN_ID=7", "GITHUB_RUN_ATTEMPT=1", "GITHUB_JOB=go-macos-full-install", "PRIVILEGED_SUDO="+sudo, "E2E_ROOT_DIR="+library, "E2E_OWNER=", "E2E_PERSON=tester", "E2E_PTY="+pty,
		"TASKTO_CI_INSTALL_CLAIM="+claim, "SUDOERS_FILE="+rules, "SUDOERS_DIR="+filepath.Join(dir, "sudoers.d"), "VISUDO="+visudo, "PERSON_SUDO_PROBE="+probe)
	out, err := cmd.CombinedOutput()
	after, readErr := os.ReadFile(rules)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if _, statErr := os.Stat(filepath.Join(library, "taskto-ci-csrutil")); err == nil && !os.IsNotExist(statErr) {
		t.Errorf("the fake csrutil was left behind: %v", statErr)
	}
	return e2eResult{out: string(out), err: err, library: library, rules: string(after)}
}

func fakeE2ERun(t *testing.T, testBinary string) (string, error) {
	t.Helper()
	result := runE2E(t, e2eRun{body: testBinary})
	if _, statErr := os.Stat(filepath.Join(result.library, "taskto-ci-programs")); !os.IsNotExist(statErr) {
		t.Errorf("the programs were left behind: %v", statErr)
	}
	if result.rules != rulesWithout {
		t.Errorf("the sudoers rules were not put back:\n%s", result.rules)
	}
	return result.out, result.err
}

const fullRunOutput = `echo "--- PASS: TestFullInstall/the_person_cannot_run_sudo_without_a_password (0.1s)"
echo "--- PASS: TestFullInstall/a_Mac_with_System_Integrity_Protection_off_is_refused (0.1s)"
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
		"a skip beside five passes": fullRunOutput + "echo '    --- SKIP: TestFullInstall/another (0s)'\n",
		"no test at all":            "echo 'testing: warning: no tests to run'\necho PASS\n",
		"an unrelated pass in place of a required one": strings.Replace(fullRunOutput, "TestFullInstall/the_first_install", "TestFullInstall/another", 1),
		"the parent's pass alone":                      `echo "--- PASS: TestFullInstall (2s)"` + "\n" + strings.Repeat(`echo "--- PASS: TestFullInstall/other (1s)"`+"\n", 4),
		"a part whose name only starts the same":       strings.Replace(fullRunOutput, "TestFullInstall/the_first_install (", "TestFullInstall/the_first_install_of_another (", 1),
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
test "$TASKTO_E2E_PERSON" = tester || { echo "person: $TASKTO_E2E_PERSON"; exit 1; }
` + fullRunOutput
	if out, err := fakeE2ERun(t, body); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestTheFullInstallScriptRunsTheTestWithoutPasswordlessSudoAndPutsTheRulesBack(t *testing.T) {
	needTools(t, "bash")
	body := `if grep -q NOPASSWD "$SUDOERS_FILE"; then echo "the rules still say NOPASSWD during the run"; exit 1; fi
grep -q '^tester ALL=(ALL) ALL$' "$SUDOERS_FILE" || { echo "the rule was not rewritten without the word"; exit 1; }
test "$(id -u)" = "$EXPECTED_UID" || exit 1
` + fullRunOutput
	t.Setenv("EXPECTED_UID", fmt.Sprint(os.Getuid()))
	result := runE2E(t, e2eRun{body: body})
	if result.err != nil {
		t.Fatalf("%v\n%s", result.err, result.out)
	}
	if result.rules != rulesWithout {
		t.Errorf("the rules were not put back:\n%s", result.rules)
	}
	failing := runE2E(t, e2eRun{body: body + "exit 1\n"})
	if failing.err == nil || failing.rules != rulesWithout {
		t.Errorf("a failing run did not fail or did not put the rules back: %v\n%s", failing.err, failing.rules)
	}
}

func TestTheFullInstallScriptRefusesToRunTheTestWhenThePersonKeepsPasswordlessSudo(t *testing.T) {
	needTools(t, "bash")
	ran := "echo the test ran; exit 1\n"
	for name, run := range map[string]e2eRun{
		"a runner whose rules have no NOPASSWD to take away": {body: ran + fullRunOutput, rules: rulesAsTheyShip},
		"a person who can still sudo":                        {body: ran + fullRunOutput, probe: "exit 0\n"},
		"a person whose rules still list NOPASSWD":           {body: ran + fullRunOutput, probe: "case \"$*\" in *-l*) echo '(ALL) NOPASSWD: ALL';; *) exit 1;; esac\n"},
	} {
		result := runE2E(t, run)
		if result.err == nil || strings.Contains(result.out, "the test ran") {
			t.Errorf("%s: the test was run or the script passed: %v\n%s", name, result.err, result.out)
		}
		want := rulesWithout
		if run.rules != "" {
			want = run.rules
		}
		if result.rules != want {
			t.Errorf("%s: the rules were not put back:\n%s", name, result.rules)
		}
	}
}

func TestTheFullInstallScriptUninstallsThroughATerminalWhenTheTestDiesAndKeepsTheProgramUnlessTheInstallIsGone(t *testing.T) {
	needTools(t, "bash")
	dies := `mkdir -p "$E2E_ROOT_DIR/LaunchDaemons"
: > "$E2E_ROOT_DIR/` + installedPlist + `"
exit 1
`
	uninstall := `if [ "${FAKE_PTY:-}" = 1 ] && [ "$1 $2" = "node uninstall" ]; then rm -f "$E2E_ROOT_DIR/` + installedPlist + `"; fi
exit 0
`
	removed := runE2E(t, e2eRun{body: dies, program: uninstall})
	if removed.err == nil {
		t.Fatalf("a dying test passed:\n%s", removed.out)
	}
	if _, err := os.Stat(filepath.Join(removed.library, installedPlist)); !os.IsNotExist(err) {
		t.Errorf("the install was not removed through the terminal: %v\n%s", err, removed.out)
	}
	if _, err := os.Stat(filepath.Join(removed.library, "taskto-ci-programs")); !os.IsNotExist(err) {
		t.Errorf("the staged program was left after the install was gone: %v", err)
	}
	withoutTerminal := runE2E(t, e2eRun{body: dies, program: uninstall, pty: "exec \"$@\"\n"})
	if withoutTerminal.err == nil {
		t.Fatalf("a dying test passed:\n%s", withoutTerminal.out)
	}
	if _, err := os.Stat(filepath.Join(withoutTerminal.library, "taskto-ci-programs", "taskto")); err != nil {
		t.Errorf("the staged program was removed while the install is still there: %v\n%s", err, withoutTerminal.out)
	}
	if !strings.Contains(withoutTerminal.out, "still there after the fallback uninstall") {
		t.Errorf("the script did not say the install is still there:\n%s", withoutTerminal.out)
	}
	passing := runE2E(t, e2eRun{body: strings.Replace(dies, "exit 1\n", "", 1) + fullRunOutput, program: "exit 0\n"})
	if passing.err == nil {
		t.Errorf("a passing test that left its install behind was accepted:\n%s", passing.out)
	}
}

func TestTheFullInstallScriptDoesNothingAndRemovesNothingWithoutTheJobsClaim(t *testing.T) {
	needTools(t, "bash")
	ran := "echo the test ran; exit 1\n"
	uninstall := "echo the program ran >>\"$E2E_ROOT_DIR/program.log\"\nexit 0\n"
	for name, run := range map[string]e2eRun{
		"no claim":               {body: ran + fullRunOutput, program: uninstall, noClaim: true},
		"an earlier run's claim": {body: ran + fullRunOutput, program: uninstall, claim: "run 6 attempt 1 job go-macos-full-install\n"},
	} {
		result := runE2E(t, run)
		if result.err == nil || strings.Contains(result.out, "the test ran") || !strings.Contains(result.out, "has not claimed") {
			t.Errorf("%s: the run was not refused before the test: %v\n%s", name, result.err, result.out)
		}
		entries, err := os.ReadDir(result.library)
		if err != nil || len(entries) != 0 {
			t.Errorf("%s: the run touched the library: %v %v", name, entries, err)
		}
		if result.rules != rulesWithout {
			t.Errorf("%s: the rules changed:\n%s", name, result.rules)
		}
	}
}

func TestMacosWithoutSudoRestoreAloneUsesWhatAKilledRunLeftAndDoesNothingElse(t *testing.T) {
	needTools(t, "bash")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	script := filepath.Join(root, ".github", "scripts", "macos-without-sudo.sh")
	dir := t.TempDir()
	rules := filepath.Join(dir, "sudoers")
	if err := os.WriteFile(rules, []byte(rulesWithout), 0o640); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(dir, "backup")
	env := append(os.Environ(), "SUDOERS_FILE="+rules, "SUDOERS_DIR="+filepath.Join(dir, "none"), "SUDOERS_BACKUP_DIR="+backup)
	run := func(args ...string) (string, error) {
		cmd := exec.Command("bash", append([]string{script}, args...)...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("--restore"); err != nil {
		t.Fatalf("a restore with no backup failed: %v\n%s", err, out)
	}
	if got, _ := os.ReadFile(rules); string(got) != rulesWithout {
		t.Errorf("a restore with no backup changed the rules:\n%s", got)
	}
	if err := os.WriteFile(rules, []byte(strings.ReplaceAll(rulesWithout, "NOPASSWD: ", "")), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(backup, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"1.path": rules, "1.rules": rulesWithout, "2.path": filepath.Join(dir, "other"), "2.rules.partial": "half"} {
		if err := os.WriteFile(filepath.Join(backup, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := run("--restore"); err != nil {
		t.Fatalf("a restore of a killed run's backup failed: %v\n%s", err, out)
	}
	if got, _ := os.ReadFile(rules); string(got) != rulesWithout {
		t.Errorf("the rules were not put back:\n%s", got)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Errorf("the backup was left after it was used: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "other")); !os.IsNotExist(err) {
		t.Errorf("a half-written backup entry was restored: %v", err)
	}
	if out, err := run("--restore", "tester"); err == nil {
		t.Errorf("a restore with another argument passed:\n%s", out)
	}
}

func TestMacosWithoutSudoNeedsACommandAndALayoutItKnows(t *testing.T) {
	needTools(t, "bash")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	script := filepath.Join(root, ".github", "scripts", "macos-without-sudo.sh")
	dir := t.TempDir()
	rules := filepath.Join(dir, "sudoers")
	if err := os.WriteFile(rules, []byte(rulesWithout), 0o640); err != nil {
		t.Fatal(err)
	}
	dropins := filepath.Join(dir, "sudoers.d")
	if err := os.Mkdir(dropins, 0o755); err != nil {
		t.Fatal(err)
	}
	dropin := filepath.Join(dropins, "runner")
	if err := os.WriteFile(dropin, []byte("tester ALL=(ALL) NOPASSWD:ALL\nDefaults:tester !authenticate\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	no := filepath.Join(dir, "no")
	if err := os.WriteFile(no, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	visudo := filepath.Join(dir, "visudo")
	if err := os.WriteFile(visudo, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(dir, "backup")
	env := append(os.Environ(), "SUDOERS_FILE="+rules, "SUDOERS_DIR="+dropins, "SUDOERS_BACKUP_DIR="+backup, "VISUDO="+visudo, "PERSON_SUDO_PROBE="+no)
	run := func(args ...string) (string, error) {
		cmd := exec.Command("bash", append([]string{script}, args...)...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("tester"); err == nil {
		t.Errorf("a run with no command passed:\n%s", out)
	}
	if out, err := run("tester", "sh", "-c", "! grep -q -E 'NOPASSWD|!authenticate' \"$SUDOERS_FILE\" \"$SUDOERS_DIR\"/runner"); err == nil {
		t.Errorf("a run whose visudo refuses a file passed:\n%s", out)
	}
	if err := os.WriteFile(visudo, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := run("tester", "sh", "-c", "! grep -q -E 'NOPASSWD|!authenticate' \"$SUDOERS_FILE\" \"$SUDOERS_DIR\"/runner && grep -q '^Defaults:tester authenticate$' \"$SUDOERS_DIR\"/runner"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for path, want := range map[string]string{rules: rulesWithout, dropin: "tester ALL=(ALL) NOPASSWD:ALL\nDefaults:tester !authenticate\n"} {
		if got, _ := os.ReadFile(path); string(got) != want {
			t.Errorf("%s was not put back:\n%s", path, got)
		}
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Errorf("the backup was left: %v", err)
	}
	if err := os.Mkdir(backup, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := run("tester", "true"); err == nil || !strings.Contains(out, "did not put the sudoers rules back") {
		t.Errorf("a run over a backup that was never restored passed: %v\n%s", err, out)
	}
	if _, err := os.Stat(backup); err != nil {
		t.Errorf("the earlier run's backup was removed: %v", err)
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

func TestMacosWithoutSudoRestoreKeepsTheBackupWhenATargetIsNoLongerARegularFile(t *testing.T) {
	needTools(t, "bash")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	script := filepath.Join(root, ".github", "scripts", "macos-without-sudo.sh")
	for name, replace := range map[string]func(string) error{
		"a directory": func(path string) error { return os.Mkdir(path, 0o755) },
		"a link":      func(path string) error { return os.Symlink(path+".elsewhere", path) },
	} {
		dir := t.TempDir()
		rules := filepath.Join(dir, "sudoers")
		if err := replace(rules); err != nil {
			t.Fatal(err)
		}
		backup := filepath.Join(dir, "backup")
		if err := os.Mkdir(backup, 0o700); err != nil {
			t.Fatal(err)
		}
		for file, body := range map[string]string{"1.path": rules, "1.rules": rulesWithout} {
			if err := os.WriteFile(filepath.Join(backup, file), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("bash", script, "--restore")
		cmd.Env = append(os.Environ(), "SUDOERS_FILE="+rules, "SUDOERS_DIR="+filepath.Join(dir, "none"), "SUDOERS_BACKUP_DIR="+backup)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Errorf("%s: a restore over it passed:\n%s", name, out)
		}
		if got, readErr := os.ReadFile(filepath.Join(backup, "1.rules")); readErr != nil || string(got) != rulesWithout {
			t.Errorf("%s: the backup was not kept: %v", name, readErr)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 2 {
			t.Errorf("%s: the restore wrote beside or inside the target: %v", name, entries)
		}
		if info, statErr := os.Lstat(rules); statErr == nil && info.Mode().IsRegular() {
			t.Errorf("%s: the target was replaced by a regular file", name)
		}
	}
}

package main

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodes/update"
)

const desktopPackages = ".github/workflows/desktop-packages.yml"

func TestDesktopPreviewWorkflowOnlyReadsAndPublishesNothing(t *testing.T) {
	t.Parallel()
	text := readRepoFile(t, desktopPackages)
	if strings.Count(text, "permissions:") != 1 || !strings.Contains(text, "\npermissions:\n  contents: read\n\n") {
		t.Error("the workflow must have contents: read and no other permission")
	}
	for _, banned := range []string{"secrets.", "github.token", "GITHUB_TOKEN", "gh ", "self-hosted", "pull_request_target", "release upload", "git push", "environment:"} {
		if strings.Contains(text, banned) {
			t.Errorf("the workflow contains %q", banned)
		}
	}
	for _, line := range regexp.MustCompile(`(?m)uses: .*$`).FindAllString(text, -1) {
		if !regexp.MustCompile(`^uses: actions/[a-z-]+@[0-9a-f]{40} # v[0-9.]+$`).MatchString(line) {
			t.Errorf("%q is not an action pinned by commit", line)
		}
	}
	for _, block := range regexp.MustCompile(`(?m)^ +run: (?:\|\n(?: {10}.*\n|\n)+|.*\n)`).FindAllString(text, -1) {
		if strings.Contains(block, "${{") {
			t.Errorf("a command takes an expression and not an environment variable:\n%s", block)
		}
	}
}

func TestAPullRequestsDesktopBuildIsNeverOfferedAsThePreview(t *testing.T) {
	t.Parallel()
	text := readRepoFile(t, desktopPackages)
	const upload = "uses: actions/upload-artifact@"
	only := map[string]string{
		"name: taskto-desktop-preview\n": "github.event_name == 'workflow_dispatch' && inputs.version == ''",
		"name: taskto-desktop-release\n": "github.event_name == 'workflow_dispatch' && inputs.version != ''",
	}
	if !strings.Contains(text, "HANDED: ${{ github.event_name == 'workflow_dispatch' && 'handed' || 'unreviewed-pull-request-build' }}\n") {
		t.Error("a pull request's artifacts aren't named as unreviewed")
	}
	steps := strings.Split(text, "\n      - ")
	offered := map[string]int{}
	for _, step := range steps {
		step += "\n"
		if !strings.Contains(step, upload) {
			continue
		}
		kept := false
		for name, when := range only {
			if strings.Contains(step, name) {
				kept = true
				offered[name]++
				if !strings.Contains(step, "\n        if: "+when+"\n") {
					t.Errorf("packages are kept for a pull request, or for the wrong run:\n%s", step)
				}
			}
		}
		if kept {
			continue
		}
		if !strings.Contains(step, "name: ${{ env.HANDED }}-") || !strings.Contains(step, "retention-days: 1\n") {
			t.Errorf("an artifact between jobs lacks its name or its one day:\n%s", step)
		}
	}
	if len(offered) != 2 || offered["name: taskto-desktop-preview\n"] != 1 || offered["name: taskto-desktop-release\n"] != 1 {
		t.Errorf("the packages are kept by %v", offered)
	}
	if checkouts := strings.Count(text, "uses: actions/checkout@"); checkouts == 0 || strings.Count(text, "ref: ${{ github.event.pull_request.head.sha || github.sha }}\n") != checkouts {
		t.Error("a job checks out another commit than the one its version names")
	}
}

func TestThePanelIsBuiltOnceForEveryDesktopPackage(t *testing.T) {
	t.Parallel()
	text := readRepoFile(t, desktopPackages)
	jobs := map[string]string{}
	parts := regexp.MustCompile(`(?m)^  ([a-z-]+):\n    name:`).FindAllStringSubmatchIndex(text, -1)
	for i, at := range parts {
		end := len(text)
		if i+1 < len(parts) {
			end = parts[i+1][0]
		}
		jobs[text[at[2]:at[3]]] = text[at[0]:end]
	}
	if strings.Count(text, "make desktop-panel\n") != 1 || !strings.Contains(jobs["panel"], "make desktop-panel\n") || !strings.Contains(jobs["panel"], "name: ${{ env.HANDED }}-panel\n          path: desktop/panel/dist\n") {
		t.Error("the panel isn't built once, in the job panel, and handed over")
	}
	for name, script := range map[string]string{"linux": "linux.sh", "windows": "windows.sh", "macos": "macos.sh"} {
		taken := strings.Index(jobs[name], "name: ${{ env.HANDED }}-panel\n          path: desktop/panel/dist\n")
		built := strings.Index(jobs[name], "desktop/packaging/"+script)
		if !strings.Contains(jobs[name], "\n    needs: panel\n") || taken < 0 || built < taken {
			t.Errorf("%s doesn't take the one panel before it builds", name)
		}
	}
	for _, path := range []string{"desktop/panel/**", "desktop/assets.go", "web/desktop-panel/**", "web/vite.panel.config.ts", "web/src/desktopPanel/**", "web/src/ui/**", "web/src/i18n/*", "web/package.json", "pnpm-lock.yaml", "Makefile"} {
		if !strings.Contains(text, "'"+path+"'") {
			t.Errorf("a change of %s doesn't build the packages", path)
		}
	}
}

func TestADesktopPackageNeverCarriesThePlaceholderPage(t *testing.T) {
	t.Parallel()
	common := readRepoFile(t, "desktop/packaging/common.sh")
	if !strings.Contains(common, "\nbash \"$packaging/panel.sh\"\n") || !strings.Contains(common, "\n\tbash \"$packaging/panel.sh\" \"$1\"\n}") {
		t.Error("the packages are built without panel.sh before and after the app")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the script runs in bash")
	}
	script, err := filepath.Abs("../../desktop/packaging/panel.sh")
	if err != nil {
		t.Fatal(err)
	}
	const page = "<!doctype html>\n<script type=\"module\" src=\"./assets/index-abc.js\"></script>\n"
	const holds = "\x00panel/dist/index.html\x00panel/dist/assets/index-abc.js\x00" + page
	built := map[string]string{"desktop/panel/dist/index.html": page, "desktop/panel/dist/assets/index-abc.js": "x"}
	for name, c := range map[string]struct {
		files   map[string]string
		program string
		want    bool
	}{
		"the built panel":              {built, "", true},
		"no page":                      {map[string]string{"desktop/panel/dist/.gitkeep": ""}, "", false},
		"an empty page":                {map[string]string{"desktop/panel/dist/index.html": ""}, "", false},
		"a page without its script":    {map[string]string{"desktop/panel/dist/index.html": page}, "", false},
		"a page that loads nothing":    {map[string]string{"desktop/panel/dist/index.html": "<p>built without its panel</p>"}, "", false},
		"a program with the panel":     {built, holds, true},
		"a program without the page":   {built, "\x00panel/dist/.gitkeep\x00panel/placeholder/index.html\x00", false},
		"a program without the script": {built, "\x00panel/dist/index.html\x00" + page, false},
		"a program with another page":  {built, strings.Replace(holds, page, "<script src=\"./assets/index-old.js\">", 1), false},
	} {
		dir := t.TempDir()
		args := []string{script}
		if c.program != "" {
			c.files = mapWith(c.files, "program", c.program)
			args = append(args, "program")
		}
		for file, content := range c.files {
			if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(file)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("bash", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); (err == nil) != c.want {
			t.Errorf("%s: %v, want accepted %v\n%s", name, err, c.want, out)
		}
	}
}

func mapWith(files map[string]string, name, content string) map[string]string {
	more := maps.Clone(files)
	more[name] = content
	return more
}

func TestTheInstallChecksWaitForThePanelsOwnWords(t *testing.T) {
	t.Parallel()
	declared := regexp.MustCompile(`(?m)^const panelShows = ".+"$`)
	app, check := declared.FindString(readRepoFile(t, "desktop/main.go")), declared.FindString(readRepoFile(t, ".github/scripts/windowcheck/main.go"))
	if app == "" || app != check {
		t.Errorf("the app says %q and the check waits for %q", app, check)
	}
	for _, system := range []string{"linux.sh", "macos.sh", "windows.ps1"} {
		if !regexp.MustCompile(`(?m)^.*[Cc]heck"?.* -panel\b`).MatchString(readRepoFile(t, "desktop/packaging/check/"+system)) {
			t.Errorf("%s doesn't look at the panel", system)
		}
	}
}

func TestTheNodeOfTheDebGetsNoUserNamespaces(t *testing.T) {
	t.Parallel()
	profiles := strings.Split(readRepoFile(t, "desktop/packaging/linux/apparmor"), "\nprofile ")
	if len(profiles) != 3 {
		t.Fatalf("%d profiles, want the app's and the node's", len(profiles)-1)
	}
	app, node := profiles[1], profiles[2]
	if !strings.HasPrefix(app, "taskto-desktop /usr/lib/taskto-desktop/taskto-desktop ") || !strings.Contains(app, "\n  userns,\n") {
		t.Error("the app's profile doesn't let WebKit's sandbox start")
	}
	if !strings.HasPrefix(node, "taskto-desktop-node /usr/lib/taskto-desktop/taskto ") || strings.Contains(node, "userns") {
		t.Error("the node keeps the app's profile or may use user namespaces")
	}
}

func TestADesktopPreviewVersionIsNoReleaseToAnUpdater(t *testing.T) {
	t.Parallel()
	script := readRepoFile(t, "desktop/packaging/version.sh")
	if !strings.Contains(script, `echo "0.0.0-preview.$run.g$(git rev-parse --short=12 HEAD)"`) {
		t.Fatal("version.sh makes another version: check it against the updaters")
	}
	for _, version := range []string{"0.0.0-preview.7.g0123456789ab", "v0.0.0-preview.7.g0123456789ab"} {
		if _, ok := update.ParseVersion(version); ok {
			t.Errorf("a node's updater takes %s for a release", version)
		}
	}
}

func TestDesktopDownloadsArePinnedByChecksum(t *testing.T) {
	t.Parallel()
	common := readRepoFile(t, "desktop/packaging/common.sh")
	if !strings.Contains(common, "sha256sum -c -") {
		t.Error("download doesn't check what it downloads")
	}
	for script, pins := range map[string]int{"linux.sh": 2, "windows.sh": 1, "macos.sh": 0} {
		text := readRepoFile(t, "desktop/packaging/"+script)
		if got := len(regexp.MustCompile(`_sha256=[0-9a-f]{64}\b`).FindAllString(text, -1)); got != pins {
			t.Errorf("%s pins %d checksums, want %d", script, got, pins)
		}
		if regexp.MustCompile(`\b(curl|wget)\b`).MatchString(text) {
			t.Errorf("%s downloads without download, which checks the file", script)
		}
	}
}

func TestTheDesktopAppsIdentifierNeverChanges(t *testing.T) {
	t.Parallel()
	const id = "ai.taskto.desktop"
	for file, want := range map[string]string{
		"desktop/packaging/macos/Info.plist":                "<key>CFBundleIdentifier</key>\n\t<string>" + id + "</string>",
		"desktop/packaging/linux/ai.taskto.desktop.desktop": "StartupWMClass=" + id + "\n",
		"desktop/packaging/windows/installer.nsi":           `CurrentVersion\Uninstall\` + id + `"`,
		"desktop/main.go": `"` + id + `"`,
	} {
		if !strings.Contains(readRepoFile(t, file), want) {
			t.Errorf("%s doesn't name %s", file, id)
		}
	}
}

func TestDesktopPackagesNeverRemoveWhatThePersonHas(t *testing.T) {
	t.Parallel()
	installer := readRepoFile(t, "desktop/packaging/windows/installer.nsi")
	for _, line := range regexp.MustCompile(`(?m)^\s*(?:Delete|RMDir)\b.*$`).FindAllString(installer, -1) {
		if !regexp.MustCompile(`^\s*(?:Delete "(?:\$INSTDIR\\[a-zA-Z.-]+|\$SMPROGRAMS\\taskto\.lnk)"|RMDir "\$INSTDIR")$`).MatchString(line) {
			t.Errorf("the Windows uninstaller removes more than it installed: %q", line)
		}
	}
	if !strings.Contains(installer, "RequestExecutionLevel user\n") {
		t.Error("the Windows installer asks for administrator rights")
	}
	for _, script := range []string{"postinst", "prerm"} {
		if regexp.MustCompile(`\brm\b|/home|\$HOME`).MatchString(readRepoFile(t, "desktop/packaging/linux/"+script)) {
			t.Errorf("the .deb's %s removes files", script)
		}
	}
}

func TestAPackageNeverTakesUpdatesFromTheTestSource(t *testing.T) {
	t.Parallel()
	mark := regexp.MustCompile(`(?m)^const updateTestMark = "(.+)"$`).FindStringSubmatch(readRepoFile(t, "desktop/update_source_check.go"))
	common := readRepoFile(t, "desktop/packaging/common.sh")
	if mark == nil || !strings.Contains(common, `update_mark="`+mark[1]+`"`) || !strings.Contains(common, `if grep -qaF "$update_mark" "$1"; then`) {
		t.Error("common.sh doesn't look for the test source's mark in what it built")
	}
	if !strings.HasPrefix(readRepoFile(t, "desktop/update_source_check.go"), "//go:build updatetest\n") {
		t.Error("the test source is in every build")
	}
	shipped := readRepoFile(t, "desktop/update_source.go")
	if !strings.HasPrefix(shipped, "//go:build !updatetest\n") || !strings.Contains(shipped, "func updateSource(string) (update.Source, error) { return update.NewSource() }\n") {
		t.Error("a shipped app takes its updates from somewhere else than the pinned release source")
	}
	files, err := filepath.Glob("../../desktop/*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, file := range files {
		if name := filepath.Base(file); name != "update_source_check.go" && !strings.HasSuffix(name, "_test.go") {
			if text := readRepoFile(t, "desktop/"+name); strings.Contains(text, "update.Source{") || strings.Contains(text, "update-test.json") {
				t.Errorf("%s makes a release source of its own", name)
			}
		}
	}
	workflow := readRepoFile(t, desktopPackages)
	for _, step := range strings.Split(workflow, "\n      - ") {
		if strings.Contains(step, "UPDATE_TEST=") && !strings.Contains(step, "\n        if: inputs.version == ''\n") {
			t.Errorf("a release builds the updater's test versions:\n%s", step)
		}
	}
	if strings.Count(workflow, "UPDATE_TEST=") != 3 {
		t.Error("the update isn't checked on each system")
	}
}

func TestTheVersionsAPackageMayHave(t *testing.T) {
	needTools(t, "bash", "git")
	run := func(release, number string) (string, error) {
		cmd := exec.Command("bash", "desktop/packaging/version.sh", number)
		cmd.Dir = "../.."
		cmd.Env = append(os.Environ(), "RELEASE_VERSION="+release)
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	if version, err := run("v1.2.3", "7"); err != nil || version != "v1.2.3" {
		t.Errorf("a release: %q %v", version, err)
	}
	if version, err := run("", "7"); err != nil || !regexp.MustCompile(`^0\.0\.0-preview\.7\.g[0-9a-f]{12}$`).MatchString(version) {
		t.Errorf("a preview: %q %v", version, err)
	}
	for _, bad := range []string{"1.2.3", "v1.2", "v01.2.3", "v1.2.3-rc1", "v1.2.70000000", "v1.2.3; true"} {
		if version, err := run(bad, "7"); err == nil {
			t.Errorf("%q became %q", bad, version)
		}
	}
}

func TestAReleaseIsPackedWithoutTheUpdatersCheck(t *testing.T) {
	t.Parallel()
	_, step, found := strings.Cut(readRepoFile(t, desktopPackages), "\n      - name: Pack what the install job takes\n        run: |\n")
	step, _, ends := strings.Cut(step, "\n      - ")
	if !found || !ends {
		t.Fatal("the step that packs the Linux packages is not there")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the step runs in bash on Linux")
	}
	for _, test := range []bool{false, true} {
		temp, tools := t.TempDir(), t.TempDir()
		files := map[string]string{filepath.Join(tools, "go"): "#!/bin/sh\nwhile [ \"$1\" != -o ]; do shift; done\necho built >\"$2\"\n", filepath.Join(temp, "packages", "a.deb"): "a"}
		if test {
			files[filepath.Join(temp, "packages", "update-test", "b.AppImage")] = "b"
		}
		for path, content := range files {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.CommandContext(t.Context(), "bash", "-e", "-o", "pipefail", "-c", step)
		cmd.Env = append(os.Environ(), "RUNNER_TEMP="+temp, "PATH="+tools+":"+os.Getenv("PATH"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("with the updater's check %v: %v\n%s", test, err, out)
		}
		left, err := os.ReadDir(filepath.Join(temp, "packages"))
		if err != nil || len(left) != 1 || left[0].Name() != "a.deb" {
			t.Errorf("the packages handed on are %v, %v", left, err)
		}
	}
}

func TestAReleasesMenuEntryIsNoPreview(t *testing.T) {
	t.Parallel()
	entry := readRepoFile(t, "desktop/packaging/linux/ai.taskto.desktop.desktop")
	if strings.Contains(entry, "(") || !strings.Contains(entry, "computer@PREVIEW@\n") || !strings.Contains(entry, "computador@PREVIEW_PT@\n") {
		t.Errorf("the entry says by itself what kind of build it is:\n%s", entry)
	}
	script := readRepoFile(t, "desktop/packaging/linux.sh")
	fill := regexp.MustCompile(`(?m)^sed .*@PREVIEW_PT@.*$`).FindString(script)
	if fill == "" || strings.Count(script, `"$packaging/linux/$id.desktop"`) != 1 {
		t.Fatal("a package takes the entry without filling it in")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the script runs in bash")
	}
	for preview, want := range map[string]string{"": "Comment=taskto on this computer\nComment[pt_BR]=taskto neste computador\n", " (preview)": "Comment=taskto on this computer (preview)\nComment[pt_BR]=taskto neste computador (prévia)\n"} {
		work := t.TempDir()
		cmd := exec.CommandContext(t.Context(), "bash", "-euo", "pipefail", "-c", fill)
		cmd.Dir = filepath.Join("..", "..")
		cmd.Env = append(os.Environ(), "preview="+preview, "work="+work, "packaging=desktop/packaging", "id=ai.taskto.desktop")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if made, err := os.ReadFile(filepath.Join(work, "ai.taskto.desktop.desktop")); err != nil || !strings.Contains(string(made), want) || strings.Contains(string(made), "@") {
			t.Errorf("preview %q: %s %v", preview, made, err)
		}
	}
}

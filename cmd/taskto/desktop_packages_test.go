package main

import (
	"regexp"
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
	const (
		upload  = "uses: actions/upload-artifact@"
		preview = "name: taskto-desktop-preview\n"
	)
	if !strings.Contains(text, "HANDED: ${{ github.event_name == 'workflow_dispatch' && 'handed' || 'unreviewed-pull-request-build' }}\n") {
		t.Error("a pull request's artifacts aren't named as unreviewed")
	}
	steps := strings.Split(text, "\n      - ")
	previews := 0
	for _, step := range steps {
		step += "\n"
		if !strings.Contains(step, upload) {
			continue
		}
		if strings.Contains(step, preview) {
			previews++
			if !strings.Contains(step, "\n        if: github.event_name == 'workflow_dispatch'\n") {
				t.Errorf("the preview is uploaded for a pull request too:\n%s", step)
			}
			continue
		}
		if !strings.Contains(step, "name: ${{ env.HANDED }}-") || !strings.Contains(step, "retention-days: 1\n") {
			t.Errorf("an artifact between jobs lacks its name or its one day:\n%s", step)
		}
	}
	if previews != 1 {
		t.Errorf("%d steps upload the preview, want 1", previews)
	}
	if checkouts := strings.Count(text, "uses: actions/checkout@"); checkouts == 0 || strings.Count(text, "ref: ${{ github.event.pull_request.head.sha || github.sha }}\n") != checkouts {
		t.Error("a job checks out another commit than the one its version names")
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

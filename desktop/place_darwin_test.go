package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodes/update"
)

func TestWhichMacAppRuns(t *testing.T) {
	none := func(string) string { return "" }
	dir := filepath.Join(t.TempDir(), "taskto.app")
	if at := findPlace(dir+"/"+bundleProgram, none); at.kind != update.AppDmg || at.target != dir || at.problem != reasonNotWritable {
		t.Errorf("an app that isn't there: %+v", at)
	}
	moved := "/private/var/folders/x/T/AppTranslocation/1-2/d/taskto.app"
	if at := findPlace(moved+"/"+bundleProgram, none); at.problem != reasonTranslocated {
		t.Errorf("%+v", at)
	}
	if at := findPlace("/usr/local/bin/taskto-desktop", none); at.kind != "" {
		t.Errorf("%+v", at)
	}
}

func TestWhoSignedAnApp(t *testing.T) {
	identifier, team := readSignature("Executable=/a\nIdentifier=ai.taskto.desktop\nTeamIdentifier=not set\n")
	if identifier != bundleID || team != "" {
		t.Errorf("%q %q", identifier, team)
	}
	if _, team := readSignature("Identifier=x\nTeamIdentifier=ABCDE12345\n"); team != "ABCDE12345" {
		t.Errorf("%q", team)
	}
}

const (
	smallPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>ai.taskto.desktop</string><key>CFBundleExecutable</key><string>taskto-desktop</string><key>CFBundlePackageType</key><string>APPL</string><key>TasktoVersion</key><string>VERSION</string></dict></plist>
`
	smallProgram = `package main

import "os"

var version string

func main() { _, _ = os.Stdout.WriteString(version + "\n") }
`
)

func must(t *testing.T, program string, args ...string) {
	t.Helper()
	if out, err := exec.CommandContext(t.Context(), program, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %q: %v\n%s", program, args, err, out)
	}
}

func smallApp(t *testing.T, bundle, version string) {
	t.Helper()
	source := filepath.Join(t.TempDir(), "main.go")
	if err := os.MkdirAll(filepath.Join(bundle, "Contents", "MacOS"), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{source: smallProgram, filepath.Join(bundle, "Contents", "Info.plist"): strings.Replace(smallPlist, "VERSION", version, 1)} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, program := range []string{bundleNode, bundleProgram} {
		must(t, "go", "build", "-ldflags", "-X main.version="+version, "-o", filepath.Join(bundle, program), source)
	}
	must(t, "/usr/bin/codesign", "--force", "--deep", "-s", "-", bundle)
}

func smallImage(t *testing.T, folder updateFolder, version string) {
	t.Helper()
	content := t.TempDir()
	smallApp(t, filepath.Join(content, "taskto.app"), version)
	must(t, "/usr/bin/hdiutil", "create", "-quiet", "-ov", "-srcfolder", content, "-fs", "HFS+", "-format", "UDZO", folder.pack(update.AppDmg))
}

func TestTheAppInstalledIsTheOneInTheCheckedImage(t *testing.T) {
	folder, target := updateFolder(t.TempDir()), filepath.Join(t.TempDir(), "taskto.app")
	smallApp(t, target, "v1.0.0")
	smallImage(t, folder, "v1.1.0")
	j := journal{Kind: update.AppDmg, Target: target, From: "v1.0.0", To: "v1.1.0"}
	stale := folder.path("mount")
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	must(t, "/usr/bin/hdiutil", "attach", "-quiet", "-nobrowse", "-readonly", "-mountpoint", stale, folder.pack(update.AppDmg))
	if err := prepareUpdate(t.Context(), j, folder); err != nil {
		t.Fatalf("with an image left mounted: %v", err)
	}
	if _, err := os.Lstat(stagingFor(target)); err == nil || mounted(stale) {
		t.Fatal("an unpacked app or a mounted image waits for the installation")
	}
	smallApp(t, stagingFor(target), "v1.1.0")
	planted := filepath.Join("Contents", "Resources", "planted")
	if err := os.MkdirAll(filepath.Join(stagingFor(target), "Contents", "Resources"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagingFor(target), planted), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	must(t, "/usr/bin/codesign", "--force", "--deep", "-s", "-", stagingFor(target))
	at := systemPlatform{}
	if err := at.replace(j, folder); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(target, planted)); err == nil {
		t.Fatal("an app that was not in the image was installed")
	}
	if bundleVersion(target) != "v1.1.0" || bundleVersion(stagingFor(target)) != "v1.0.0" {
		t.Fatal("the two versions were not swapped")
	}
	if err := at.restore(j, folder); err != nil || bundleVersion(target) != "v1.0.0" {
		t.Fatal("the earlier version did not come back", err)
	}
}

func TestAToolThatFailedIsToldFromABadApp(t *testing.T) {
	folder, target := updateFolder(t.TempDir()), filepath.Join(t.TempDir(), "taskto.app")
	smallApp(t, target, "v1.0.0")
	if err := os.WriteFile(folder.pack(update.AppDmg), []byte("no image"), 0o600); err != nil {
		t.Fatal(err)
	}
	j := journal{Kind: update.AppDmg, Target: target, From: "v1.0.0", To: "v1.1.0"}
	if err := prepareUpdate(t.Context(), j, folder); reasonOf(err, "") != reasonTool {
		t.Errorf("hdiutil failed: %v", err)
	}
	over, cancel := context.WithCancel(t.Context())
	cancel()
	if err := checkBundle(over, target, target); reasonOf(err, "") != reasonTool {
		t.Errorf("codesign was cut off: %v", err)
	}
	if err := os.WriteFile(filepath.Join(target, bundleNode), []byte("changed"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := checkBundle(t.Context(), target, target); reasonOf(err, "") != reasonPackage {
		t.Errorf("a changed app: %v", err)
	}
}

func TestAnImageIsDetachedWhenThePreparationIsCutOff(t *testing.T) {
	folder := updateFolder(t.TempDir())
	smallImage(t, folder, "v1.1.0")
	ctx, cancel := context.WithCancel(t.Context())
	err := withImage(ctx, folder.pack(update.AppDmg), folder.path("mount"), func(mount string) error {
		if !mounted(mount) {
			t.Error("the image is not mounted")
		}
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) || mounted(folder.path("mount")) {
		t.Fatalf("%v, still mounted: %v", err, mounted(folder.path("mount")))
	}
}

func TestTheMacAppStartsAgainAsTheBundleThePersonStarted(t *testing.T) {
	const link = "taskto://pair"
	for _, tc := range []struct {
		at   place
		link string
		want []string
	}{
		{place{kind: update.AppDmg, target: "/Applications/taskto.app"}, link, []string{"/usr/bin/open", "-n", "-a", "/Applications/taskto.app", link}},
		{place{kind: update.AppDmg, target: "/Applications/taskto.app"}, "", []string{"/usr/bin/open", "-n", "-a", "/Applications/taskto.app"}},
		{place{}, link, []string{"self", "-taskto", "client", "--", link}},
	} {
		if program, args := commandAgain(tc.at, "self", "client", tc.link); !slices.Equal(append([]string{program}, args...), tc.want) {
			t.Errorf("%s %q, want %q", program, args, tc.want)
		}
	}
}

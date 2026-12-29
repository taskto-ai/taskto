package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodes/update"
)

func variables(set map[string]string) func(string) string {
	return func(name string) string { return set[name] }
}

func TestWhichLinuxPackageRuns(t *testing.T) {
	dir := t.TempDir()
	image := filepath.Join(dir, "taskto.AppImage")
	if err := os.WriteFile(image, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(image, link); err != nil {
		t.Fatal(err)
	}
	mounted := map[string]string{"APPIMAGE": link, "APPDIR": "/tmp/.mount_x"}
	inside := "/tmp/.mount_x/usr/lib/taskto-desktop/taskto-desktop"
	if at := findPlace(inside, variables(mounted)); at != (place{kind: update.AppImage, target: image}) {
		t.Errorf("%+v", at)
	}
	if at := findPlace("/home/a/go/bin/taskto-desktop", variables(mounted)); at.kind != "" {
		t.Errorf("a program outside the image would replace it: %+v", at)
	}
	if at := findPlace(inside, variables(nil)); at.kind != "" {
		t.Errorf("%+v", at)
	}
	if at := findPlace(debPrograms+"/taskto-desktop", variables(mounted)); at.kind != update.AppDeb {
		t.Errorf("%+v", at)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o700) }()
	if at := findPlace(inside, variables(mounted)); at.problem != reasonNotWritable {
		t.Errorf("%+v", at)
	}
}

func hashOf(path string) (string, error) {
	data, err := os.ReadFile(path)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), err
}

func script(t *testing.T, path, version, does string) {
	t.Helper()
	text := "#!/bin/sh\n[ \"${1:-}\" != --version ] || { echo " + version + "; exit 0; }\n" + does + "\n"
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestANewVersionThatHangsEndsWithAllItStarted(t *testing.T) {
	dir := t.TempDir()
	target, inner := filepath.Join(dir, "taskto.AppImage"), filepath.Join(dir, "inner")
	script(t, target, "v1.1.0", "sh -c 'echo $$ >\""+inner+"\"; exec sleep 60' &\nwait")
	app, err := systemPlatform{}.launch(journal{Target: target}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	eventually(t, "the program inside the image runs", func() bool {
		data, _ := os.ReadFile(inner)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		return pid > 0
	})
	app.end()
	eventually(t, "the program inside the image ended", func() bool {
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		return err != nil || strings.Contains(string(stat), ") Z ")
	})
}

func TestAnExtractedAppImageStaysOne(t *testing.T) {
	const wanted = "APPIMAGE_EXTRACT_AND_RUN=1"
	if env := cleanEnvironment([]string{"HOME=/h", "APPDIR=/tmp/appimage_extracted_0a", "APPIMAGE=/a"}); !slices.Equal(env, []string{"HOME=/h", wanted}) {
		t.Errorf("%q", env)
	}
	if env := cleanEnvironment([]string{"HOME=/h", "APPDIR=/tmp/.mount_taskto"}); slices.Contains(env, wanted) {
		t.Errorf("%q", env)
	}
}

func TestTheAppStartsAgainAsTheProgramThePersonStarted(t *testing.T) {
	dir := t.TempDir()
	said := filepath.Join(dir, "said")
	program := func(name string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\necho \"$0 $* [$APPIMAGE]\" >\""+said+".new\"\nmv \""+said+".new\" \""+said+"\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	image, self := program("taskto.AppImage"), program("taskto-desktop")
	t.Setenv("APPIMAGE", image)
	for _, tc := range []struct {
		at   place
		link string
		want string
	}{
		{place{kind: update.AppImage, target: image}, "taskto://pair", image + " -- taskto://pair []"},
		{place{kind: update.AppDeb, target: self}, "", self + "  []"},
		{place{}, "taskto://pair", self + " -taskto client -- taskto://pair []"},
	} {
		if err := startsAgain(tc.at, self, "client")(tc.link); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the program to start", func() bool { _, err := os.Stat(said); return err == nil })
		if got, _ := os.ReadFile(said); strings.TrimSpace(string(got)) != tc.want {
			t.Errorf("%q, want %q", got, tc.want)
		}
		_ = os.Remove(said)
	}
}

func TestAnUpdateThatCantBeUndoneStillStartsTheApp(t *testing.T) {
	data := t.TempDir()
	folder := updatesIn(data)
	if err := os.MkdirAll(filepath.Join(folder.helper(), "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := folder.save(journal{ID: "one", Phase: phaseReplacing, To: "v1.1.0", From: "v1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if _, outcome, goesOn := startAfterUpdate(data, place{kind: update.AppImage}, false); !goesOn || outcome != (refusedUpdate{"v1.1.0", reasonRestore}) {
		t.Fatalf("goes on %v, %+v", goesOn, outcome)
	}
}

func TestAnAppImageIsReplacedAndABrokenOneIsTakenBack(t *testing.T) {
	for name, c := range map[string]struct {
		does string
		left string
	}{
		"healthy": {"[ -z \"${APPIMAGE:-}\" ] && printf one >\"$TASKTO_TEST_HEALTHY\"; exec sleep 5", "v1.1.0"},
		"broken":  {"exit 3", "v1.0.0"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("APPIMAGE", "/old")
			folder := updateFolder(t.TempDir())
			t.Setenv("TASKTO_TEST_HEALTHY", folder.healthy())
			target := filepath.Join(t.TempDir(), "taskto.AppImage")
			script(t, target, "v1.0.0", "exit 0")
			script(t, folder.pack(update.AppImage), "v1.1.0", c.does)
			sum, err := hashOf(folder.pack(update.AppImage))
			if err != nil {
				t.Fatal(err)
			}
			j := journal{ID: "one", Phase: phasePrepared, Kind: update.AppImage, Target: target, From: "v1.0.0", To: "v1.1.0", SHA256: sum}
			if err := prepareUpdate(t.Context(), j, folder); err != nil {
				t.Fatal(err)
			}
			wrong := j
			wrong.To = "v9.9.9"
			if prepareUpdate(t.Context(), wrong, folder) == nil {
				t.Fatal("a package of another version was accepted")
			}
			if err := folder.save(j); err != nil {
				t.Fatal(err)
			}
			h := helper{folder: folder, platform: systemPlatform{}, within: 10 * time.Second, output: io.Discard}
			if err := h.install(j); err != nil {
				t.Fatal(err)
			}
			if err := saysVersion(t.Context(), target, c.left); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAnAppImageInstalledOnQuitStartsOnlyWhenThePersonOpensIt(t *testing.T) {
	for name, c := range map[string]struct {
		does string
		left string
	}{
		"healthy": {"echo new >>\"$TASKTO_TEST_OPENED\"; printf one >\"$TASKTO_TEST_HEALTHY\"; exec sleep 5", "v1.1.0"},
		"broken":  {"echo new >>\"$TASKTO_TEST_OPENED\"; exit 3", "v1.0.0"},
	} {
		t.Run(name, func(t *testing.T) {
			folder := updateFolder(t.TempDir())
			opened := filepath.Join(t.TempDir(), "opened")
			t.Setenv("TASKTO_TEST_HEALTHY", folder.healthy())
			t.Setenv("TASKTO_TEST_OPENED", opened)
			target := filepath.Join(t.TempDir(), "taskto.AppImage")
			script(t, target, "v1.0.0", "echo earlier >>\"$TASKTO_TEST_OPENED\"")
			script(t, folder.pack(update.AppImage), "v1.1.0", c.does)
			sum, err := hashOf(folder.pack(update.AppImage))
			if err != nil {
				t.Fatal(err)
			}
			j := journal{ID: "one", Phase: phasePrepared, Quit: true, Kind: update.AppImage, Target: target, From: "v1.0.0", To: "v1.1.0", SHA256: sum}
			if err := errors.Join(prepareUpdate(t.Context(), j, folder), folder.save(j)); err != nil {
				t.Fatal(err)
			}
			h := &helper{folder: folder, platform: systemPlatform{}, within: time.Minute, output: io.Discard}
			h.finishes(t)
			if err := saysVersion(t.Context(), target, "v1.1.0"); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(opened); err == nil {
				t.Fatal("the app opened by itself after Quit")
			}
			plan, j, _ := planStart(folder, "v1.1.0", false)
			if plan != startProve {
				t.Fatalf("plan %d", plan)
			}
			j.Quit = false
			if err := folder.save(j); err != nil {
				t.Fatal(err)
			}
			h.finishes(t)
			if err := saysVersion(t.Context(), target, c.left); err != nil {
				t.Fatal(err)
			}
			if c.left == "v1.0.0" {
				eventually(t, "the earlier version opened", func() bool {
					data, _ := os.ReadFile(opened)
					return string(data) == "new\nearlier\n"
				})
			}
		})
	}
}

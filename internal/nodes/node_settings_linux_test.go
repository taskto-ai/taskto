package nodes

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeSettings(t *testing.T, dir, content string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, nodeSettingsFile)
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestNodeSettingsMissingMeansDefaults(t *testing.T) {
	got, err := LoadNodeBrowserSettings(stateRoot(t, t.TempDir()))
	if err != nil || got != (NodeBrowserSettings{}) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestNodeSettingsAreRead(t *testing.T) {
	for content, want := range map[string]NodeBrowserSettings{
		`{}`:                              {},
		`{"chrome":"/opt/chrome/chrome"}`: {Chrome: "/opt/chrome/chrome"},
		`{"allow_lan":true}`:              {AllowLAN: true},
		` {"allow_lan":false,"chrome":"/c"} ` + "\n": {Chrome: "/c"},
		`{"chrome":"/c","allow_lan":true}`:           {Chrome: "/c", AllowLAN: true},
	} {
		dir := t.TempDir()
		writeSettings(t, dir, content, 0o600)
		if got, err := LoadNodeBrowserSettings(stateRoot(t, dir)); err != nil || got != want {
			t.Errorf("%s: %+v %v", content, got, err)
		}
	}
	dir := t.TempDir()
	writeSettings(t, dir, `{"allow_lan":true}`, 0o400)
	if got, err := LoadNodeBrowserSettings(stateRoot(t, dir)); err != nil || !got.AllowLAN {
		t.Errorf("a read-only file: %+v %v", got, err)
	}
}

func TestNodeSettingsAreReadStrictly(t *testing.T) {
	big := `{"chrome":"/` + strings.Repeat("a", nodeSettingsMaxBytes) + `"}`
	for name, content := range map[string]string{
		"empty":              "",
		"blank":              "  \n",
		"not an object":      `[]`,
		"a string":           `"/opt/chrome"`,
		"truncated":          `{"chrome":"/opt/chrome"`,
		"trailing data":      `{"allow_lan":true} {}`,
		"trailing garbage":   `{"allow_lan":true}x`,
		"unknown field":      `{"allow_lan":true,"proxy":"x"}`,
		"a case variant":     `{"Chrome":"/opt/chrome"}`,
		"a case variant lan": `{"ALLOW_LAN":true}`,
		"duplicate chrome":   `{"chrome":"/a","chrome":"/b"}`,
		"duplicate lan":      `{"allow_lan":false,"allow_lan":true}`,
		"null chrome":        `{"chrome":null}`,
		"null lan":           `{"allow_lan":null}`,
		"string lan":         `{"allow_lan":"true"}`,
		"number lan":         `{"allow_lan":1}`,
		"number chrome":      `{"chrome":5}`,
		"empty chrome":       `{"chrome":""}`,
		"relative chrome":    `{"chrome":"chrome"}`,
		"unclean chrome":     `{"chrome":"/opt/../bin/chrome"}`,
		"nul in chrome":      `{"chrome":"/opt/chr\u0000ome"}`,
		"invalid utf-8":      "{\"chrome\":\"/opt/\xff\"}",
		"over the limit":     big,
	} {
		dir := t.TempDir()
		writeSettings(t, dir, content, 0o600)
		if got, err := LoadNodeBrowserSettings(stateRoot(t, dir)); err == nil {
			t.Errorf("%s was read as %+v", name, got)
		}
	}
}

func TestNodeSettingsFileMustBeARegularPrivateFileOfThisUser(t *testing.T) {
	for _, mode := range []os.FileMode{0o640, 0o604, 0o644, 0o660, 0o700, 0o666} {
		dir := t.TempDir()
		writeSettings(t, dir, `{"allow_lan":true}`, mode)
		if _, err := LoadNodeBrowserSettings(stateRoot(t, dir)); err == nil {
			t.Errorf("mode %o was accepted", mode)
		}
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, nodeSettingsFile), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadNodeBrowserSettings(stateRoot(t, dir)); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Errorf("a directory with the file's mode: %v", err)
	}
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "real.json"), []byte(`{"allow_lan":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.json", filepath.Join(dir, nodeSettingsFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadNodeBrowserSettings(stateRoot(t, dir)); err == nil {
		t.Error("a link was accepted")
	}
	dir = t.TempDir()
	if err := os.Symlink("missing.json", filepath.Join(dir, nodeSettingsFile)); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadNodeBrowserSettings(stateRoot(t, dir)); err == nil {
		t.Errorf("a dangling link was read as %+v", got)
	}
	dir = t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, nodeSettingsFile), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := make(chan error, 1)
	go func() {
		_, err := LoadNodeBrowserSettings(stateRoot(t, dir))
		loaded <- err
	}()
	select {
	case err := <-loaded:
		if err == nil || !strings.Contains(err.Error(), "regular file") {
			t.Errorf("a named pipe: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading a named pipe blocked the start")
	}
}

func TestNodeSettingsOfAnotherUserAreRefused(t *testing.T) {
	dir := t.TempDir()
	writeSettings(t, dir, `{"allow_lan":true}`, 0o600)
	if err := os.Chown(filepath.Join(dir, nodeSettingsFile), os.Getuid()+1234, -1); err != nil {
		t.Skip("cannot change an owner here: run as root in a Linux container")
	}
	if got, err := LoadNodeBrowserSettings(stateRoot(t, dir)); err == nil {
		t.Fatalf("a file of another user was read as %+v", got)
	}
}

func TestNodeStateDirRefusesAnAncestorOfAnotherUser(t *testing.T) {
	for _, rel := range []string{".local", ".local/state"} {
		t.Run(rel, func(t *testing.T) {
			home := homeFixture(t)
			if err := os.MkdirAll(filepath.Join(home, ".local", "state"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chown(filepath.Join(home, rel), os.Getuid()+1234, -1); err != nil {
				t.Skip("cannot change an owner here: run as root in a Linux container")
			}
			if state, err := OpenNodeState(); err == nil {
				state.Close()
				t.Fatalf("a directory of another user was accepted: %s", state.Path)
			}
		})
	}
}

func homeFixture(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	savedLookup, savedUID := lookupHome, effectiveUID
	lookupHome = func(int) (string, error) { return home, nil }
	effectiveUID = func() int { return 1000 }
	t.Cleanup(func() { lookupHome, effectiveUID = savedLookup, savedUID })
	return home
}

func TestNodeStateDirIsMadeUnderTheAccountsHomeAndIgnoresTheEnvironment(t *testing.T) {
	home := homeFixture(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	state, err := OpenNodeState()
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	dir := state.Path
	if want := filepath.Join(home, ".local", "state", "taskto", "node"); dir != want {
		t.Fatalf("%s, want %s", dir, want)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("%v %v", info, err)
	}
	again, err := OpenNodeState()
	if err != nil || again.Path != dir {
		t.Fatalf("a second call: %+v %v", again, err)
	}
	again.Close()
}

func TestNodeStateDirNeedsAnAccountsHome(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	savedLookup, savedUID := lookupHome, effectiveUID
	t.Cleanup(func() { lookupHome, effectiveUID = savedLookup, savedUID })
	effectiveUID = func() int { return 1000 }
	lookupHome = func(int) (string, error) { return "", os.ErrNotExist }
	if state, err := OpenNodeState(); err == nil {
		state.Close()
		t.Fatalf("a failed lookup fell back to %s", state.Path)
	}
	for _, home := range []string{"", "relative", "/a/../b", "/home/person/"} {
		lookupHome = func(int) (string, error) { return home, nil }
		if state, err := OpenNodeState(); err == nil {
			state.Close()
			t.Errorf("home %q gave %s", home, state.Path)
		}
	}
}

func TestNodeStateDirRefusesRoot(t *testing.T) {
	home := homeFixture(t)
	effectiveUID = func() int { return 0 }
	if state, err := OpenNodeState(); err == nil {
		state.Close()
		t.Fatalf("root was given %s", state.Path)
	}
	if _, err := os.Stat(filepath.Join(home, ".local")); err == nil {
		t.Fatal("root's refusal still made directories")
	}
}

func TestNodeStateDirRefusesLinksAndWideDirectories(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, home string){
		".local is a link": func(t *testing.T, home string) {
			if err := os.Mkdir(filepath.Join(home, "elsewhere"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("elsewhere", filepath.Join(home, ".local")); err != nil {
				t.Fatal(err)
			}
		},
		".local is group-writable": func(t *testing.T, home string) {
			if err := os.Mkdir(filepath.Join(home, ".local"), 0o770); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Join(home, ".local"), 0o770); err != nil {
				t.Fatal(err)
			}
		},
		"state is a link": func(t *testing.T, home string) {
			if err := os.MkdirAll(filepath.Join(home, ".local", "elsewhere"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("elsewhere", filepath.Join(home, ".local", "state")); err != nil {
				t.Fatal(err)
			}
		},
		"taskto is a link": func(t *testing.T, home string) {
			if err := os.MkdirAll(filepath.Join(home, ".local", "state", "elsewhere"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("elsewhere", filepath.Join(home, ".local", "state", "taskto")); err != nil {
				t.Fatal(err)
			}
		},
		"taskto is wide": func(t *testing.T, home string) {
			wide := filepath.Join(home, ".local", "state", "taskto")
			if err := os.MkdirAll(wide, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(wide, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"node is wide": func(t *testing.T, home string) {
			wide := filepath.Join(home, ".local", "state", "taskto", "node")
			if err := os.MkdirAll(wide, 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(wide, 0o750); err != nil {
				t.Fatal(err)
			}
		},
		"node is a file": func(t *testing.T, home string) {
			if err := os.MkdirAll(filepath.Join(home, ".local", "state", "taskto"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, ".local", "state", "taskto", "node"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := homeFixture(t)
			prepare(t, home)
			if state, err := OpenNodeState(); err == nil {
				state.Close()
				t.Fatalf("gave %s", state.Path)
			}
		})
	}
}

func TestTheSupervisorSideNeverTouchesThePersonsSettings(t *testing.T) {
	files, err := filepath.Glob("supervis*.go")
	if err != nil {
		t.Fatal(err)
	}
	more, _ := filepath.Glob("node_launch_linux.go")
	files = append(files, more...)
	if len(files) < 3 {
		t.Fatalf("found only %v", files)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"browser.json", "nodeSettingsFile", "OpenNodeState", "LoadNodeBrowserSettings", "NodeBrowserSettings"} {
			if strings.Contains(string(src), name) {
				t.Errorf("%s names %s", file, name)
			}
		}
	}
}

func TestTheOpenedStateStaysTheDirectoryItWasWhenAFolderAboveIsSwapped(t *testing.T) {
	home := homeFixture(t)
	state, err := OpenNodeState()
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	if err := os.WriteFile(filepath.Join(state.Path, nodeSettingsFile), []byte(`{"allow_lan":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	above := filepath.Join(home, ".local", "state", "taskto")
	if err := os.Rename(above, above+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(above, "node"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(above, "node", nodeSettingsFile), []byte(`{"allow_lan":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadNodeBrowserSettings(state.Root)
	if err != nil || !got.AllowLAN {
		t.Fatalf("the settings came from the swapped folder: %+v %v", got, err)
	}
}

func TestAStateFolderSwappedBetweenItsCheckAndItsOpenIsRefused(t *testing.T) {
	home := homeFixture(t)
	state := filepath.Join(home, ".local", "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	swapped := false
	was := betweenStateCheckAndOpen
	t.Cleanup(func() { betweenStateCheckAndOpen = was })
	betweenStateCheckAndOpen = func(_ *os.Root, name string) {
		if name != "taskto" || swapped {
			return
		}
		swapped = true
		if err := os.Rename(filepath.Join(state, name), filepath.Join(state, name+".moved")); err != nil {
			t.Error(err)
		}
		if err := os.Mkdir(filepath.Join(state, name), 0o700); err != nil {
			t.Error(err)
		}
	}
	if err := os.Mkdir(filepath.Join(state, "taskto"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := OpenNodeState(); err == nil {
		got.Close()
		t.Fatal("a folder replaced between its check and its open was used")
	}
	if !swapped {
		t.Fatal("the swap never ran")
	}
}

package nodes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCLISettings(t *testing.T, dir, content string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, nodeCLISettingsFile)
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestCLISettingsMissingMeansDefaults(t *testing.T) {
	got, err := LoadNodeCLISettings(stateRoot(t, t.TempDir()))
	if err != nil || got != (NodeCLISettings{}) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestCLISettingsAreRead(t *testing.T) {
	for content, want := range map[string]NodeCLISettings{
		`{}`:                         {},
		`{"workdir":"/home/p/work"}`: {WorkDir: "/home/p/work"},
		`{"allow_unprompted":true}`:  {AllowUnprompted: true},
		`{"allow_unprompted":false}`: {},
		`{"allow_unprompted":true,"workdir":"/w"}` + "\n": {WorkDir: "/w", AllowUnprompted: true},
	} {
		dir := t.TempDir()
		writeCLISettings(t, dir, content, 0o600)
		if got, err := LoadNodeCLISettings(stateRoot(t, dir)); err != nil || got != want {
			t.Errorf("%s: %+v %v", content, got, err)
		}
	}
}

func TestCLISettingsAreReadStrictly(t *testing.T) {
	big := `{"workdir":"/` + strings.Repeat("a", nodeCLISettingsMaxBytes) + `"}`
	for name, content := range map[string]string{
		"empty":              "",
		"not an object":      `[]`,
		"truncated":          `{"workdir":"/w"`,
		"trailing data":      `{"allow_unprompted":true} {}`,
		"unknown field":      `{"allow_unprompted":true,"server":"x"}`,
		"a case variant":     `{"WorkDir":"/w"}`,
		"duplicate workdir":  `{"workdir":"/a","workdir":"/b"}`,
		"duplicate switch":   `{"allow_unprompted":false,"allow_unprompted":true}`,
		"null workdir":       `{"workdir":null}`,
		"null switch":        `{"allow_unprompted":null}`,
		"string switch":      `{"allow_unprompted":"true"}`,
		"number workdir":     `{"workdir":5}`,
		"empty workdir":      `{"workdir":""}`,
		"relative workdir":   `{"workdir":"work"}`,
		"unclean workdir":    `{"workdir":"/home/../etc"}`,
		"the root":           `{"workdir":"/"}`,
		"a trailing slash":   `{"workdir":"/home/p/"}`,
		"nul in the workdir": `{"workdir":"/home/p\u0000x"}`,
		"invalid utf-8":      "{\"workdir\":\"/home/\xff\"}",
		"over the limit":     big,
	} {
		dir := t.TempDir()
		writeCLISettings(t, dir, content, 0o600)
		if got, err := LoadNodeCLISettings(stateRoot(t, dir)); err == nil {
			t.Errorf("%s was read as %+v", name, got)
		}
	}
}

func TestCLISettingsFileMustBeARegularPrivateFile(t *testing.T) {
	for _, mode := range []os.FileMode{0o640, 0o604, 0o644, 0o666} {
		dir := t.TempDir()
		writeCLISettings(t, dir, `{"allow_unprompted":true}`, mode)
		if _, err := LoadNodeCLISettings(stateRoot(t, dir)); err == nil {
			t.Errorf("mode %o was accepted", mode)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "real.json"), []byte(`{"allow_unprompted":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.json", filepath.Join(dir, nodeCLISettingsFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadNodeCLISettings(stateRoot(t, dir)); err == nil {
		t.Error("a link was accepted")
	}
}

func TestCLISettingsAreNotTheBrowsers(t *testing.T) {
	dir := t.TempDir()
	writeSettings(t, dir, `{"chrome":"/opt/chrome/chrome","allow_lan":true}`, 0o600)
	got, err := LoadNodeCLISettings(stateRoot(t, dir))
	if err != nil || got != (NodeCLISettings{}) {
		t.Errorf("the browser's file changed the CLI settings: %+v %v", got, err)
	}
	dir = t.TempDir()
	writeCLISettings(t, dir, `{"allow_unprompted":true}`, 0o600)
	if b, err := LoadNodeBrowserSettings(stateRoot(t, dir)); err != nil || b != (NodeBrowserSettings{}) {
		t.Errorf("the CLI's file changed the browser settings: %+v %v", b, err)
	}
}

func TestCLISettingsFileMustBeOwnedByTheNodesUser(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a file of root's is the node's own when it runs as root")
	}
	dir := t.TempDir()
	writeCLISettings(t, dir, `{"allow_unprompted":true}`, 0o600)
	if got, err := LoadNodeCLISettings(stateRoot(t, dir)); err != nil || !got.AllowUnprompted {
		t.Fatalf("the node's own file: %+v %v", got, err)
	}
	was := thisUserID
	t.Cleanup(func() { thisUserID = was })
	thisUserID = func() int { return os.Getuid() + 1 }
	if got, err := LoadNodeCLISettings(stateRoot(t, dir)); err == nil {
		t.Errorf("a file of another user was read as %+v", got)
	}
}

func TestTheCLISettingsAreReadFromTheDirectoryThatWasOpened(t *testing.T) {
	root := swappedSettingsRoot(t, nodeCLISettingsFile, `{"allow_unprompted":true}`, `{"allow_unprompted":false}`)
	got, err := LoadNodeCLISettings(root)
	if err != nil || !got.AllowUnprompted {
		t.Fatalf("the settings came from the directory at the path: %+v %v", got, err)
	}
}

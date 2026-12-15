package nodes

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestOldSettingsFilesAreMovedIntoNodeJSONAndRemoved(t *testing.T) {
	dir := t.TempDir()
	writeSettings(t, dir, `{"chrome":"/opt/chrome","allow_lan":true}`, 0o600)
	writeCLISettings(t, dir, `{"workdir":"/srv/work","allow_unprompted":true}`, 0o600)
	writeHomeFile(t, dir, `{"allow_lan":true,"allow_ports":[8080]}`, 0o600)
	got, err := LoadNodeSettings(stateRoot(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	want := NodeSettings{
		Browser: NodeBrowserSettings{Chrome: "/opt/chrome", AllowLAN: true},
		CLI:     NodeCLISettings{WorkDir: "/srv/work", AllowUnprompted: true},
		Home:    homeConnectionSettings{AllowLAN: true, AllowPorts: []int{8080}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != nodeConfigFile {
		t.Fatalf("%v %v", entries, err)
	}
	info, err := os.Stat(filepath.Join(dir, nodeConfigFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}
	again, err := LoadNodeSettings(stateRoot(t, dir))
	if err != nil || !reflect.DeepEqual(again, want) {
		t.Fatalf("%+v %v", again, err)
	}
}

func TestADamagedOldFileIsRefusedAndNothingIsMoved(t *testing.T) {
	dir := t.TempDir()
	writeSettings(t, dir, `{"allow_lan":true}`, 0o600)
	writeCLISettings(t, dir, `{"workdir":"relative"}`, 0o600)
	if _, err := LoadNodeSettings(stateRoot(t, dir)); err == nil {
		t.Fatal("accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, nodeConfigFile)); err == nil {
		t.Fatal("node.json written")
	}
	if _, err := os.Stat(filepath.Join(dir, nodeSettingsFile)); err != nil {
		t.Fatal("an old file was removed")
	}
}

func TestAnOldFileBesideNodeJSONIsRefusedNeverASecondSource(t *testing.T) {
	dir := t.TempDir()
	if err := ChangeNodeSetting(stateRoot(t, dir), "browser.allow_lan", "true", false); err != nil {
		t.Fatal(err)
	}
	writeSettings(t, dir, `{"allow_lan":false}`, 0o600)
	if _, err := LoadNodeSettings(stateRoot(t, dir)); err == nil || !strings.Contains(err.Error(), "still there") {
		t.Fatalf("%v", err)
	}
}

func TestNodeJSONMustBeAStrictPrivateFileOfThisUser(t *testing.T) {
	for name, content := range map[string]string{
		"unknown section":   `{"proxy":{}}`,
		"unknown key":       `{"cli":{"x":1}}`,
		"duplicate section": `{"cli":{},"cli":{}}`,
		"relative workdir":  `{"cli":{"workdir":"w"}}`,
		"string bool":       `{"browser":{"allow_lan":"true"}}`,
		"bad port":          `{"home":{"allow_ports":[0]}}`,
		"trailing":          `{}x`,
		"array":             `[]`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, nodeConfigFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := LoadNodeSettings(stateRoot(t, dir)); err == nil {
			t.Errorf("%s read as %+v", name, got)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, nodeConfigFile)
	if err := os.WriteFile(path, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadNodeSettings(stateRoot(t, dir)); err == nil {
		t.Error("mode 0644 accepted")
	}
	link := t.TempDir()
	if err := os.WriteFile(filepath.Join(link, "real"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(link, nodeConfigFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadNodeSettings(stateRoot(t, link)); err == nil {
		t.Error("a link accepted")
	}
}

func TestChangeNodeSettingTakesOnlyKnownKeysAndStrictValues(t *testing.T) {
	dir := t.TempDir()
	root := stateRoot(t, dir)
	for _, bad := range [][2]string{
		{"nope", "x"},
		{"browser.chrome", "relative"},
		{"browser.chrome", ""},
		{"browser.allow_lan", "yes"},
		{"cli.workdir", "/"},
		{"cli.allow_unprompted", "1"},
		{"home.allow_ports", "80,,81"},
		{"home.allow_ports", "8080,8080"},
		{"home.allow_ports", "99999"},
		{"home.allow_ports", "+8080"},
	} {
		if err := ChangeNodeSetting(root, bad[0], bad[1], false); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, nodeConfigFile)); err == nil {
		t.Fatal("a refused change wrote node.json")
	}
	for _, good := range [][2]string{
		{"browser.chrome", "/opt/chrome"},
		{"browser.allow_lan", "true"},
		{"cli.workdir", "/srv/work"},
		{"cli.allow_unprompted", "true"},
		{"home.allow_lan", "true"},
		{"home.allow_ports", "8080,8443"},
	} {
		if err := ChangeNodeSetting(root, good[0], good[1], false); err != nil {
			t.Fatalf("%v: %v", good, err)
		}
	}
	got, err := LoadNodeSettings(root)
	if err != nil || got.Browser.Chrome != "/opt/chrome" || !got.CLI.AllowUnprompted || !reflect.DeepEqual(got.Home.AllowPorts, []int{8080, 8443}) {
		t.Fatalf("%+v %v", got, err)
	}
	if err := ChangeNodeSetting(root, "browser.chrome", "", true); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadNodeSettings(root); got.Browser.Chrome != "" || !got.Browser.AllowLAN {
		t.Fatalf("%+v", got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("a temporary file is left: %v", entries)
	}
}

func TestShowListsEveryKeyInAClosedOrderWithNotSetForEmptyOnes(t *testing.T) {
	var keys []string
	for _, line := range (NodeSettings{}).Lines() {
		keys = append(keys, line.Key)
		if line.Key == "browser.chrome" && line.Value != "not set" {
			t.Errorf("%q", line.Value)
		}
	}
	want := []string{"browser.chrome", "browser.allow_lan", "cli.workdir", "cli.allow_unprompted", "home.allow_lan", "home.allow_ports"}
	if !reflect.DeepEqual(keys, want) || !reflect.DeepEqual(NodeSettingKeys(), want) {
		t.Fatalf("%v", keys)
	}
}

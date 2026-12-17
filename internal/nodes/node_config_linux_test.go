package nodes

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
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
	if names := stateFiles(t, dir); !reflect.DeepEqual(names, []string{nodeConfigFile}) {
		t.Fatalf("%v", names)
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
	if names := stateFiles(t, dir); !reflect.DeepEqual(names, []string{nodeConfigFile}) {
		t.Fatalf("a temporary file is left: %v", names)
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
	want := []string{"browser.chrome", "browser.allow_lan", "cli.workdir", "cli.allow_unprompted", "cli.tunnel_grace", "cli.keep_awake", "files.max_upload", "files.max_staging", "home.allow_lan", "home.allow_ports", "updates"}
	if !reflect.DeepEqual(keys, want) || !reflect.DeepEqual(NodeSettingKeys(), want) {
		t.Fatalf("%v", keys)
	}
}

func stateFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if e.Name() != nodeConfigLockFile {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestTheHomeSectionIsStrictLikeTheOthers(t *testing.T) {
	for name, content := range map[string]string{
		"duplicate key": `{"home":{"allow_lan":true,"allow_lan":false}}`,
		"case variant":  `{"home":{"ALLOW_LAN":true}}`,
		"null lan":      `{"home":{"allow_lan":null}}`,
		"null ports":    `{"home":{"allow_ports":null}}`,
		"string lan":    `{"home":{"allow_lan":"true"}}`,
		"float port":    `{"home":{"allow_ports":[80.5]}}`,
		"unknown":       `{"home":{"x":1}}`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, nodeConfigFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := LoadNodeSettings(stateRoot(t, dir)); err == nil {
			t.Errorf("%s read as %+v", name, got)
		}
	}
}

func TestASettingThatWouldMakeTheFileTooLargeIsRefusedAndKeepsTheFile(t *testing.T) {
	dir := t.TempDir()
	root := stateRoot(t, dir)
	if err := ChangeNodeSetting(root, "browser.allow_lan", "true", false); err != nil {
		t.Fatal(err)
	}
	long := "/" + strings.Repeat("a", 17000)
	if err := ChangeNodeSetting(root, "cli.workdir", long, false); err == nil {
		t.Fatal("a 17000-byte path accepted")
	}
	if err := SaveNodeSettings(root, NodeSettings{Home: homeConnectionSettings{AllowPorts: manyPorts(4000)}}); err == nil {
		t.Fatal("an oversized document was saved")
	}
	got, err := LoadNodeSettings(root)
	if err != nil || !got.Browser.AllowLAN {
		t.Fatalf("%+v %v", got, err)
	}
}

func manyPorts(n int) []int {
	ports := make([]int, n)
	for i := range ports {
		ports[i] = 1000 + i
	}
	return ports
}

func TestConcurrentSettingChangesLoseNoUpdate(t *testing.T) {
	dir := t.TempDir()
	keys := []string{"browser.allow_lan", "cli.allow_unprompted", "home.allow_lan"}
	var wg sync.WaitGroup
	errs := make(chan error, 60)
	for range 20 {
		for _, key := range keys {
			wg.Add(1)
			go func() {
				defer wg.Done()
				root, err := os.OpenRoot(dir)
				if err != nil {
					errs <- err
					return
				}
				defer func() { _ = root.Close() }()
				errs <- ChangeNodeSetting(root, key, "true", false)
			}()
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := LoadNodeSettings(stateRoot(t, dir))
	if err != nil || !got.Browser.AllowLAN || !got.CLI.AllowUnprompted || !got.Home.AllowLAN {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestFirstReadsRacingTheMigrationAllSeeTheMigratedSettings(t *testing.T) {
	dir := t.TempDir()
	writeSettings(t, dir, `{"allow_lan":true}`, 0o600)
	var wg sync.WaitGroup
	results := make(chan NodeSettings, 16)
	errs := make(chan error, 16)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			root, err := os.OpenRoot(dir)
			if err != nil {
				errs <- err
				return
			}
			defer func() { _ = root.Close() }()
			got, err := LoadNodeSettings(root)
			errs <- err
			results <- got
		}()
	}
	wg.Wait()
	close(errs)
	close(results)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	for got := range results {
		if !got.Browser.AllowLAN {
			t.Fatalf("a first read saw defaults: %+v", got)
		}
	}
}

func TestAFailedUnlockedFirstReadIsRetriedUnderTheLock(t *testing.T) {
	dir := t.TempDir()
	if err := ChangeNodeSetting(stateRoot(t, dir), "browser.allow_lan", "true", false); err != nil {
		t.Fatal(err)
	}
	was := readNodeConfigUnlocked
	t.Cleanup(func() { readNodeConfigUnlocked = was })
	calls := 0
	readNodeConfigUnlocked = func(*os.Root) (NodeSettings, bool, error) {
		calls++
		return NodeSettings{}, false, errors.New("node.json must be a regular file of this user, with mode 0600")
	}
	got, err := LoadNodeSettings(stateRoot(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !got.Browser.AllowLAN {
		t.Fatalf("%d unlocked reads, %+v", calls, got)
	}
}

func TestTheFilesSettingsTakeOnlyWholeByteCountsInRangeAndShowTheirDefaults(t *testing.T) {
	dir := t.TempDir()
	root := stateRoot(t, dir)
	for _, bad := range [][2]string{
		{"files.max_upload", "1048575"},
		{"files.max_upload", "0"},
		{"files.max_upload", "-5"},
		{"files.max_upload", "4GiB"},
		{"files.max_upload", "1e9"},
		{"files.max_upload", "01048576"},
		{"files.max_staging", "1125899906842625"},
		{"files.max_staging", ""},
	} {
		if err := ChangeNodeSetting(root, bad[0], bad[1], false); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if err := ChangeNodeSetting(root, "files.max_upload", "2147483648", false); err != nil {
		t.Fatal(err)
	}
	if err := ChangeNodeSetting(root, "files.max_staging", "4294967296", false); err != nil {
		t.Fatal(err)
	}
	got, err := LoadNodeFilesSettings(root)
	if err != nil || got != (NodeFilesSettings{MaxUpload: 2 << 30, MaxStaging: 4 << 30}) {
		t.Fatalf("%+v %v", got, err)
	}
	if err := ChangeNodeSetting(root, "files.max_upload", "", true); err != nil {
		t.Fatal(err)
	}
	settings, _ := LoadNodeSettings(root)
	for _, line := range settings.Lines() {
		if line.Key == "files.max_upload" && !strings.HasSuffix(line.Value, "(the default)") {
			t.Errorf("max_upload shows %q", line.Value)
		}
	}
	for _, shape := range []string{`{"files":{"max_upload":1.5e6}}`, `{"files":{"max_upload":"big"}}`, `{"files":{"other":2097152}}`, `{"files":{"max_upload":1000}}`, `{"files":[]}`} {
		if _, err := parseNodeConfig([]byte(shape)); err == nil {
			t.Errorf("%s accepted", shape)
		}
	}
}

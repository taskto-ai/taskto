package nodes

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWindowsUserSettingsSetShowAndUnsetUpdatesInAPrivateFile(t *testing.T) {
	state := windowsUserState(t)
	settings, err := LoadNodeSettings(state)
	if err != nil || settings.Updates != "" {
		t.Fatalf("a fresh state: %+v %v", settings, err)
	}
	for _, value := range []string{UpdateNotify, UpdateOff, UpdateAuto} {
		if err := ChangeNodeSetting(state, "updates", value, false); err != nil {
			t.Fatal(err)
		}
		if settings, err = LoadNodeSettings(state); err != nil || settings.Updates != value {
			t.Fatalf("after setting %s: %+v %v", value, settings, err)
		}
	}
	if err := state.policy().VerifyPath(filepath.Join(state.Path, nodeConfigFile)); err != nil {
		t.Fatalf("node.json is not a private file of the person: %v", err)
	}
	if err := ChangeNodeSetting(state, "updates", "", true); err != nil {
		t.Fatal(err)
	}
	if settings, err = LoadNodeSettings(state); err != nil || settings.Updates != "" {
		t.Fatalf("after unset: %+v %v", settings, err)
	}
	lines := settings.Lines()
	if last := lines[len(lines)-1]; last.Key != "updates" || last.Value != UpdateAuto+" (the default)" {
		t.Fatalf("the lines are %+v", lines)
	}
}

func TestWindowsUserSettingsAreReadWhenTheNodeStarts(t *testing.T) {
	state := windowsUserState(t)
	fresh := NewNodeOptions(state)
	if fresh.Chrome != "" || fresh.AllowLAN || fresh.TunnelGrace != 0 || !fresh.Awake.Enabled() {
		t.Fatalf("a fresh state: %+v", fresh)
	}
	want := map[string]string{"browser.chrome": `C:\Chrome\chrome.exe`, "browser.allow_lan": "true", "cli.tunnel_grace": "7", "cli.keep_awake": "off", "updates": UpdateNotify}
	for key, value := range want {
		if err := ChangeNodeSetting(state, key, value, false); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
	settings, err := LoadNodeSettings(state)
	if err != nil {
		t.Fatal(err)
	}
	shown := settings.Report().Settings
	if len(shown) != len(want) {
		t.Fatalf("shown: %+v", shown)
	}
	for _, setting := range shown {
		if want[setting.Key] != setting.Value {
			t.Errorf("%s is shown as %q", setting.Key, setting.Value)
		}
	}
	set := NewNodeOptions(state)
	if set.Chrome != want["browser.chrome"] || !set.AllowLAN || set.TunnelGrace != 7*time.Minute || set.Awake.Enabled() {
		t.Fatalf("the node starts with %+v", set)
	}
}

func TestWindowsUserSettingsRefuseWhatTheWindowsNodeDoesNotReadAndWhatIsNotValid(t *testing.T) {
	state := windowsUserState(t)
	for key, value := range map[string]string{
		"cli.workdir": "C:\\work", "cli.allow_unprompted": "true", "files.max_upload": "1048576", "files.max_staging": "1048576",
		"home.allow_lan": "true", "home.allow_ports": "8080", "nothing": "1", "updates": "sometimes",
		"browser.chrome": "chrome.exe", "browser.allow_lan": "yes", "cli.tunnel_grace": "31", "cli.keep_awake": "true",
	} {
		if err := ChangeNodeSetting(state, key, value, false); err == nil {
			t.Errorf("%s = %s was accepted", key, value)
		}
	}
	if err := ChangeNodeSetting(state, "cli.workdir", "", true); err == nil {
		t.Error("an unset of a setting this node does not read was accepted")
	}
	if got := strings.Join(NodeSettingKeys(), " "); got != "browser.chrome browser.allow_lan cli.tunnel_grace cli.keep_awake updates" {
		t.Errorf("the keys are %v", got)
	}
	if _, err := LoadNodeSettings(state); err != nil {
		t.Fatal(err)
	}
	if openable(state.policy(), state.Path, nodeConfigFile) == nil {
		t.Error("a refused change wrote node.json")
	}
}

func TestWindowsUserSettingsRefuseAFileThatIsNotPrivateOrNotValid(t *testing.T) {
	state := windowsUserState(t)
	policy := state.policy()
	for name, body := range map[string]string{
		"garbage":       "garbage",
		"an unknown":    `{"other":1}`,
		"a bad updates": `{"updates":"never"}`,
		"two objects":   `{"updates":"off"}{}`,
		"too large":     `{"updates":"off"}` + strings.Repeat(" ", nodeConfigMaxBytes),
	} {
		if err := policy.Replace(state.Path, nodeConfigFile, []byte(body)); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadNodeSettings(state); err == nil {
			t.Errorf("%s was accepted", name)
		}
		if err := ChangeNodeSetting(state, "updates", UpdateOff, false); err == nil {
			t.Errorf("%s was overwritten", name)
		}
	}
	if err := policy.Replace(state.Path, nodeConfigFile, []byte(`{"updates":"off"}`)); err != nil {
		t.Fatal(err)
	}
	widenToEveryone(t, filepath.Join(state.Path, nodeConfigFile))
	if _, err := LoadNodeSettings(state); err == nil {
		t.Error("a settings file anyone could write was read")
	}
}

func TestWindowsUserSettingsKeepWhatTheUnixNodeWritesAndOnlyChangeUpdates(t *testing.T) {
	state := windowsUserState(t)
	body := `{"browser":{"chrome":"C:\\chrome.exe"},"updates":"off"}`
	if err := state.policy().Replace(state.Path, nodeConfigFile, []byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := ChangeNodeSetting(state, "updates", UpdateNotify, false); err != nil {
		t.Fatal(err)
	}
	settings, err := LoadNodeSettings(state)
	if err != nil || settings.Updates != UpdateNotify || settings.Browser.Chrome != `C:\chrome.exe` {
		t.Fatalf("the settings are %+v %v", settings, err)
	}
}

func TestWindowsUserSettingsChangedAtOnceKeepEveryChange(t *testing.T) {
	state := windowsUserState(t)
	values := []string{UpdateAuto, UpdateNotify, UpdateOff}
	var wg sync.WaitGroup
	errs := make(chan error, len(values))
	for _, value := range values {
		wg.Go(func() { errs <- ChangeNodeSetting(state, "updates", value, false) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	settings, err := LoadNodeSettings(state)
	if err != nil || !validUpdates(settings.Updates) {
		t.Fatalf("the settings are %+v %v", settings, err)
	}
}

func TestWindowsUserSettingsWaitForAnotherChangeAndGiveUp(t *testing.T) {
	state := windowsUserState(t)
	unlock, err := lockNodeConfig(state)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := lockNodeConfig(state); !errors.Is(err, errNodeConfigBusy) {
		t.Fatalf("a second lock: %v", err)
	}
}

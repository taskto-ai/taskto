package browser

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/winsec"
)

func TestWindowsDesktopRequiresAnActiveInteractiveStation(t *testing.T) {
	for _, tc := range []struct {
		id, state        uint32
		station, desktop string
		want             bool
	}{
		{0, windows.WTSActive, "WinSta0", "Default", false},
		{^uint32(0), windows.WTSActive, "WinSta0", "Default", false},
		{3, windows.WTSDisconnected, "WinSta0", "Default", false},
		{3, windows.WTSConnected, "WinSta0", "Default", false},
		{3, windows.WTSActive, "Service", "Default", false},
		{3, windows.WTSActive, "WinSta0", "Winlogon", false},
		{3, windows.WTSActive, "WinSta0", "default", true},
	} {
		if interactiveDesktop(tc.id, tc.state, tc.station, tc.desktop) != tc.want {
			t.Fatal(tc)
		}
	}
	t.Log("runner desktop available", windowsDisplay())
}

func profileState(t *testing.T) (winsec.Private, string) {
	t.Helper()
	sid, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var buf [32768]uint16
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(root.Fd()), &buf[0], uint32(len(buf)), 0)
	if err != nil || n >= uint32(len(buf)) {
		t.Fatal(err)
	}
	state := strings.TrimPrefix(windows.UTF16ToString(buf[:n]), `\\?\`) + `\Chrome test`
	private := winsec.Private{Owner: sid}
	if err := private.EnsureDir(state); err != nil {
		t.Fatal(err)
	}
	return private, state
}

func TestWindowsDesktopProfile(t *testing.T) {
	private, state := profileState(t)
	pin := cliowner.Account{User: 7, Identity: nodePinIdentity}
	open := func(kind Kind, pin cliowner.Account, want error) *windowsProfile {
		t.Helper()
		p := &windowsProfile{private: private}
		err := p.prepare(state, kind, pin)
		if err != nil || want != nil {
			_ = p.close()
		}
		if !errors.Is(err, want) {
			t.Fatalf("%s prepare: %v, want %v", kind, err, want)
		}
		return p
	}
	open(Personal, cliowner.Account{}, ErrUnavailable)
	p := open(Personal, pin, nil)
	dir := filepath.Join(state, "browser", "profile")
	def := filepath.Join(dir, "Default")
	if p.paths.Profile() != dir || private.CheckDir(def) != nil || private.CheckDir(p.downloads) != nil {
		t.Fatal("profile is not dedicated and private")
	}
	args, _ := DesktopCommand(p.paths, Personal, "chrome.exe", "", nil, nil)
	if !slices.Contains(args, "--user-data-dir="+dir) || slices.Contains(args, "--headless") || slices.Contains(args, "--no-sandbox") {
		t.Fatal(args)
	}
	open(Personal, pin, ErrBrowserInUse)
	if err := os.Rename(dir, dir+"-moved"); err == nil {
		t.Fatal("profile was not pinned")
	}
	tmp := open(Testing, pin, nil)
	if tmp.paths.Testing() == dir || tmp.downloads == p.downloads {
		t.Fatal("profiles overlap")
	}
	if err := tmp.close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tmp.paths.Root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("testing directory remains", err)
	}
	if err := p.close(); err != nil {
		t.Fatal(err)
	}
	if err := private.Replace(def, "Preferences", []byte(`{"unchanged":123456789123456789,"profile":{"password_manager_enabled":true},"autofill":{"profile_enabled":true}}`)); err != nil {
		t.Fatal(err)
	}
	if err := private.WriteNew(def, "sentinel", []byte("retained")); err != nil {
		t.Fatal(err)
	}
	other := pin
	other.User++
	open(Personal, other, ErrProfileInUse)
	other = pin
	other.Identity = strings.Repeat("b", 32)
	open(Personal, other, ErrProfileInUse)
	again := open(Personal, pin, nil)
	data, err := os.ReadFile(filepath.Join(def, "Preferences"))
	var prefs map[string]any
	if err != nil || !decodePreferences(data, &prefs) || prefs["unchanged"] != json.Number("123456789123456789") || prefs["credentials_enable_service"] != false ||
		prefs["profile"].(map[string]any)["password_manager_enabled"] != false ||
		prefs["autofill"].(map[string]any)["profile_enabled"] != false ||
		prefs["autofill"].(map[string]any)["credit_card_enabled"] != false ||
		prefs["download"].(map[string]any)["default_directory"] != p.downloads {
		t.Fatal("unsafe preferences", err)
	}
	if data, err := os.ReadFile(filepath.Join(def, "sentinel")); err != nil || string(data) != "retained" {
		t.Fatal("profile was discarded")
	}
	if err := again.close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(def, "Preferences"), filepath.Join(state, "alias")); err != nil {
		t.Fatal(err)
	}
	open(Personal, pin, winsec.ErrObject)
	if err := os.Remove(filepath.Join(dir, "taskto-account")); err != nil {
		t.Fatal(err)
	}
	open(Personal, pin, ErrProfileInUse)
}

func TestWindowsDesktopRejectsRedirectedProfile(t *testing.T) {
	private, state := profileState(t)
	base := filepath.Join(state, "browser")
	other := filepath.Join(state, "unrelated")
	for _, dir := range []string{base, other} {
		if err := private.EnsureDir(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(other, filepath.Join(base, "profile")); err != nil {
		t.Fatal(err)
	}
	p := &windowsProfile{private: private}
	defer p.close()
	if err := p.prepare(state, Personal, cliowner.Account{User: 7, Identity: nodePinIdentity}); err == nil {
		t.Fatal("accepted redirected profile")
	}
	if entries, err := os.ReadDir(other); err != nil || len(entries) != 0 {
		t.Fatal("changed another profile")
	}
}

func TestWindowsDesktopRefusesManagedProfileAndProxyOverrides(t *testing.T) {
	for _, tc := range []struct{ program, product string }{
		{"chrome.exe", `Google\Chrome`},
		{"chrome.exe", "Chromium"},
		{"MSEdge.exe", `Microsoft\Edge`},
	} {
		for _, hive := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
			for _, key := range []string{"UserDataDir", "USERDATADIR", "ProxyMode", "ProxySettings", "ProxyServer", "ProxyPacUrl", "ProxyBypassList", "unreadable", "unrelated"} {
				check := func(root registry.Key, path string) ([]string, error) {
					if root != hive || path != `Software\Policies\`+tc.product {
						return nil, nil
					}
					if key == "unreadable" {
						return nil, os.ErrPermission
					}
					return []string{key}, nil
				}
				if chromePolicySafe(tc.program, check) != (key == "unrelated") {
					t.Fatal(tc, hive, key)
				}
			}
		}
	}
}

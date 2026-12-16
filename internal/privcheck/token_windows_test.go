package privcheck

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestWindowsGroupPolicy(t *testing.T) {
	for _, s := range []string{"S-1-5-32-544", "S-1-5-32-551", "S-1-5-32-549", "S-1-5-32-548", "S-1-5-32-550", "S-1-5-32-556", "S-1-5-32-578", "S-1-5-32-580", "S-1-5-21-1-2-3-512", "S-1-5-21-1-2-3-519", "S-1-5-21-1-2-3-518"} {
		sid, err := windows.StringToSid(s)
		if err != nil {
			t.Fatal(err)
		}
		groups := []windows.SIDAndAttributes{{Sid: sid, Attributes: windows.SE_GROUP_ENABLED}}
		if limitedGroups(groups) {
			t.Fatal("enabled", s)
		}
		groups[0].Attributes = 0
		if limitedGroups(groups) {
			t.Fatal("disabled but not deny only", s)
		}
		groups[0].Attributes = windows.SE_GROUP_USE_FOR_DENY_ONLY | windows.SE_GROUP_ENABLED
		if limitedGroups(groups) {
			t.Fatal("deny only and enabled", s)
		}
		groups[0].Attributes = windows.SE_GROUP_USE_FOR_DENY_ONLY
		if !limitedGroups(groups) {
			t.Fatal("deny only", s)
		}
	}
	for _, s := range []string{"S-1-1-0", "S-1-5-11", "S-1-5-32-545", "S-1-5-4", "S-1-2-0", "S-1-5-21-1-2-3-513"} {
		if privilegedGroup(s) {
			t.Fatal(s)
		}
	}
}

func TestWindowsElevationAndPrivileges(t *testing.T) {
	for _, tt := range []struct {
		flag, kind uint32
		want       bool
	}{{0, 1, true}, {0, 3, true}, {0, 2, false}, {1, 3, false}, {0, 0, false}, {0, 4, false}} {
		if ordinaryElevation(tt.flag, tt.kind) != tt.want {
			t.Fatal(tt)
		}
	}
	ordinary := []string{"SeChangeNotifyPrivilege", "SeShutdownPrivilege", "SeUndockPrivilege", "SeIncreaseWorkingSetPrivilege", "SeTimeZonePrivilege"}
	other := []string{"SeTcbPrivilege", "SeDebugPrivilege", "SeLoadDriverPrivilege", "SeImpersonatePrivilege",
		"SeBackupPrivilege", "SeRestorePrivilege", "SeTakeOwnershipPrivilege", "SeCreateTokenPrivilege", "SeAssignPrimaryTokenPrivilege",
		"SeRelabelPrivilege", "SeManageVolumePrivilege", "SeSecurityPrivilege", "SeTrustedCredManAccessPrivilege", "SeEnableDelegationPrivilege"}
	if limitedPrivileges([]windows.LUIDAndAttributes{{}}) {
		t.Fatal("unknown privilege accepted")
	}
	for _, name := range slices.Concat(ordinary, other) {
		var id windows.LUID
		if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr(name), &id); err != nil {
			t.Fatal(err)
		}
		for _, attr := range []uint32{0, windows.SE_PRIVILEGE_ENABLED} {
			if limitedPrivileges([]windows.LUIDAndAttributes{{Luid: id, Attributes: attr}}) != slices.Contains(ordinary, name) {
				t.Fatal(name, attr)
			}
		}
	}
	if Ordinary(0) == nil || Administrator(0) || CheckNode(0) == nil {
		t.Fatal("allowed invalid token")
	}
}

func TestWindowsUAC(t *testing.T) {
	for _, tt := range []struct {
		enabled, prompt uint64
		bad             string
		want            error
	}{
		{1, 1, "", nil}, {1, 5, "", nil}, {0, 5, "", ErrDisabledUAC}, {1, 0, "", ErrSilentElevation},
		{2, 5, "", ErrPolicy}, {1, 6, "", ErrPolicy}, {1, 5, "EnableLUA", ErrPolicy}, {1, 5, "ConsentPromptBehaviorAdmin", ErrPolicy},
	} {
		for _, kind := range []uint32{registry.QWORD, registry.NONE} {
			err := uacPolicy(func(key string) (uint64, uint32, error) {
				if key == tt.bad {
					if kind == registry.NONE {
						return 0, kind, registry.ErrNotExist
					}
					return 1, kind, nil
				}
				switch key {
				case "EnableLUA":
					return tt.enabled, registry.DWORD, nil
				case "ConsentPromptBehaviorAdmin":
					return tt.prompt, registry.DWORD, nil
				}
				t.Fatal(key)
				return 0, 0, nil
			})
			if !errors.Is(err, tt.want) {
				t.Fatal(tt, err)
			}
		}
	}
}

func TestWindowsRunnerToken(t *testing.T) {
	current := windows.GetCurrentProcessToken()
	if os.Getenv("TASKTO_TEST_FILTERED") == "1" {
		if Administrator(current) {
			t.Fatal("filtered child is administrator")
		}
		if err := Ordinary(current); err != nil {
			t.Fatal(err)
		}
		return
	}
	if !Administrator(current) {
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatal("expected an elevated hosted runner")
		}
		if err := Ordinary(current); err != nil {
			t.Fatal(err)
		}
		return
	}
	if Ordinary(current) == nil || CheckNode(current) == nil {
		t.Fatal("accepted elevated token")
	}
	var parent, filtered windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &parent); err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	const luaToken = 4
	ok, _, err := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken").Call(uintptr(parent), luaToken, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&filtered)))
	if ok == 0 {
		t.Fatal(err)
	}
	defer filtered.Close()
	medium, err := windows.StringToSid("S-1-16-8192")
	if err != nil {
		t.Fatal(err)
	}
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: medium, Attributes: windows.SE_GROUP_INTEGRITY}}
	if err := windows.SetTokenInformation(filtered, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), label.Size()); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestWindowsRunnerToken$")
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(filtered)}
	cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), "TASKTO_TEST_FILTERED=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
}

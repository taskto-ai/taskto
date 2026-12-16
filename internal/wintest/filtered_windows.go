package wintest

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func Filtered(t *testing.T) windows.Token {
	t.Helper()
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
	t.Cleanup(func() { _ = filtered.Close() })
	medium, err := windows.StringToSid("S-1-16-8192")
	if err != nil {
		t.Fatal(err)
	}
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: medium, Attributes: windows.SE_GROUP_INTEGRITY}}
	if err := windows.SetTokenInformation(filtered, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), label.Size()); err != nil {
		t.Fatal(err)
	}
	return filtered
}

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
	user, err := filtered.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:(A;;GA;;;" + user.User.Sid.String() + ")(A;;GA;;;SY)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	defaultDacl := struct{ DefaultDacl *windows.ACL }{dacl}
	if err := windows.SetTokenInformation(filtered, windows.TokenDefaultDacl, (*byte)(unsafe.Pointer(&defaultDacl)), uint32(unsafe.Sizeof(defaultDacl))); err != nil {
		t.Fatal(err)
	}
	return filtered
}

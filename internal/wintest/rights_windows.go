package wintest

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func SetRights(t *testing.T, sid *windows.SID, add bool, rights ...string) {
	t.Helper()
	advapi := windows.NewLazySystemDLL("advapi32.dll")
	var attrs windows.OBJECT_ATTRIBUTES
	var policy windows.Handle
	const lookupNames, createAccount = 0x800, 0x10
	if status, _, _ := advapi.NewProc("LsaOpenPolicy").Call(0, uintptr(unsafe.Pointer(&attrs)), lookupNames|createAccount, uintptr(unsafe.Pointer(&policy))); status != 0 {
		t.Fatalf("opening the policy: %#x", status)
	}
	defer func() { _, _, _ = advapi.NewProc("LsaClose").Call(uintptr(policy)) }()
	names := make([]windows.NTUnicodeString, len(rights))
	for i, name := range rights {
		s, err := windows.NewNTUnicodeString(name)
		if err != nil {
			t.Fatal(err)
		}
		names[i] = *s
	}
	var status uintptr
	if add {
		status, _, _ = advapi.NewProc("LsaAddAccountRights").Call(uintptr(policy), uintptr(unsafe.Pointer(sid)), uintptr(unsafe.Pointer(&names[0])), uintptr(len(names)))
	} else {
		status, _, _ = advapi.NewProc("LsaRemoveAccountRights").Call(uintptr(policy), uintptr(unsafe.Pointer(sid)), 0, uintptr(unsafe.Pointer(&names[0])), uintptr(len(names)))
	}
	if status != 0 {
		t.Fatalf("changing rights: %#x", status)
	}
}

const BatchLogon = "SeBatchLogonRight"

var DenyLogon = []string{"SeDenyInteractiveLogonRight", "SeDenyRemoteInteractiveLogonRight", "SeDenyNetworkLogonRight"}

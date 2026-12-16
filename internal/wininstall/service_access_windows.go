package wininstall

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// A just-created, disabled service still has the SCM default descriptor.
// Reject a foreign owner or non-administrative management rights even here.
func initialServiceAccess(sd *windows.SECURITY_DESCRIPTOR) bool {
	if sd == nil || !sd.IsValid() {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || !serviceOwner(owner) {
		return false
	}
	list, _, err := sd.DACL()
	if err != nil || list == nil || list.AceCount == 0 {
		return false
	}
	const query = serviceRead | windows.SERVICE_ENUMERATE_DEPENDENTS | windows.SERVICE_INTERROGATE | windows.SERVICE_USER_DEFINED_CONTROL
	for n := uint32(0); n < uint32(list.AceCount); n++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(list, n, &ace) != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != 0 {
			return false
		}
		const offset = int(unsafe.Offsetof(ace.SidStart))
		if int(ace.Header.AceSize) < offset+8 {
			return false
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.IsValid() || offset+sid.Len() > int(ace.Header.AceSize) || (!serviceOwner(sid) && ace.Mask&^query != 0) {
			return false
		}
	}
	return true
}

func serviceOwner(sid *windows.SID) bool {
	return sid != nil && (sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid))
}

package winproc

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const disableMaxPrivilege = 0x1

var procCreateRestrictedToken = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")

func RestrictedToken() (windows.Token, error) { return restricted(disableMaxPrivilege) }

func LimitedToken() (windows.Token, error) {
	token, err := restricted(disableMaxPrivilege)
	if err != nil {
		return 0, err
	}
	if err := lowerToMedium(token); err != nil {
		_ = token.Close()
		return 0, err
	}
	return token, nil
}

func restricted(flags uint32) (windows.Token, error) {
	var own windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(),
		windows.TOKEN_DUPLICATE|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_QUERY, &own); err != nil {
		return 0, err
	}
	defer own.Close()
	var disable []windows.SIDAndAttributes
	if admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid); err == nil {
		if member, err := hasGroup(own, admin); err == nil && member {
			disable = append(disable, windows.SIDAndAttributes{Sid: admin})
		}
	}
	var sids *windows.SIDAndAttributes
	if len(disable) > 0 {
		sids = &disable[0]
	}
	var out windows.Token
	r, _, err := procCreateRestrictedToken.Call(uintptr(own), uintptr(flags), uintptr(len(disable)),
		uintptr(unsafe.Pointer(sids)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&out)))
	if r == 0 {
		return 0, err
	}
	return out, nil
}

func lowerToMedium(token windows.Token) error {
	sid, err := windows.StringToSid("S-1-16-8192")
	if err != nil {
		return err
	}
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: sid, Attributes: windows.SE_GROUP_INTEGRITY}}
	return windows.SetTokenInformation(token, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), label.Size())
}

func hasGroup(token windows.Token, sid *windows.SID) (bool, error) {
	groups, err := token.GetTokenGroups()
	if err != nil {
		return false, err
	}
	for _, g := range groups.AllGroups() {
		if g.Sid.Equals(sid) {
			return true, nil
		}
	}
	return false, nil
}

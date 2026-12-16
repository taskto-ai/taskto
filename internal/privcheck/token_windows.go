package privcheck

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const tokenElevationTypeFull = 2

func elevationType(token windows.Token) (uint32, error) {
	var kind, n uint32
	err := windows.GetTokenInformation(token, windows.TokenElevationType, (*byte)(unsafe.Pointer(&kind)), 4, &n)
	return kind, err
}

func integrity(token windows.Token) (uint32, error) {
	var n uint32
	_ = windows.GetTokenInformation(token, windows.TokenIntegrityLevel, nil, 0, &n)
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(token, windows.TokenIntegrityLevel, &buf[0], n, &n); err != nil {
		return 0, err
	}
	label := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buf[0]))
	sid := label.Label.Sid
	return sid.SubAuthority(uint32(sid.SubAuthorityCount()) - 1), nil
}

func heldPrivileges(token windows.Token) ([]string, error) {
	var n uint32
	_ = windows.GetTokenInformation(token, windows.TokenPrivileges, nil, 0, &n)
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(token, windows.TokenPrivileges, &buf[0], n, &n); err != nil {
		return nil, err
	}
	held := (*windows.Tokenprivileges)(unsafe.Pointer(&buf[0]))
	var out []string
	for _, name := range watchedPrivileges {
		ptr, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return nil, err
		}
		var luid windows.LUID
		if err := windows.LookupPrivilegeValue(nil, ptr, &luid); err != nil {
			return nil, err
		}
		for _, p := range held.AllPrivileges() {
			if p.Luid == luid {
				out = append(out, name)
				break
			}
		}
	}
	return out, nil
}

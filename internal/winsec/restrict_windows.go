package winsec

import (
	"golang.org/x/sys/windows"
)

func openForSecurity(path string, access uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
}

func (p Private) Restrict(path string) error {
	sa, err := p.attributes()
	if err != nil {
		return err
	}
	dacl, _, err := sa.SecurityDescriptor.DACL()
	if err != nil {
		return err
	}
	h, err := openForSecurity(path, windows.READ_CONTROL|windows.WRITE_DAC|windows.WRITE_OWNER)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	err = windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		p.Owner, nil, dacl, nil)
	if err != nil {
		return err
	}
	return p.check(h, true)
}

func (p Private) VerifyPath(path string) error {
	h, err := openForSecurity(path, windows.READ_CONTROL)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return p.check(h, true)
}

package winsec

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var ErrAccess = errors.New("unsafe Windows file permissions")

type Private struct {
	Owner *windows.SID
	Gate  bool
}

func UserSID(token windows.Token) (*windows.SID, error) {
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	return user.User.Sid.Copy()
}

func (p Private) attributes() (*windows.SecurityAttributes, error) {
	if p.Owner == nil || !p.Owner.IsValid() {
		return nil, ErrAccess
	}
	owner := p.Owner.String()
	list := "(A;;FA;;;" + owner + ")"
	if !p.Owner.IsWellKnown(windows.WinLocalSystemSid) {
		list += "(A;;FA;;;SY)"
	}
	if !p.Gate {
		list += "(A;;FA;;;BA)"
	}
	return protectedAttributes(owner, list)
}

func protectedAttributes(owner, list string) (*windows.SecurityAttributes, error) {
	sd, err := windows.SecurityDescriptorFromString("O:" + owner + "D:P" + list)
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}, nil
}

func (p Private) Pipe() (*os.File, *os.File, error) {
	sa, err := p.attributes()
	if err != nil {
		return nil, nil, err
	}
	var read, write windows.Handle
	if err := windows.CreatePipe(&read, &write, sa, 0); err != nil {
		return nil, nil, os.NewSyscallError("CreatePipe", err)
	}
	return os.NewFile(uintptr(read), "|0"), os.NewFile(uintptr(write), "|1"), nil
}

const trustedInstaller = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"

const (
	deleteChild = 0x0040
	writeRights = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA |
		windows.FILE_WRITE_ATTRIBUTES | deleteChild | windows.DELETE | windows.WRITE_DAC |
		windows.WRITE_OWNER | windows.GENERIC_WRITE | windows.GENERIC_ALL
)

func (p Private) trusted(sid *windows.SID, private bool) bool {
	return sid.Equals(p.Owner) || sid.IsWellKnown(windows.WinLocalSystemSid) ||
		(!p.Gate && sid.IsWellKnown(windows.WinBuiltinAdministratorsSid)) ||
		(!private && sid.String() == trustedInstaller)
}

func (p Private) check(h windows.Handle, private bool) error {
	if p.Owner == nil || !p.Owner.IsValid() {
		return ErrAccess
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return p.checkDescriptor(sd, private)
}

func (p Private) checkDescriptor(sd *windows.SECURITY_DESCRIPTOR, private bool) error {
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.IsValid() {
		return ErrAccess
	}
	if private {
		flags, _, err := sd.Control()
		if err != nil || flags&windows.SE_DACL_PROTECTED == 0 || !owner.Equals(p.Owner) {
			return ErrAccess
		}
	} else if !p.trusted(owner, false) {
		return ErrAccess
	}

	list, _, err := sd.DACL()
	if err != nil || list == nil {
		return ErrAccess
	}
	for i := uint32(0); i < uint32(list.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(list, i, &ace) != nil {
			return ErrAccess
		}
		if !private && (ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0) {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
			(private && ace.Header.AceFlags&windows.INHERITED_ACE != 0) {
			return ErrAccess
		}
		const sidOffset = int(unsafe.Offsetof(ace.SidStart))
		if int(ace.Header.AceSize) < sidOffset+8 {
			return ErrAccess
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.IsValid() || sid.Len() > int(ace.Header.AceSize)-sidOffset {
			return ErrAccess
		}
		if !p.trusted(sid, private) && (private || ace.Mask&writeRights != 0) {
			return ErrAccess
		}
	}
	return nil
}

func (p Private) CheckKey(key windows.Handle) error {
	if p.Owner == nil || !p.Owner.IsValid() {
		return ErrAccess
	}
	sd, err := windows.GetSecurityInfo(key, windows.SE_REGISTRY_KEY, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return p.checkDescriptor(sd, true)
}

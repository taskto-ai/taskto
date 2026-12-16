package wininstall

import (
	"errors"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
)

var (
	ErrAdmin    = errors.New("the Windows installer needs an elevated terminal")
	ErrIdentity = errors.New("the Windows account or profile could not be verified")
	ErrConflict = errors.New("the existing Windows installation cannot be claimed")
	ErrState    = errors.New("the Windows installation record could not be verified")
)

const GateName = "taskto-node"

func Terminal() error {
	if !privcheck.Administrator(windows.GetCurrentProcessToken()) {
		return ErrAdmin
	}
	for _, h := range []windows.Handle{windows.Stdin, windows.Stdout} {
		var mode uint32
		if windows.GetConsoleMode(h, &mode) != nil {
			return ErrAdmin
		}
	}
	return nil
}

func Exclusive(run func() error) error {
	if err := Terminal(); err != nil {
		return err
	}
	mutex, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(`Global\taskto-node-install`))
	if mutex != 0 {
		defer func() { _ = windows.CloseHandle(mutex) }()
	}
	if err != nil {
		return ErrConflict
	}
	return run()
}

type Person struct {
	SID     string
	Profile winsec.Witness
}

type Account struct {
	SID     string
	Comment string
}

func GateAccount() (Account, error) {
	a, _, err := localAccount()
	return a, err
}

func localAccount() (Account, uint32, error) {
	var raw *byte
	const userNotFound = 2221
	err := windows.NetUserGetInfo(nil, windows.StringToUTF16Ptr(GateName), 23, &raw)
	if err != nil && !errors.Is(err, windows.Errno(userNotFound)) {
		return Account{}, 0, ErrIdentity
	}
	if raw != nil {
		defer func() { _ = windows.NetApiBufferFree(raw) }()
	}
	host, err := windows.ComputerName()
	if err != nil {
		return Account{}, 0, ErrIdentity
	}
	sid, domain, kind, err := windows.LookupSID("", host+`\`+GateName)
	if raw == nil && errors.Is(err, windows.ERROR_NONE_MAPPED) {
		if err := noLocalGroup(); err != nil {
			return Account{}, 0, err
		}
		return Account{}, 0, nil
	}
	if raw == nil || err != nil || kind != windows.SidTypeUser || !strings.EqualFold(host, domain) {
		return Account{}, 0, ErrConflict
	}
	type userInfo23 struct {
		Name, FullName, Comment *uint16
		Flags                   uint32
		SID                     *windows.SID
	}
	info := (*userInfo23)(unsafe.Pointer(raw))
	if info.SID == nil || !info.SID.Equals(sid) {
		return Account{}, 0, ErrConflict
	}
	comment := ""
	if info.Comment != nil {
		comment = windows.UTF16PtrToString(info.Comment)
	}
	return Account{SID: sid.String(), Comment: comment}, info.Flags, nil
}

func profile(sid *windows.SID) (Person, error) {
	if sid == nil || !sid.IsValid() || !strings.HasPrefix(sid.String(), "S-1-5-21-") {
		return Person{}, ErrIdentity
	}
	name, _, kind, err := sid.LookupAccount("")
	if err != nil || kind != windows.SidTypeUser || strings.EqualFold(name, GateName) {
		return Person{}, ErrIdentity
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\`+sid.String(), registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return Person{}, ErrIdentity
	}
	defer k.Close()
	path, typ, err := k.GetStringValue("ProfileImagePath")
	if err != nil || (typ != registry.SZ && typ != registry.EXPAND_SZ) {
		return Person{}, ErrIdentity
	}
	const drive = "%SystemDrive%"
	if typ == registry.EXPAND_SZ && len(path) > len(drive) && strings.EqualFold(path[:len(drive)], drive) {
		root, err := windows.GetWindowsDirectory()
		if err != nil {
			return Person{}, ErrIdentity
		}
		path = filepath.VolumeName(root) + path[len(drive):]
	}
	if strings.Contains(path, "%") {
		return Person{}, ErrIdentity
	}
	w, err := winsec.Profile(path, sid)
	if err != nil {
		return Person{}, ErrIdentity
	}
	return Person{SID: sid.String(), Profile: w}, nil
}

func sessionField(id, field uint32) (string, error) {
	var data *uint16
	var size uint32
	wts := windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSQuerySessionInformationW")
	ok, _, _ := wts.Call(0, uintptr(id), uintptr(field), uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || data == nil {
		return "", ErrIdentity
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(data)))
	if size < 4 || size > 4096 || size%2 != 0 {
		return "", ErrIdentity
	}
	buf := unsafe.Slice(data, size/2)
	if buf[len(buf)-1] != 0 {
		return "", ErrIdentity
	}
	value := windows.UTF16ToString(buf)
	if value == "" || strings.ContainsAny(value, `\/`) {
		return "", ErrIdentity
	}
	return value, nil
}

func SignedIn() (Person, error) {
	id, err := privcheck.Session(windows.GetCurrentProcessToken())
	if err != nil || id == 0 || id == ^uint32(0) {
		return Person{}, ErrIdentity
	}
	const (
		userName   = 5
		domainName = 7
	)
	user, err := sessionField(id, userName)
	if err != nil {
		return Person{}, err
	}
	domain, err := sessionField(id, domainName)
	if err != nil {
		return Person{}, err
	}
	sid, _, kind, err := windows.LookupSID("", domain+`\`+user)
	if err != nil || kind != windows.SidTypeUser {
		return Person{}, ErrIdentity
	}
	return profile(sid)
}

func (p Person) Verify(token windows.Token) error {
	sid, err := winsec.UserSID(token)
	if err != nil || sid.String() != p.SID {
		return ErrIdentity
	}
	now, err := profile(sid)
	if err != nil || now != p {
		return ErrIdentity
	}
	return nil
}

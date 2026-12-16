package wininstall

import (
	"crypto/rand"
	"errors"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var netAPI = windows.NewLazySystemDLL("netapi32.dll")

func localGate() gateOperations {
	return gateOperations{
		account: localAccount, add: addGate, setDisabled: setDisabled,
		groups: gateGroups, defaultGroup: isUsers, leaveUsers: leaveUsers,
		rights: accountRights, changeRights: changeRights,
		hidden: hiddenValue, hide: hideGate, delete: deleteGate,
	}
}

// USER_INFO_1 supplies the comment in the same SAM operation as creation.
type userInfo1 struct {
	name, password *uint16
	age, privilege uint32
	home, comment  *uint16
	flags          uint32
	script         *uint16
}

func newUser(id string, password *uint16) userInfo1 {
	return userInfo1{
		name:      windows.StringToUTF16Ptr(GateName),
		password:  password,
		privilege: 1, comment: windows.StringToUTF16Ptr(id),
		flags: gateFlags | disabled | 1,
	}
}

func addGate(id string) error {
	password, err := windows.UTF16FromString(rand.Text() + rand.Text() + "Aa7!")
	if err != nil {
		return ErrIdentity
	}
	defer clear(password)
	u := newUser(id, &password[0])
	result, _, _ := netAPI.NewProc("NetUserAdd").Call(0, 1, uintptr(unsafe.Pointer(&u)), 0)
	if result != 0 {
		return ErrIdentity
	}
	return nil
}

func setDisabled(off bool) error {
	flags := uint32(gateFlags | 1)
	if off {
		flags |= disabled
	}
	name := windows.StringToUTF16Ptr(GateName)
	result, _, _ := netAPI.NewProc("NetUserSetInfo").Call(0, uintptr(unsafe.Pointer(name)), 1008, uintptr(unsafe.Pointer(&flags)), 0)
	if result != 0 {
		return ErrIdentity
	}
	return nil
}

func deleteGate() error {
	name := windows.StringToUTF16Ptr(GateName)
	result, _, _ := netAPI.NewProc("NetUserDel").Call(0, uintptr(unsafe.Pointer(name)))
	if result != 0 {
		return ErrIdentity
	}
	return nil
}

func noLocalGroup() error {
	const groupNotFound = 2220
	name := windows.StringToUTF16Ptr(GateName)
	var data *byte
	result, _, _ := netAPI.NewProc("NetLocalGroupGetInfo").Call(0, uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&data)))
	if data != nil {
		_ = windows.NetApiBufferFree(data)
	}
	if result != groupNotFound && result != uintptr(windows.ERROR_NO_SUCH_ALIAS) {
		return ErrConflict
	}
	return nil
}

func gateGroups() ([]string, error) {
	name := windows.StringToUTF16Ptr(GateName)
	var data *byte
	var n, total uint32
	// LG_INCLUDE_INDIRECT catches indirect membership in an administrative group.
	result, _, _ := netAPI.NewProc("NetUserGetLocalGroups").Call(0, uintptr(unsafe.Pointer(name)), 0, 1,
		uintptr(unsafe.Pointer(&data)), 0xffffffff, uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&total)))
	if data != nil {
		defer func() { _ = windows.NetApiBufferFree(data) }()
	}
	if result != 0 || n != total || n > 1 || (n > 0 && data == nil) {
		return nil, ErrIdentity
	}
	if n == 0 {
		return nil, nil
	}
	group := *(**uint16)(unsafe.Pointer(data))
	return []string{windows.UTF16PtrToString(group)}, nil
}

func isUsers(group string) bool {
	users, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		return false
	}
	name, _, _, err := users.LookupAccount("")
	return err == nil && strings.EqualFold(group, name)
}

func leaveUsers(value, group string) error {
	if !isUsers(group) {
		return ErrConflict
	}
	sid, err := windows.StringToSid(value)
	if err != nil {
		return ErrIdentity
	}
	local := windows.StringToUTF16Ptr(group)
	result, _, _ := netAPI.NewProc("NetLocalGroupDelMembers").Call(0, uintptr(unsafe.Pointer(local)), 0, uintptr(unsafe.Pointer(&sid)), 1)
	if result != 0 {
		return ErrIdentity
	}
	return nil
}

const userList = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon\SpecialAccounts\UserList`

func hiddenValue() (bool, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, userList, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, ErrIdentity
	}
	defer key.Close()
	value, kind, err := key.GetIntegerValue(GateName)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil || kind != registry.DWORD || value != 0 {
		return false, ErrConflict
	}
	return true, nil
}

func inspectHidden() error {
	if ok, err := hiddenValue(); err != nil || !ok {
		return ErrDoctor
	}
	return nil
}

func hideGate(hide bool) error {
	present, err := hiddenValue()
	if err != nil || present == hide {
		return err
	}
	const access = registry.SET_VALUE | registry.WOW64_64KEY
	if hide {
		key, _, err := registry.CreateKey(registry.LOCAL_MACHINE, userList, access)
		if err != nil {
			return ErrIdentity
		}
		defer key.Close()
		return key.SetDWordValue(GateName, 0)
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, userList, access)
	if err != nil {
		return ErrIdentity
	}
	defer key.Close()
	return key.DeleteValue(GateName)
}

package winsupervisor

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	secur32           = windows.NewLazySystemDLL("secur32.dll")
	procRegisterLogon = secur32.NewProc("LsaRegisterLogonProcess")
	procDeregister    = secur32.NewProc("LsaDeregisterLogonProcess")
	procLookupPackage = secur32.NewProc("LsaLookupAuthenticationPackage")
	procLogonUser     = secur32.NewProc("LsaLogonUser")
	procFreeReturn    = secur32.NewProc("LsaFreeReturnBuffer")
)

const (
	msv1Package      = "MICROSOFT_AUTHENTICATION_PACKAGE_V1_0"
	msv1S4ULogon     = 12
	logonTypeNetwork = 3
	logonOrigin      = "taskto-node"
	maxLogonProcess  = 127
)

var ErrLogon = errors.New("the gate's account could not be logged on")

func stage(name string, status uintptr) error {
	return fmt.Errorf("%w: %s %#x", ErrLogon, name, status)
}

type lsaString struct {
	Length        uint16
	MaximumLength uint16
	Buffer        *byte
}

type unicodeString struct {
	Length        uint16
	MaximumLength uint16
	Buffer        *uint16
}

type s4uLogon struct {
	MessageType uint32
	Flags       uint32
	Principal   unicodeString
	Domain      unicodeString
}

type tokenSource struct {
	Name [8]byte
	ID   windows.LUID
}

type quotaLimits struct {
	PagedPoolLimit        uintptr
	NonPagedPoolLimit     uintptr
	MinimumWorkingSetSize uintptr
	MaximumWorkingSetSize uintptr
	PagefileLimit         uintptr
	TimeLimit             int64
}

func newLSAString(s string) (lsaString, []byte) {
	b := append([]byte(s), 0)
	return lsaString{Length: uint16(len(s)), MaximumLength: uint16(len(b)), Buffer: &b[0]}, b
}

func buildS4U(user, domain string) ([]uint64, uint32, error) {
	u, d := utf16.Encode([]rune(user)), utf16.Encode([]rune(domain))
	if len(u) == 0 || len(d) == 0 || len(u) > 256 || len(d) > 256 || strings.ContainsRune(user, 0) || strings.ContainsRune(domain, 0) {
		return nil, 0, ErrLogon
	}
	head := int(unsafe.Sizeof(s4uLogon{}))
	size := head + 2*len(u) + 2*len(d)
	buf := make([]uint64, (size+7)/8)
	base := unsafe.Pointer(&buf[0])
	logon := (*s4uLogon)(base)
	logon.MessageType = msv1S4ULogon
	userText := (*uint16)(unsafe.Add(base, head))
	domainText := (*uint16)(unsafe.Add(base, head+2*len(u)))
	copy(unsafe.Slice(userText, len(u)), u)
	copy(unsafe.Slice(domainText, len(d)), d)
	logon.Principal = unicodeString{uint16(2 * len(u)), uint16(2 * len(u)), userText}
	logon.Domain = unicodeString{uint16(2 * len(d)), uint16(2 * len(d)), domainText}
	return buf, uint32(size), nil
}

func enableTcb() error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	p := windows.Tokenprivileges{PrivilegeCount: 1}
	if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr("SeTcbPrivilege"), &p.Privileges[0].Luid); err != nil {
		return err
	}
	p.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
	return windows.AdjustTokenPrivileges(token, false, &p, 0, nil, nil)
}

func gateAccount(gate *windows.SID) (name, domain string, err error) {
	host, err := windows.ComputerName()
	if err != nil || gate == nil || !gate.IsValid() {
		return "", "", ErrLogon
	}
	account, authority, kind, err := gate.LookupAccount("")
	if err != nil || kind != windows.SidTypeUser || !strings.EqualFold(authority, host) {
		return "", "", ErrLogon
	}
	return account, host, nil
}

func s4uToken(gate *windows.SID) (windows.Token, error) {
	name, domain, err := gateAccount(gate)
	if err != nil {
		return 0, err
	}
	submit, length, err := buildS4U(name, domain)
	if err != nil {
		return 0, err
	}
	if err := enableTcb(); err != nil {
		return 0, err
	}
	process, processBytes := newLSAString("taskto-node-supervisor")
	var handle windows.Handle
	var mode uint32
	if status, _, _ := procRegisterLogon.Call(uintptr(unsafe.Pointer(&process)), uintptr(unsafe.Pointer(&handle)), uintptr(unsafe.Pointer(&mode))); status != 0 {
		return 0, stage("register", status)
	}
	defer func() { _, _, _ = procDeregister.Call(uintptr(handle)) }()
	defer runtime.KeepAlive(processBytes)
	pkgName, pkgBytes := newLSAString(msv1Package)
	defer runtime.KeepAlive(pkgBytes)
	var pkg uint32
	if status, _, _ := procLookupPackage.Call(uintptr(handle), uintptr(unsafe.Pointer(&pkgName)), uintptr(unsafe.Pointer(&pkg))); status != 0 {
		return 0, stage("package", status)
	}
	origin, originBytes := newLSAString(logonOrigin)
	defer runtime.KeepAlive(originBytes)
	defer runtime.KeepAlive(submit)
	var source tokenSource
	copy(source.Name[:], "taskto")
	if ok, _, _ := advapi.NewProc("AllocateLocallyUniqueId").Call(uintptr(unsafe.Pointer(&source.ID))); ok == 0 {
		return 0, ErrLogon
	}
	var profile unsafe.Pointer
	var profileLength uint32
	var logonID windows.LUID
	var impersonation windows.Token
	var quotas quotaLimits
	var sub int32
	status, _, _ := procLogonUser.Call(uintptr(handle), uintptr(unsafe.Pointer(&origin)), logonTypeNetwork, uintptr(pkg),
		uintptr(unsafe.Pointer(&submit[0])), uintptr(length), 0, uintptr(unsafe.Pointer(&source)),
		uintptr(unsafe.Pointer(&profile)), uintptr(unsafe.Pointer(&profileLength)), uintptr(unsafe.Pointer(&logonID)),
		uintptr(unsafe.Pointer(&impersonation)), uintptr(unsafe.Pointer(&quotas)), uintptr(unsafe.Pointer(&sub)))
	if profile != nil {
		_, _, _ = procFreeReturn.Call(uintptr(profile))
	}
	if status != 0 || impersonation == 0 {
		return 0, stage("logon", status|uintptr(uint32(sub))<<32)
	}
	return impersonation, nil
}

func primaryToken(source windows.Token, gate *windows.SID) (windows.Token, error) {
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;" + gate.String() + ")")
	if err != nil {
		return 0, err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	var primary windows.Token
	if err := windows.DuplicateTokenEx(source, windows.MAXIMUM_ALLOWED, &sa, windows.SecurityImpersonation, windows.TokenPrimary, &primary); err != nil {
		return 0, err
	}
	return primary, nil
}

func gateToken(gate *windows.SID) (windows.Token, error) {
	logon, err := s4uToken(gate)
	if err != nil {
		return 0, err
	}
	defer logon.Close()
	return primaryToken(logon, gate)
}

func shareProcessToken(process windows.Handle, person, gate *windows.SID) error {
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY|windows.WRITE_DAC|windows.READ_CONTROL, &token); err != nil {
		return err
	}
	defer token.Close()
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;0xf01ff;;;SY)(A;;0xf01ff;;;" + gate.String() + ")(A;;0x8;;;" + person.String() + ")")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetSecurityInfo(windows.Handle(token), windows.SE_KERNEL_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

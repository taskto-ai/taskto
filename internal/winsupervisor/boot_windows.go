package winsupervisor

import (
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"taskto.ai/taskto/internal/winsec"
)

var advapi = windows.NewLazySystemDLL("advapi32.dll")

func markBoot() (string, error) {
	sys, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return "", err
	}
	policy := winsec.Private{Owner: sys, Gate: true}
	var key registry.Key
	for _, path := range []string{`SOFTWARE\taskto`, `SOFTWARE\taskto\node`} {
		key, err = registry.OpenKey(registry.LOCAL_MACHINE, path, registry.CREATE_SUB_KEY|registry.WOW64_64KEY|windows.READ_CONTROL)
		if err != nil {
			return "", err
		}
		defer key.Close()
		if err := policy.CheckKey(windows.Handle(key)); err != nil {
			return "", err
		}
	}
	return mark(key, "running", "SY")
}

func mark(parent registry.Key, name, owner string) (string, error) {
	sd, err := windows.SecurityDescriptorFromString("O:" + owner + "D:P(A;;KA;;;" + owner + ")")
	if err != nil {
		return "", err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	var key registry.Key
	var disposition uint32
	const volatile = 1
	result, _, _ := advapi.NewProc("RegCreateKeyExW").Call(uintptr(parent), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(name))), 0, 0, volatile, registry.WRITE|registry.READ, uintptr(unsafe.Pointer(&sa)), uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&disposition)))
	if result != 0 {
		return "", ErrSession
	}
	defer key.Close()
	result, _, _ = advapi.NewProc("RegFlushKey").Call(uintptr(key))
	if result != 0 {
		return "", ErrSession
	}
	switch disposition {
	case 1:
		return "gone", nil
	case 2:
		return "unknown", nil
	default:
		return "", ErrSession
	}
}

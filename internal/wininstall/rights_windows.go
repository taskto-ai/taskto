package wininstall

import (
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

var lsa = windows.NewLazySystemDLL("advapi32.dll")

func policyFor(value string, add bool, run func(windows.Handle, *windows.SID) error) error {
	sid, err := windows.StringToSid(value)
	if err != nil {
		return ErrIdentity
	}
	const lookupNames, createAccount = 0x800, 0x10
	access := uintptr(lookupNames)
	if add {
		access |= createAccount
	}
	var attrs windows.OBJECT_ATTRIBUTES
	var policy windows.Handle
	status, _, _ := lsa.NewProc("LsaOpenPolicy").Call(0, uintptr(unsafe.Pointer(&attrs)), access, uintptr(unsafe.Pointer(&policy)))
	if status != 0 {
		return ErrIdentity
	}
	defer func() { _, _, _ = lsa.NewProc("LsaClose").Call(uintptr(policy)) }()
	return run(policy, sid)
}

func accountRights(value string) ([]string, error) {
	var rights []string
	err := policyFor(value, false, func(policy windows.Handle, sid *windows.SID) error {
		var data *windows.NTUnicodeString
		var n uint32
		status, _, _ := lsa.NewProc("LsaEnumerateAccountRights").Call(uintptr(policy), uintptr(unsafe.Pointer(sid)), uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&n)))
		if status == 0xc0000034 {
			return nil
		}
		if status != 0 {
			return ErrIdentity
		}
		if data != nil {
			defer func() { _, _, _ = lsa.NewProc("LsaFreeMemory").Call(uintptr(unsafe.Pointer(data))) }()
		}
		if n > 256 || (n != 0 && data == nil) {
			return ErrIdentity
		}
		for _, entry := range unsafe.Slice(data, n) {
			rights = append(rights, entry.String())
		}
		return nil
	})
	return rights, err
}

func lsaRights(value string, add bool, rights []string) error {
	if len(rights) == 0 {
		return nil
	}
	return policyFor(value, add, func(policy windows.Handle, sid *windows.SID) error {
		names := make([]windows.NTUnicodeString, len(rights))
		for i, name := range rights {
			s, err := windows.NewNTUnicodeString(name)
			if err != nil {
				return ErrIdentity
			}
			names[i] = *s
		}
		var status uintptr
		if add {
			status, _, _ = lsa.NewProc("LsaAddAccountRights").Call(uintptr(policy), uintptr(unsafe.Pointer(sid)), uintptr(unsafe.Pointer(&names[0])), uintptr(len(names)))
		} else {
			status, _, _ = lsa.NewProc("LsaRemoveAccountRights").Call(uintptr(policy), uintptr(unsafe.Pointer(sid)), 0, uintptr(unsafe.Pointer(&names[0])), uintptr(len(names)))
		}
		if status != 0 {
			return ErrIdentity
		}
		return nil
	})
}

func changeRights(value string, add bool) error {
	held, err := accountRights(value)
	if err != nil {
		return err
	}
	has := func(name string) bool { return slices.Contains(held, name) }
	if !add {
		var present []string
		for _, name := range append(slices.Clone(gateRights[:]), legacyBatchDeny) {
			if has(name) {
				present = append(present, name)
			}
		}
		return lsaRights(value, false, present)
	}
	var missing []string
	for _, name := range gateRights {
		if !has(name) {
			missing = append(missing, name)
		}
	}
	if err := lsaRights(value, true, missing); err != nil {
		return err
	}
	if has(legacyBatchDeny) {
		return lsaRights(value, false, []string{legacyBatchDeny})
	}
	return nil
}

//go:build darwin

package cliworker

import (
	"encoding/binary"
	"errors"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	sysGetattrlist  = 220
	sysFgetattrlist = 228

	attrBitMapCount     = 5
	attrCmnExtendedSec  = 0x00400000
	fsoptNoFollow       = 1
	filesecHeaderBytes  = 36
	aclHeaderBytes      = 8
	aceBytes            = 24
	aceKindMask         = 0xf
	acePermit           = 1
	aceOnlyInherit      = 1 << 8
	noACLEntryCount     = 0xffffffff
	maxACLEntries       = 128
	aclWriteRightsMask  = 1<<2 | 1<<4 | 1<<5 | 1<<6 | 1<<8 | 1<<10 | 1<<12 | 1<<13 | 1<<21 | 1<<23
	attrBufferBytes     = 4096
	attrReferenceOffset = 4
)

type attrList struct {
	bitmapCount uint16
	reserved    uint16
	common      uint32
	volume      uint32
	directory   uint32
	file        uint32
	fork        uint32
}

var errACLUnreadable = errors.New("the access control list cannot be read")

func writableByACL(call func(*attrList, []byte) error) (bool, error) {
	list := attrList{bitmapCount: attrBitMapCount, common: attrCmnExtendedSec}
	buf := make([]byte, attrBufferBytes)
	if err := call(&list, buf); err != nil {
		return false, err
	}
	return aclGrantsWrite(buf)
}

func aclGrantsWrite(buf []byte) (bool, error) {
	if len(buf) < attrReferenceOffset+8 {
		return false, errACLUnreadable
	}
	total := int(binary.LittleEndian.Uint32(buf))
	offset := int(binary.LittleEndian.Uint32(buf[attrReferenceOffset:]))
	length := int(binary.LittleEndian.Uint32(buf[attrReferenceOffset+4:]))
	if length == 0 {
		return false, nil
	}
	start := attrReferenceOffset + offset
	if total > len(buf) || offset < 0 || start < 0 || start+length > len(buf) || length < filesecHeaderBytes+aclHeaderBytes {
		return false, errACLUnreadable
	}
	sec := buf[start : start+length]
	count := binary.LittleEndian.Uint32(sec[filesecHeaderBytes:])
	if count == noACLEntryCount {
		return false, nil
	}
	if count > maxACLEntries || filesecHeaderBytes+aclHeaderBytes+int(count)*aceBytes > len(sec) {
		return false, errACLUnreadable
	}
	for i := range int(count) {
		ace := sec[filesecHeaderBytes+aclHeaderBytes+i*aceBytes:]
		flags := binary.LittleEndian.Uint32(ace[16:])
		rights := binary.LittleEndian.Uint32(ace[20:])
		if flags&aceKindMask == acePermit && flags&aceOnlyInherit == 0 && rights&aclWriteRightsMask != 0 {
			return true, nil
		}
	}
	return false, nil
}

func call(trap uintptr, target uintptr, list *attrList, buf []byte, options uintptr) error {
	_, _, errno := syscall.Syscall6(trap, target, uintptr(unsafe.Pointer(list)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), options, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func descriptorWritableByACL(fd int) (bool, error) {
	return writableByACL(func(list *attrList, buf []byte) error {
		return call(sysFgetattrlist, uintptr(fd), list, buf, 0)
	})
}

func DescriptorWritableByACL(fd int) (bool, error) {
	return descriptorWritableByACL(fd)
}

func pathWritableByACL(path string) (bool, error) {
	name, err := syscall.BytePtrFromString(path)
	if err != nil {
		return false, err
	}
	writable, err := writableByACL(func(list *attrList, buf []byte) error {
		return call(sysGetattrlist, uintptr(unsafe.Pointer(name)), list, buf, fsoptNoFollow)
	})
	runtime.KeepAlive(name)
	return writable, err
}

func PathWritableByACL(path string) (bool, error) {
	return pathWritableByACL(path)
}

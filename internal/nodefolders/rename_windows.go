package nodefolders

import (
	"errors"
	"io/fs"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ntFileOpen                = 0x00000001
	ntNonDirectoryFile        = 0x00000040
	ntSynchronousIONonAlert   = 0x00000020
	ntOpenReparsePoint        = 0x00200000
	ntObjectCaseInsensitive   = 0x00000040
	ntStatusNameCollision     = 0xC0000035
	renameInformationHeadSize = 20
)

func ntFailure(err error) error {
	var status windows.NTStatus
	if !errors.As(err, &status) {
		return err
	}
	if uint32(status) == ntStatusNameCollision {
		return fs.ErrExist
	}
	switch status.Errno() {
	case windows.ERROR_NOT_SUPPORTED, windows.ERROR_INVALID_PARAMETER, windows.ERROR_INVALID_FUNCTION:
		return errNoAtomicRename
	}
	return status.Errno()
}

func renameNoReplace(dir *os.File, from, to string) error {
	if checkName(from) != nil || checkName(to) != nil {
		return ErrInvalid
	}
	name, err := windows.NewNTUnicodeString(from)
	if err != nil {
		return err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(dir.Fd()), ObjectName: name, Attributes: ntObjectCaseInsensitive}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var source windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&source, windows.DELETE|windows.SYNCHRONIZE, &attrs, &status, nil, windows.FILE_ATTRIBUTE_NORMAL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, ntFileOpen,
		ntNonDirectoryFile|ntSynchronousIONonAlert|ntOpenReparsePoint, 0, 0)
	if err != nil {
		return ntFailure(err)
	}
	defer func() { _ = windows.CloseHandle(source) }()
	target := windows.StringToUTF16(to)
	target = target[:len(target)-1]
	buffer := make([]byte, renameInformationHeadSize+4+2*len(target))
	buffer[0] = 0
	*(*windows.Handle)(unsafe.Pointer(&buffer[8])) = windows.Handle(dir.Fd())
	*(*uint32)(unsafe.Pointer(&buffer[16])) = uint32(2 * len(target))
	for i, c := range target {
		*(*uint16)(unsafe.Pointer(&buffer[20+2*i])) = c
	}
	err = windows.NtSetInformationFile(source, &status, &buffer[0], uint32(len(buffer)), windows.FileRenameInformation)
	if err != nil {
		return ntFailure(err)
	}
	return nil
}

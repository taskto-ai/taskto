package winsec

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

func CheckPlainRoot(path string) error {
	if len(path) < 3 || !isDriveLetter(path[0]) || path[1:3] != `:\` {
		return ErrName
	}
	if len(path) == 3 {
		return nil
	}
	for _, part := range strings.Split(path[3:], `\`) {
		if err := CheckComponent(part); err != nil {
			return err
		}
	}
	return nil
}

func CheckPlainDir(path string) error {
	if err := CheckPlainRoot(path); err != nil {
		return err
	}
	current := path[:3]
	if err := plainDirectory(current); err != nil {
		return err
	}
	if len(path) == 3 {
		return nil
	}
	for _, part := range strings.Split(path[3:], `\`) {
		if !strings.HasSuffix(current, `\`) {
			current += `\`
		}
		current += part
		if err := plainDirectory(current); err != nil {
			return err
		}
	}
	return plainFinal(path)
}

func isDriveLetter(c byte) bool { return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }

func plainOpen(path string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, ErrName
	}
	return windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
}

func plainDirectory(path string) error {
	h, err := plainOpen(path)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return ErrObject
	}
	return nil
}

func plainFinal(path string) error {
	h, err := plainOpen(path)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	actual, err := finalPath(h)
	if err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimPrefix(actual, `\\?\`), path) {
		return ErrName
	}
	return nil
}

func OpenPlain(path string) (*os.File, error) {
	h, err := plainOpen(path)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

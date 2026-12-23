package winsec

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func WithProgram(path string, owner *windows.SID, start func() error) error {
	if filepath.Clean(path) != path || !strings.EqualFold(filepath.Ext(path), ".exe") {
		return ErrName
	}
	p := Private{Owner: owner}
	var w walk
	defer w.close()
	if err := w.parent(filepath.Dir(path), filepath.Base(path), p, false); err != nil {
		return err
	}
	f, err := p.openFile(w.path+`\`+filepath.Base(path), false, windows.OPEN_EXISTING)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return ErrObject
	}
	var facts windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &facts) != nil || facts.NumberOfLinks != 1 {
		return ErrObject
	}
	return start()
}

func WithInstalledProgram(path string, start func() error) error {
	if filepath.Clean(path) != path || !strings.EqualFold(filepath.Ext(path), ".exe") {
		return ErrName
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return err
	}
	for _, part := range []struct {
		path string
		dir  bool
	}{{filepath.Dir(path), true}, {path, false}} {
		h, err := holdInstalled(part.path, part.dir)
		if err != nil {
			return err
		}
		defer func() { _ = windows.CloseHandle(h) }()
		if err := (Private{Owner: system}).check(h, false); err != nil {
			return err
		}
	}
	return start()
}

func holdInstalled(path string, dir bool) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, ErrName
	}
	flags, share, access := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT), uint32(windows.FILE_SHARE_READ), uint32(windows.FILE_READ_DATA)
	if dir {
		access = windows.FILE_TRAVERSE
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
		share |= windows.FILE_SHARE_WRITE
	}
	h, err := windows.CreateFile(name, access|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return 0, err
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err == nil {
		isDir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
		if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || isDir != dir {
			err = ErrObject
		}
	}
	if err == nil {
		var actual string
		if actual, err = finalPath(h); err == nil && !strings.EqualFold(actual, `\\?\`+path) {
			err = ErrName
		}
	}
	if err != nil {
		_ = windows.CloseHandle(h)
		return 0, err
	}
	return h, nil
}

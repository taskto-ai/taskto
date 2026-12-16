package winsec

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func (p Private) OpenWork(path string, dir bool) (*os.File, error) {
	var w walk
	defer w.close()
	parent, leaf := filepath.Dir(path), filepath.Base(path)
	if err := w.parent(parent, leaf, p, false); err != nil {
		return nil, err
	}
	h, err := open(w.path+`\`+leaf, dir, windows.GENERIC_READ, windows.FILE_SHARE_READ, windows.OPEN_EXISTING, nil)
	if err != nil {
		return nil, err
	}
	if err := p.checkWork(h); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func (p Private) checkWork(h windows.Handle) error {
	if err := p.check(h, false); err != nil {
		return err
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.Equals(p.Owner) {
		return ErrAccess
	}
	return nil
}

func (p Private) RemoveWork(path string, dir bool) error {
	var w walk
	defer w.close()
	parent, leaf := filepath.Dir(path), filepath.Base(path)
	if err := w.parent(parent, leaf, p, false); err != nil {
		return err
	}
	h, err := open(w.path+`\`+leaf, dir, windows.DELETE|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, 0, windows.OPEN_EXISTING, nil)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if err := p.checkWork(h); err != nil {
		return err
	}
	remove := byte(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &remove, 1)
}

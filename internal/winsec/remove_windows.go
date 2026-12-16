package winsec

import (
	"errors"

	"golang.org/x/sys/windows"
)

func (p Private) Remove(dir, name string) error {
	var w walk
	defer w.close()
	if err := w.parent(dir, name, p, true); err != nil {
		return err
	}
	h, err := open(w.path+"\\"+name, false, windows.DELETE|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, 0, windows.OPEN_EXISTING, nil)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if err := p.check(h, true); err != nil {
		return err
	}
	remove := byte(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &remove, 1)
}

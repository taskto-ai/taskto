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

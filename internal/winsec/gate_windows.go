package winsec

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// InspectGate inspects file metadata only. A missing credential is normal before pairing.
func (p Private) InspectGate(dir string) (bool, error) {
	return p.gate(dir, false)
}

func (p Private) RemoveGate(dir string) error {
	_, err := p.gate(dir, true)
	return err
}

func gateFile(name string) bool {
	switch name {
	case "credential", "pair.lock", "status.json":
		return true
	}
	id, temp := strings.CutPrefix(name, ".taskto-")
	return temp && len(id) == 26 && strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == ""
}

// With backup access an empty DACL could pass the ordinary privacy check even
// though neither the gate nor SYSTEM could use the object. Require the exact list.
func (p Private) gateAccess(h windows.Handle) error {
	sa, err := p.attributes()
	if err != nil {
		return err
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil || p.checkDescriptor(sd, true) != nil || sd.String() == "" || sd.String() != sa.SecurityDescriptor.String() {
		return ErrAccess
	}
	return nil
}

func (p Private) gate(dir string, remove bool) (bool, error) {
	if !p.Gate || filepath.Base(dir) != "node-gate" {
		return false, ErrName
	}
	var w walk
	defer w.close()
	if _, err := w.directory(filepath.Dir(dir), nil); err != nil {
		return false, err
	}
	path := w.path + `\node-gate`
	access := uint32(windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES)
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE)
	if remove {
		access |= windows.DELETE
		share = 0
	}
	h, err := open(path, true, access|windows.FILE_LIST_DIRECTORY, share, windows.OPEN_EXISTING, nil)
	if err != nil {
		return false, err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	if err := p.gateAccess(h); err != nil {
		return false, err
	}
	names, err := f.Readdirnames(65)
	if err != nil && !errors.Is(err, io.EOF) || len(names) > 64 {
		return false, ErrObject
	}
	var files []windows.Handle
	defer func() {
		for _, file := range files {
			_ = windows.CloseHandle(file)
		}
	}()
	paired := false
	for _, name := range names {
		if !gateFile(name) {
			return false, ErrObject
		}
		file, err := openWithFlags(path+`\`+name, false, access, share, windows.OPEN_EXISTING, nil, windows.FILE_FLAG_BACKUP_SEMANTICS)
		if err != nil {
			return false, ErrObject
		}
		files = append(files, file)
		if err := p.gateAccess(file); err != nil {
			return false, err
		}
		if name == "credential" {
			var info windows.ByHandleFileInformation
			if windows.GetFileInformationByHandle(file, &info) != nil {
				return false, ErrObject
			}
			paired = info.FileSizeHigh == 0 && info.FileSizeLow > 0 && info.FileSizeLow <= 1024
		}
	}
	if !remove {
		return paired, nil
	}
	// Hold every checked file until the whole inventory has passed. Never
	// recurse, follow a link or delete a later occupant by name.
	for len(files) > 0 {
		n := len(files) - 1
		if err := dispose(files[n]); err != nil {
			return false, err
		}
		err := windows.CloseHandle(files[n])
		files = files[:n]
		if err != nil {
			return false, err
		}
	}
	return false, dispose(h)
}

func dispose(h windows.Handle) error {
	remove := byte(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &remove, 1)
}

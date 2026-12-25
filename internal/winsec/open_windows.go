package winsec

import (
	"errors"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

var ErrFolderBusy = errors.New("a folder of the lock is being renamed or removed")

func finalPath(h windows.Handle) (string, error) {
	for size := uint32(512); size <= 32768; {
		buf := make([]uint16, size)
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], size, 0)
		if err != nil {
			return "", err
		}
		if n < size {
			return windows.UTF16ToString(buf[:n]), nil
		}
		size = n + 1
	}
	return "", ErrName
}

func verify(h windows.Handle, path string, dir bool) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir ||
		(!dir && info.NumberOfLinks != 1) {
		return ErrObject
	}
	actual, err := finalPath(h)
	if err != nil {
		return err
	}
	if actual != path {
		return ErrName
	}
	if dir {
		var flags [4]byte
		if err := windows.GetFileInformationByHandleEx(h, windows.FileCaseSensitiveInfo, &flags[0], 4); err != nil {
			return err
		}
		if flags[0]&windows.FILE_CS_FLAG_CASE_SENSITIVE_DIR != 0 {
			return ErrObject
		}
	}
	return nil
}

func open(path string, dir bool, access, share, mode uint32, sa *windows.SecurityAttributes) (windows.Handle, error) {
	return openWithFlags(path, dir, access, share, mode, sa, 0)
}

func openWithFlags(path string, dir bool, access, share, mode uint32, sa *windows.SecurityAttributes, flags uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, ErrName
	}
	flags |= windows.FILE_FLAG_OPEN_REPARSE_POINT
	if dir {
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	h, err := windows.CreateFile(name, access, share, sa, mode, flags, 0)
	if err != nil {
		return 0, err
	}
	if err := verify(h, path, dir); err != nil {
		_ = windows.CloseHandle(h)
		return 0, err
	}
	return h, nil
}

type walk struct {
	path string
	held []windows.Handle
}

func (w *walk) close() {
	for i := len(w.held) - 1; i >= 0; i-- {
		_ = windows.CloseHandle(w.held[i])
	}
}

func (w *walk) directory(path string, create *windows.SecurityAttributes) (windows.Handle, error) {
	if len(path) < 4 || path[0] < 'A' || path[0] > 'Z' || path[1:3] != `:\` {
		return 0, ErrName
	}
	w.path = `\\?\` + path[:2]
	parts := strings.Split(path[3:], `\`)
	for i, part := range parts {
		if err := CheckName(part); err != nil {
			return 0, err
		}
		w.path += `\` + part
		access := uint32(windows.FILE_READ_ATTRIBUTES | windows.FILE_TRAVERSE)
		if i == len(parts)-1 {
			access |= windows.READ_CONTROL
			if create != nil {
				name, err := windows.UTF16PtrFromString(w.path)
				if err != nil {
					return 0, ErrName
				}
				if err := windows.CreateDirectory(name, create); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
					return 0, err
				}
			}
		}
		h, err := open(w.path, true, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.OPEN_EXISTING, nil)
		if err != nil {
			return 0, err
		}
		w.held = append(w.held, h)
	}
	return w.held[len(w.held)-1], nil
}

func (p Private) EnsureDir(path string) error {
	sa, err := p.attributes()
	if err != nil {
		return err
	}
	var w walk
	defer w.close()
	h, err := w.directory(path, sa)
	if err != nil {
		return err
	}
	return p.check(h, true)
}

func (p Private) CheckDir(path string) error {
	var w walk
	defer w.close()
	h, err := w.directory(path, nil)
	if err != nil {
		return err
	}
	return p.check(h, true)
}

func EnsureInstallRoot(path string, owner *windows.SID) error {
	if owner == nil || !owner.IsValid() {
		return ErrAccess
	}
	sa, err := protectedAttributes(owner.String(), "(A;;FA;;;"+owner.String()+")(A;;FA;;;SY)(A;;0x200a0;;;AU)")
	if err != nil {
		return err
	}
	var w walk
	defer w.close()
	h, err := w.directory(path, sa)
	if err != nil {
		return err
	}
	return Private{Owner: owner}.check(h, false)
}

func CheckOwnedDir(path string, owner *windows.SID) error {
	var w walk
	defer w.close()
	h, err := w.directory(path, nil)
	if err != nil {
		return err
	}
	return Private{Owner: owner}.check(h, false)
}

func OpenOwned(dir, name string, owner *windows.SID) (*os.File, error) {
	return Private{Owner: owner}.file(dir, name, false, windows.OPEN_EXISTING)
}

func (p Private) Open(dir, name string) (*os.File, error) {
	return p.file(dir, name, true, windows.OPEN_EXISTING)
}

func (p Private) Create(dir, name string) (*os.File, error) {
	f, err := p.file(dir, name, true, windows.CREATE_NEW)
	if errors.Is(err, windows.ERROR_FILE_EXISTS) {
		existing, check := p.Open(dir, name)
		if errors.Is(check, ErrName) {
			return nil, ErrName
		}
		if existing != nil {
			_ = existing.Close()
		}
	}
	return f, err
}

func (p Private) Lock(dir, name string) (*os.File, error) {
	w, err := p.lockedFolder(dir, name)
	defer w.close()
	if err != nil {
		return nil, err
	}
	return p.openFile(w.path+`\`+name, true, windows.OPEN_ALWAYS)
}

func (p Private) lockedFolder(dir, name string) (*walk, error) {
	start := time.Now()
	for {
		w := &walk{}
		err := w.parent(dir, name, p, true)
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return w, err
		}
		w.close()
		if time.Since(start) > sharedWait {
			return &walk{}, ErrFolderBusy
		}
		time.Sleep(sharedPause)
	}
}

func (p Private) file(dir, name string, private bool, mode uint32) (*os.File, error) {
	var w walk
	defer w.close()
	if err := w.parent(dir, name, p, private); err != nil {
		return nil, err
	}
	return p.openFile(w.path+`\`+name, private, mode)
}

func (w *walk) parent(dir, name string, p Private, private bool) error {
	if err := CheckName(name); err != nil {
		return err
	}
	h, err := w.directory(dir, nil)
	if err != nil {
		return err
	}
	return p.check(h, private)
}

func (p Private) openFile(path string, private bool, mode uint32) (*os.File, error) {
	access, share := uint32(windows.GENERIC_READ), uint32(windows.FILE_SHARE_READ)
	var sa *windows.SecurityAttributes
	if mode != windows.OPEN_EXISTING {
		var err error
		sa, err = p.attributes()
		if err != nil {
			return nil, err
		}
		access |= windows.GENERIC_WRITE
		share = 0
	}
	h, err := open(path, false, access, share, mode, sa)
	if err != nil {
		return nil, err
	}
	if err := p.check(h, private); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func (p Private) OpenWorkDir(path string) (*os.File, error) {
	var w walk
	defer w.close()
	h, err := w.directory(path, nil)
	if err != nil {
		return nil, err
	}
	if err := p.check(h, true); err != nil {
		return nil, err
	}
	w.held = w.held[:len(w.held)-1]
	return os.NewFile(uintptr(h), path), nil
}

func (p Private) HoldDir(path string) (func(), error) {
	var w walk
	h, err := w.directory(path, nil)
	if err == nil {
		err = p.check(h, true)
	}
	if err != nil {
		w.close()
		return nil, err
	}
	return w.close, nil
}

func FinalPathOf(h windows.Handle) (string, error) { return finalPath(h) }

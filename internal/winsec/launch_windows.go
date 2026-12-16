package winsec

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const launchLimit = 2048

type launch struct {
	dir, name     string
	owner, reader *windows.SID
}

func machineLaunch(id string, reader *windows.SID) (launch, error) {
	if len(id) < 26 || len(id) > 64 || strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" || reader == nil || !reader.IsValid() {
		return launch{}, ErrName
	}
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return launch{}, err
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil || reader.Equals(system) {
		return launch{}, ErrAccess
	}
	return launch{filepath.Join(root, "taskto"), "launch-" + id + ".json", system, reader}, nil
}

func PublishLaunch(id string, reader *windows.SID, data []byte) (*os.File, error) {
	l, err := machineLaunch(id, reader)
	if err != nil {
		return nil, err
	}
	sid, err := UserSID(windows.GetCurrentProcessToken())
	if err != nil || !l.owner.Equals(sid) {
		return nil, ErrAccess
	}
	return l.publish(data)
}

func ReadLaunch(id string) ([]byte, error) {
	sid, err := UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		return nil, err
	}
	l, err := machineLaunch(id, sid)
	if err != nil {
		return nil, err
	}
	return l.read()
}

func (l launch) open(create bool) (*os.File, error) {
	var w walk
	defer w.close()
	if err := w.parent(l.dir, l.name, Private{Owner: l.owner}, false); err != nil {
		return nil, err
	}
	owner := l.owner.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + owner + "D:P(A;;FA;;;" + owner + ")(A;;FR;;;" + l.reader.String() + ")")
	if err != nil {
		return nil, err
	}
	mode, flags := uint32(windows.OPEN_EXISTING), uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	access := uint32(windows.GENERIC_READ)
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	var sa *windows.SecurityAttributes
	if create {
		sa = &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
		mode = windows.CREATE_NEW
		flags |= windows.FILE_FLAG_DELETE_ON_CLOSE
		access |= windows.GENERIC_WRITE | windows.DELETE
		share = windows.FILE_SHARE_READ | windows.FILE_SHARE_DELETE
	}
	path := w.path + "\\" + l.name
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(path), access, share, sa, mode, flags, 0)
	if err != nil {
		return nil, err
	}
	actual, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil || verify(h, path, false) != nil || sd.String() == "" || sd.String() != actual.String() {
		_ = windows.CloseHandle(h)
		return nil, ErrAccess
	}
	return os.NewFile(uintptr(h), path), nil
}

func (l launch) publish(data []byte) (*os.File, error) {
	if len(data) == 0 || len(data) > launchLimit {
		return nil, ErrWrite
	}
	f, err := l.open(true)
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(data); err != nil || f.Sync() != nil {
		_ = f.Close()
		return nil, ErrWrite
	}
	return f, nil
}

func (l launch) read() ([]byte, error) {
	f, err := l.open(false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, launchLimit+1))
	if err != nil || len(data) == 0 || len(data) > launchLimit {
		return nil, ErrObject
	}
	return data, nil
}

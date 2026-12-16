package winsec

import (
	"encoding/hex"

	"golang.org/x/sys/windows"
)

type Witness struct {
	Path     string
	File     string
	Creation windows.Filetime
}

func Profile(path string, owner *windows.SID) (Witness, error) {
	var w walk
	defer w.close()
	h, err := w.directory(path, nil)
	if err != nil {
		return Witness{}, err
	}
	if err := (Private{Owner: owner}).check(h, false); err != nil {
		return Witness{}, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return Witness{}, err
	}
	var id struct {
		_    [0]uint64
		data [24]byte
	}
	if err := windows.GetFileInformationByHandleEx(h, windows.FileIdInfo, &id.data[0], uint32(len(id.data))); err != nil {
		return Witness{}, err
	}
	if info.CreationTime == (windows.Filetime{}) || id.data == [24]byte{} {
		return Witness{}, ErrObject
	}
	return Witness{path, hex.EncodeToString(id.data[:]), info.CreationTime}, nil
}

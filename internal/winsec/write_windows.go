package winsec

import (
	"crypto/rand"
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

var ErrWrite = errors.New("atomic Windows file write failed")

func (p Private) WriteNew(dir, name string, data []byte) error {
	return p.write(dir, name, data, false, windows.FlushFileBuffers, windows.MoveFileEx)
}

func (p Private) Replace(dir, name string, data []byte) error {
	return p.write(dir, name, data, true, windows.FlushFileBuffers, windows.MoveFileEx)
}

func (p Private) write(dir, name string, data []byte, replace bool,
	flush func(windows.Handle) error, move func(*uint16, *uint16, uint32) error) (result error) {
	w := walk{atomicWrite: true}
	defer w.close()
	if err := w.parent(dir, name, p, true); err != nil {
		return err
	}
	target := w.path + `\` + name
	temp := w.path + `\.taskto-` + rand.Text()
	from, err := windows.UTF16PtrFromString(temp)
	if err != nil {
		return ErrWrite
	}
	to, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return ErrName
	}
	f, err := p.openFile(temp, true, windows.CREATE_NEW)
	if err != nil {
		return ErrWrite
	}
	defer func() {
		if result != nil && windows.DeleteFile(from) != nil {
			result = ErrWrite
		}
	}()
	if _, err = f.Write(data); err == nil {
		err = flush(windows.Handle(f.Fd()))
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return ErrWrite
	}
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if replace {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	return retryMove(func() error {
		existing, err := p.openFile(target, true, windows.OPEN_EXISTING)
		if err == nil {
			if err = existing.Close(); err != nil {
				return ErrWrite
			}
		} else if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return err
		}
		return move(from, to, flags)
	})
}

func retryMove(move func() error) error {
	for attempt := range 5 {
		err := move()
		if err == nil || errors.Is(err, ErrName) || errors.Is(err, ErrObject) || errors.Is(err, ErrAccess) {
			return err
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			break
		}
		if attempt < 4 {
			time.Sleep(10 * time.Millisecond << attempt)
		}
	}
	return ErrWrite
}

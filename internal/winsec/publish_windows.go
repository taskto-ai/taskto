package winsec

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

type Programs struct {
	held  walk
	owner *windows.SID
}

func OpenPrograms(dir string, owner *windows.SID) (*Programs, error) {
	p := &Programs{owner: owner, held: walk{atomicWrite: true}}
	if err := p.held.parent(dir, "taskto.exe", Private{Owner: owner}, false); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func (p *Programs) Close() {
	p.held.close()
	p.held.held = nil
}

func (p *Programs) path(name string) (string, error) {
	if len(p.held.held) == 0 || (name != "taskto.exe" && name != "taskto.exe.old" && name != "taskto.exe.new") {
		return "", ErrName
	}
	return p.held.path + `\` + name, nil
}

func (p *Programs) Open(name string) (*os.File, error) {
	path, err := p.path(name)
	if err != nil {
		return nil, err
	}
	return (Private{Owner: p.owner}).openFile(path, false, windows.OPEN_EXISTING)
}

func (p *Programs) Remove(name string) error {
	return p.remove(name, nil)
}

// RemoveInstalled compares and retires the protected copy on one handle.
func (p *Programs) RemoveInstalled(want [sha256.Size]byte) error {
	return p.remove("taskto.exe", &want)
}

func (p *Programs) remove(name string, want *[sha256.Size]byte) error {
	path, err := p.path(name)
	if err != nil {
		return err
	}
	h, err := open(path, false, windows.GENERIC_READ|windows.DELETE, 0, windows.OPEN_EXISTING, nil)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	if err := (Private{Owner: p.owner}).check(h, false); err != nil {
		return err
	}
	if want != nil {
		digest := sha256.New()
		n, err := io.Copy(digest, f)
		if err != nil || n == 0 || [sha256.Size]byte(digest.Sum(nil)) != *want {
			return ErrObject
		}
	}
	return dispose(h)
}

func (p *Programs) Stage(name string, source io.Reader) error {
	target, err := p.path(name)
	if err != nil {
		return err
	}
	owner := p.owner.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + owner + "D:P(A;;FA;;;" + owner + ")(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFX;;;AU)")
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	temp := p.held.path + `\.taskto-` + rand.Text()
	h, err := open(temp, false, windows.GENERIC_WRITE|windows.READ_CONTROL, 0, windows.CREATE_NEW, &sa)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), temp)
	keep := false
	defer func() {
		if !keep {
			_ = windows.DeleteFile(windows.StringToUTF16Ptr(temp))
		}
	}()
	if err := (Private{Owner: p.owner}).check(h, false); err != nil {
		_ = f.Close()
		return err
	}
	written, err := io.Copy(f, source)
	if err == nil && written > 0 {
		err = windows.FlushFileBuffers(h)
	}
	if closeErr := f.Close(); closeErr != nil || err != nil || written == 0 {
		return ErrWrite
	}
	from, to := windows.StringToUTF16Ptr(temp), windows.StringToUTF16Ptr(target)
	err = retryMove(func() error { return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH) })
	keep = err == nil
	return err
}

func (p *Programs) Activate(source string) error {
	if source != "taskto.exe.new" && source != "taskto.exe.old" {
		return ErrName
	}
	for _, name := range []string{source, "taskto.exe"} {
		f, err := p.Open(name)
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	from, err := p.path(source)
	if err != nil {
		return err
	}
	to, err := p.path("taskto.exe")
	if err != nil {
		return err
	}
	old, next := windows.StringToUTF16Ptr(from), windows.StringToUTF16Ptr(to)
	return retryMove(func() error {
		return windows.MoveFileEx(old, next, windows.MOVEFILE_WRITE_THROUGH|windows.MOVEFILE_REPLACE_EXISTING)
	})
}

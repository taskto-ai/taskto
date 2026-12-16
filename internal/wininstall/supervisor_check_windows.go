package wininstall

import (
	"errors"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"taskto.ai/taskto/internal/winpipe"
)

const controlPipe = `\\.\pipe\taskto-node-control`

// Ask only whether the name exists. Do not connect to an unverified server.
func noControlPipe() error {
	name := windows.StringToUTF16Ptr(controlPipe)
	ok, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("WaitNamedPipeW").Call(uintptr(unsafe.Pointer(name)), 1)
	if ok == 0 && errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	return ErrConflict
}

func checkSupervisor(h *mgr.Service, path string, pid uint32, probe bool) error {
	if pid == 0 {
		return ErrConflict
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return ErrConflict
	}
	defer func() { _ = windows.CloseHandle(process) }()
	var image [32768]uint16
	n := uint32(len(image))
	if windows.QueryFullProcessImageName(process, 0, &image[0], &n) != nil || !strings.EqualFold(windows.UTF16ToString(image[:n]), path) {
		return ErrConflict
	}
	var token windows.Token
	if windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token) != nil {
		return ErrConflict
	}
	defer token.Close()
	id, err := winpipe.Describe(process, token)
	if err != nil || id.Session != 0 || id.PID != pid || !id.SID.IsWellKnown(windows.WinLocalSystemSid) {
		return ErrConflict
	}
	if probe {
		conn, err := winpipe.Dial(controlPipe, id)
		if err != nil {
			return ErrConflict
		}
		_ = conn.Close()
	}
	status, err := h.Query()
	if err != nil || status.State != svc.Running || status.ProcessId != pid {
		return ErrConflict
	}
	state, err := windows.WaitForSingleObject(process, 0)
	if err != nil || state != uint32(windows.WAIT_TIMEOUT) {
		return ErrConflict
	}
	return nil
}

type serviceInventory struct {
	present, staged, running bool
}

func (r registration) inspect(probe bool) (serviceInventory, error) {
	var v serviceInventory
	h, err := openService(0)
	if err != nil {
		return v, err
	}
	if h == nil {
		if source, err := eventSource(r.intent.ID); err != nil || source != noSource {
			return v, ErrConflict
		}
		return v, noControlPipe()
	}
	defer h.Close()
	s, staged, err := r.snapshot(h)
	if err != nil {
		return v, err
	}
	v = serviceInventory{true, staged, s.status.State == svc.Running}
	if v.running {
		return v, checkSupervisor(h, r.program, s.status.ProcessId, probe)
	}
	return v, noControlPipe()
}

func installedRegistration() (registration, error) {
	path, err := programPath()
	if err != nil {
		return registration{}, ErrDoctor
	}
	r, err := Machine()
	if err != nil {
		return registration{}, ErrDoctor
	}
	i, _, err := r.Read()
	if err != nil || i.Phase != "done" {
		return registration{}, ErrDoctor
	}
	return registration{i, path}, nil
}

func diagnoseService(probe bool) error {
	r, err := installedRegistration()
	if err != nil {
		return err
	}
	v, err := r.inspect(probe)
	if err != nil || !v.running {
		return ErrDoctor
	}
	return nil
}

package winpipe

import (
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
)

var ErrPeer = errors.New("the Windows pipe peer could not be verified")

type Identity struct {
	PID     uint32
	Created windows.Filetime
	SID     *windows.SID
	Session uint32
}

func Describe(process windows.Handle, token windows.Token) (Identity, error) {
	var id Identity
	pid, err := windows.GetProcessId(process)
	if err != nil {
		return id, err
	}
	id.PID = pid
	var exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(process, &id.Created, &exit, &kernel, &user); err != nil {
		return Identity{}, err
	}
	id.SID, err = winsec.UserSID(token)
	if err != nil {
		return Identity{}, err
	}
	id.Session, err = privcheck.Session(token)
	return id, err
}

func (id Identity) matches(token windows.Token) bool {
	sid, err := winsec.UserSID(token)
	if err != nil || id.SID == nil || !sid.Equals(id.SID) {
		return false
	}
	session, err := privcheck.Session(token)
	return err == nil && session == id.Session
}

func (id Identity) checkProcess(pid uint32, server bool) (windows.Handle, error) {
	if pid == 0 || pid != id.PID {
		return 0, ErrPeer
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return 0, ErrPeer
	}
	var created, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(process, &created, &exit, &kernel, &user) != nil || created != id.Created || !running(process) {
		_ = windows.CloseHandle(process)
		return 0, ErrPeer
	}
	if server {
		var token windows.Token
		if windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token) != nil {
			_ = windows.CloseHandle(process)
			return 0, ErrPeer
		}
		defer token.Close()
		if !id.matches(token) {
			_ = windows.CloseHandle(process)
			return 0, ErrPeer
		}
	}
	return process, nil
}

func running(process windows.Handle) bool {
	status, err := windows.WaitForSingleObject(process, 0)
	return err == nil && status == uint32(windows.WAIT_TIMEOUT)
}

func clientToken(pipe windows.Handle) (windows.Token, error) {
	result := make(chan windows.Token, 1)
	go func() {
		runtime.LockOSThread()
		proc := windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateNamedPipeClient")
		ok, _, _ := proc.Call(uintptr(pipe))
		if ok == 0 {
			runtime.UnlockOSThread()
			result <- 0
			return
		}
		var token windows.Token
		err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &token)
		if windows.RevertToSelf() != nil {
			if err == nil {
				_ = token.Close()
			}
			result <- 0
			return
		}
		runtime.UnlockOSThread()
		if err != nil {
			result <- 0
			return
		}
		result <- token
	}()
	token := <-result
	if token == 0 {
		return 0, ErrPeer
	}
	return token, nil
}

func attributes(sid *windows.SID, control bool) (*windows.SecurityAttributes, error) {
	if sid == nil || !sid.IsValid() {
		return nil, ErrPeer
	}
	server, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		return nil, err
	}
	client := sid.String()
	if control {
		client = "BA"
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;" + server.String() + ")(A;;0x00100083;;;" + client + ")")
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

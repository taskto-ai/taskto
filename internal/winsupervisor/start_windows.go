package winsupervisor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winpipe"
	"taskto.ai/taskto/internal/winsec"
)

func security(person, gate *windows.SID) (*windows.SecurityAttributes, *windows.SecurityAttributes, error) {
	if person == nil || gate == nil || !person.IsValid() || !gate.IsValid() || gate.Equals(person) || person.IsWellKnown(windows.WinLocalSystemSid) || gate.IsWellKnown(windows.WinLocalSystemSid) {
		return nil, nil, ErrSession
	}
	base := "D:P(A;;GA;;;SY)(A;;0x00100000;;;OW)(A;;0x00100000;;;" + person.String() + ")"
	attrs := func(s string) (*windows.SecurityAttributes, error) {
		sd, err := windows.SecurityDescriptorFromString(s)
		if err != nil {
			return nil, err
		}
		return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
	}
	process, err := attrs(base + "(A;;0x00101000;;;" + gate.String() + ")")
	if err != nil {
		return nil, nil, err
	}
	thread, err := attrs(base)
	return process, thread, err
}

func protectedToken(source windows.Token, thread *windows.SecurityAttributes) (windows.Token, error) {
	var token windows.Token
	access := uint32(windows.TOKEN_QUERY | windows.TOKEN_DUPLICATE | windows.TOKEN_ASSIGN_PRIMARY | windows.TOKEN_ADJUST_DEFAULT)
	if err := windows.DuplicateTokenEx(source, access, nil, windows.SecurityImpersonation, windows.TokenPrimary, &token); err != nil {
		return 0, err
	}
	acl, _, err := thread.SecurityDescriptor.DACL()
	if err == nil && acl != nil {
		err = windows.SetTokenInformation(token, windows.TokenDefaultDacl, (*byte)(unsafe.Pointer(&acl)), uint32(unsafe.Sizeof(acl)))
		runtime.KeepAlive(thread)
		if err == nil {
			return token, nil
		}
	}
	_ = token.Close()
	return 0, ErrSession
}

func suspended(source windows.Token, person, gate *windows.SID, program string, args []string, desktop string, job windows.Handle) (windows.ProcessInformation, error) {
	var pi windows.ProcessInformation
	proc, thread, err := security(person, gate)
	if err != nil {
		return pi, err
	}
	token, err := protectedToken(source, thread)
	if err != nil {
		return pi, err
	}
	defer token.Close()
	root, err := windows.GetWindowsDirectory()
	if err != nil {
		return pi, err
	}
	env, err := windows.UTF16FromString("SystemRoot=" + root)
	if err != nil {
		return pi, err
	}
	env = append(env, 0)
	line, err := windows.UTF16FromString(windows.ComposeCommandLine(append([]string{program}, args...)))
	if err != nil || len(line) > 32767 {
		return pi, ErrSession
	}
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	if desktop != "" {
		si.Desktop = windows.StringToUTF16Ptr(desktop)
	}
	flags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_UNICODE_ENVIRONMENT | windows.DETACHED_PROCESS)
	if job != 0 {
		attrs, err := windows.NewProcThreadAttributeList(1)
		if err != nil {
			return pi, err
		}
		defer attrs.Delete()
		const jobList = 0x0002000d
		if err := attrs.Update(jobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
			return pi, err
		}
		si.ProcThreadAttributeList = attrs.List()
		si.Cb = uint32(unsafe.Sizeof(si))
		flags |= windows.EXTENDED_STARTUPINFO_PRESENT
	}
	err = windows.CreateProcessAsUser(token, windows.StringToUTF16Ptr(program), &line[0], proc, thread, false, flags, &env[0], windows.StringToUTF16Ptr(filepath.Dir(program)), &si.StartupInfo, &pi)
	return pi, err
}

func installedProgram() (string, error) {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "taskto", "node", "taskto.exe"), nil
}

func stopProcess(pi windows.ProcessInformation) {
	_ = windows.TerminateProcess(pi.Process, 1)
	_, _ = windows.WaitForSingleObject(pi.Process, 5000)
	_ = windows.CloseHandle(pi.Thread)
	_ = windows.CloseHandle(pi.Process)
}

func trustedProgram() (string, *os.File, error) {
	system, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil || !system.IsWellKnown(windows.WinLocalSystemSid) {
		return "", nil, ErrSession
	}
	program, err := installedProgram()
	if err != nil {
		return "", nil, err
	}
	dir := filepath.Dir(program)
	for p := dir; filepath.Dir(p) != p; p = filepath.Dir(p) {
		if err := winsec.CheckOwnedDir(p, system); err != nil {
			return "", nil, err
		}
	}
	file, err := winsec.OpenOwned(dir, filepath.Base(program), system)
	if err != nil {
		return "", nil, err
	}
	return program, file, nil
}

func RunNode(ctx context.Context, session Session, person *windows.SID, gate winpipe.Identity, name string, publish func(context.Context, winpipe.Identity) error) error {
	if !winpipe.ValidName(name) || publish == nil {
		return ErrSession
	}
	current, err := logon(session.Token, person, session.ID)
	if err != nil || !current.same(session) {
		return ErrSession
	}
	program, file, err := trustedProgram()
	if err != nil {
		return err
	}
	defer file.Close()
	previous, err := markBoot()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	job, err := newKillJob()
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(job) }()
	pi, err := suspended(session.Token, person, gate.SID, program, []string{"node", "run", "--pipe", name, "--previous", previous}, `winsta0\default`, job)
	if err != nil {
		return err
	}
	defer stopProcess(pi)
	id, err := winpipe.Describe(pi.Process, session.Token)
	if err != nil {
		return err
	}
	launch, err := winpipe.PublishLaunch(name, previous, id, gate)
	if err != nil {
		return err
	}
	defer launch.Close()
	if err := publish(ctx, id); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	count, err := windows.ResumeThread(pi.Thread)
	if err != nil || count != 1 {
		return errors.Join(ErrSession, err)
	}
	probe := func() byte { return ProbeNodeAccess(session.Token, pi.ProcessId) }
	health.probe.Store(&probe)
	health.node.Store(true)
	emit(EventNodeStarted)
	defer func() {
		health.node.Store(false)
		health.probe.Store(nil)
		emit(EventNodeEnded)
	}()
	for ctx.Err() == nil {
		state, err := windows.WaitForSingleObject(pi.Process, 250)
		if err != nil {
			return err
		}
		if state != uint32(windows.WAIT_TIMEOUT) {
			return ErrSession
		}
	}
	return ctx.Err()
}

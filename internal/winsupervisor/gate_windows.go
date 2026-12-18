package winsupervisor

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winpipe"
)

const gateReadyWithin = 30 * time.Second

type gateHandles struct {
	Request, Reply, Ready, Boot windows.Handle
}

func (h gateHandles) args() []string {
	number := func(v windows.Handle) string { return strconv.FormatUint(uint64(v), 10) }
	return []string{"--request", number(h.Request), "--reply", number(h.Reply), "--ready", number(h.Ready), "--boot", number(h.Boot)}
}

type Gate struct {
	ID      winpipe.Identity
	process windows.Handle
	job     windows.Handle
	Request *os.File
	Reply   *os.File
	ready   *os.File
	boot    *os.File
	exited  chan struct{}
	once    sync.Once
}

func newKillJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func inheritablePipe(childReads bool) (*os.File, windows.Handle, error) {
	var read, write windows.Handle
	if err := windows.CreatePipe(&read, &write, nil, 0); err != nil {
		return nil, 0, err
	}
	keep, give := write, read
	if !childReads {
		keep, give = read, write
	}
	var inherited windows.Handle
	self := windows.CurrentProcess()
	err := windows.DuplicateHandle(self, give, self, &inherited, 0, true, windows.DUPLICATE_SAME_ACCESS)
	_ = windows.CloseHandle(give)
	if err != nil {
		_ = windows.CloseHandle(keep)
		return nil, 0, err
	}
	return os.NewFile(uintptr(keep), "pipe"), inherited, nil
}

func gateSecurity(person, gate *windows.SID) (*windows.SecurityAttributes, error) {
	if person == nil || gate == nil || !person.IsValid() || !gate.IsValid() || gate.Equals(person) {
		return nil, ErrSession
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;" + gate.String() + ")(A;;0x00101000;;;" + person.String() + ")")
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

func plainEnvironment() ([]uint16, error) {
	root, err := windows.GetWindowsDirectory()
	if err != nil {
		return nil, err
	}
	env, err := windows.UTF16FromString("SystemRoot=" + root)
	if err != nil {
		return nil, err
	}
	return append(env, 0), nil
}

func startGate(token windows.Token, person, gate *windows.SID, program, name string, extra func(gateHandles) []string) (*Gate, error) {
	g, thread, err := prepareGate(token, person, gate, program, extra)
	if err != nil {
		return nil, err
	}
	count, err := windows.ResumeThread(thread)
	_ = windows.CloseHandle(thread)
	if err != nil || count != 1 {
		g.Stop()
		return nil, errors.Join(ErrSession, err)
	}
	if err := winpipe.WriteName(g.boot, name); err != nil {
		g.Stop()
		return nil, err
	}
	return g, nil
}

func prepareGate(token windows.Token, person, gate *windows.SID, program string, extra func(gateHandles) []string) (*Gate, windows.Handle, error) {
	proc, err := gateSecurity(person, gate)
	if err != nil {
		return nil, 0, err
	}
	env, err := plainEnvironment()
	if err != nil {
		return nil, 0, err
	}
	g := &Gate{exited: make(chan struct{})}
	var inherited []windows.Handle
	closeInherited := func() {
		for _, h := range inherited {
			_ = windows.CloseHandle(h)
		}
	}
	fail := func(err error) (*Gate, windows.Handle, error) {
		closeInherited()
		for _, f := range []*os.File{g.Request, g.Reply, g.ready, g.boot} {
			if f != nil {
				_ = f.Close()
			}
		}
		return nil, 0, err
	}
	var h gateHandles
	for _, p := range []struct {
		parent     **os.File
		child      *windows.Handle
		childReads bool
	}{{&g.Request, &h.Request, true}, {&g.Reply, &h.Reply, false}, {&g.ready, &h.Ready, false}, {&g.boot, &h.Boot, true}} {
		file, child, err := inheritablePipe(p.childReads)
		if err != nil {
			return fail(err)
		}
		*p.parent, *p.child = file, child
		inherited = append(inherited, child)
	}
	job, err := newKillJob()
	if err != nil {
		return fail(err)
	}
	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		_ = windows.CloseHandle(job)
		return fail(err)
	}
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&inherited[0]), uintptr(len(inherited))*unsafe.Sizeof(inherited[0])); err != nil {
		_ = windows.CloseHandle(job)
		return fail(err)
	}
	const jobList = 0x0002000d
	if err := attrs.Update(jobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		_ = windows.CloseHandle(job)
		return fail(err)
	}
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.ProcThreadAttributeList = attrs.List()
	line, err := windows.UTF16FromString(windows.ComposeCommandLine(append([]string{program}, extra(h)...)))
	if err != nil || len(line) > 32767 {
		_ = windows.CloseHandle(job)
		return fail(ErrSession)
	}
	flags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_UNICODE_ENVIRONMENT | windows.DETACHED_PROCESS | windows.EXTENDED_STARTUPINFO_PRESENT)
	var pi windows.ProcessInformation
	err = windows.CreateProcessAsUser(token, windows.StringToUTF16Ptr(program), &line[0], proc, nil, true, flags, &env[0], windows.StringToUTF16Ptr(filepath.Dir(program)), &si.StartupInfo, &pi)
	closeInherited()
	if err != nil {
		_ = windows.CloseHandle(job)
		return fail(err)
	}
	g.process, g.job = pi.Process, job
	go g.watch()
	fail = func(err error) (*Gate, windows.Handle, error) {
		_ = windows.CloseHandle(pi.Thread)
		g.Stop()
		return nil, 0, err
	}
	if err := shareProcessToken(pi.Process, person, gate); err != nil {
		return fail(err)
	}
	var query windows.Token
	if err := windows.OpenProcessToken(pi.Process, windows.TOKEN_QUERY, &query); err != nil {
		return fail(err)
	}
	g.ID, err = winpipe.Describe(pi.Process, query)
	_ = query.Close()
	if err != nil {
		return fail(err)
	}
	return g, pi.Thread, nil
}

func (g *Gate) watch() {
	_, _ = windows.WaitForSingleObject(g.process, windows.INFINITE)
	close(g.exited)
}

func (g *Gate) Exited() <-chan struct{} { return g.exited }

func (g *Gate) AwaitReady(ctx context.Context) error {
	done := make(chan error, 1)
	go func() {
		var b [1]byte
		_, err := io.ReadFull(g.ready, b[:])
		if err == nil && b[0] != 1 {
			err = ErrSession
		}
		done <- err
	}()
	timer := time.NewTimer(gateReadyWithin)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-g.exited:
		return ErrSession
	case <-timer.C:
		return ErrSession
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *Gate) Publish(_ context.Context, id winpipe.Identity) error {
	return winpipe.WriteBootstrap(g.boot, id)
}

func (g *Gate) Stop() {
	g.once.Do(func() {
		_ = windows.TerminateProcess(g.process, 1)
		<-g.exited
		_ = windows.CloseHandle(g.job)
		_ = windows.CloseHandle(g.process)
		for _, f := range []*os.File{g.Request, g.Reply, g.ready, g.boot} {
			_ = f.Close()
		}
	})
}

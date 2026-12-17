package nodejobs

import (
	"errors"
	"io"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var errLaunch = errors.New("the command could not be started")

type tree struct {
	process windows.Handle
	job     windows.Handle
	read    *os.File
	copied  chan struct{}
	once    sync.Once
}

func ownCgroup(string) string { return "" }

func reap(string, State) {}

func startCommand(spec Spec, out io.Writer, _ func(Mark) error) (process, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	program := system + `\cmd.exe`
	line, err := windows.UTF16FromString(`"` + program + `" /d /s /c "` + spec.Command + `"`)
	if err != nil || len(line) > 32767 {
		return nil, errLaunch
	}
	env, err := environmentBlock(spec.Env)
	if err != nil {
		return nil, err
	}
	job, err := newJob()
	if err != nil {
		return nil, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	nul, err := os.Open(os.DevNull)
	if err != nil {
		_ = read.Close()
		_ = write.Close()
		_ = windows.CloseHandle(job)
		return nil, err
	}
	defer func() { _ = nul.Close() }()
	defer func() { _ = write.Close() }()
	proc, err := createInJob(program, line, env, spec.Dir, job, nul, write)
	if err != nil {
		_ = read.Close()
		_ = windows.CloseHandle(job)
		return nil, err
	}
	t := &tree{process: proc, job: job, read: read, copied: make(chan struct{})}
	go func() {
		defer close(t.copied)
		_, _ = io.Copy(out, read)
	}()
	return t, nil
}

func newJob() (windows.Handle, error) {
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

func environmentBlock(env []string) (*uint16, error) {
	sorted := append([]string(nil), env...)
	sort.Slice(sorted, func(i, j int) bool { return strings.ToUpper(sorted[i]) < strings.ToUpper(sorted[j]) })
	var block []uint16
	for _, kv := range sorted {
		u, err := windows.UTF16FromString(kv)
		if err != nil {
			return nil, err
		}
		block = append(block, u...)
	}
	block = append(block, 0)
	if len(block) == 1 {
		block = append(block, 0)
	}
	return &block[0], nil
}

func createInJob(program string, line []uint16, env *uint16, dir string, job windows.Handle, stdin, stdout *os.File) (windows.Handle, error) {
	files := []*os.File{stdin, stdout}
	handles := make([]windows.Handle, len(files))
	current := windows.CurrentProcess()
	for i, f := range files {
		if err := windows.DuplicateHandle(current, windows.Handle(f.Fd()), current, &handles[i], 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return 0, err
		}
		defer func() { _ = windows.CloseHandle(handles[i]) }()
	}
	runtime.KeepAlive(files)
	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return 0, err
	}
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), uintptr(len(handles))*unsafe.Sizeof(handles[0])); err != nil {
		return 0, err
	}
	const jobList = 0x0002000d
	if err := attrs.Update(jobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return 0, err
	}
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.ProcThreadAttributeList = attrs.List()
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = handles[0], handles[1], handles[1]
	dirPtr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	programPtr, err := windows.UTF16PtrFromString(program)
	if err != nil {
		return 0, err
	}
	flags := uint32(windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_UNICODE_ENVIRONMENT | windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_NO_WINDOW)
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(programPtr, &line[0], nil, nil, true, flags, env, dirPtr, &si.StartupInfo, &pi); err != nil {
		return 0, err
	}
	_ = windows.CloseHandle(pi.Thread)
	return pi.Process, nil
}

func (t *tree) Wait() (int, bool) {
	defer t.closeProcess()
	if event, err := windows.WaitForSingleObject(t.process, windows.INFINITE); err != nil || event != windows.WAIT_OBJECT_0 {
		return 0, false
	}
	var code uint32
	if err := windows.GetExitCodeProcess(t.process, &code); err != nil {
		return 0, false
	}
	return int(int32(code)), true
}

func (t *tree) closeProcess() {
	t.once.Do(func() { _ = windows.CloseHandle(t.process) })
}

func (t *tree) Terminate() { _ = windows.TerminateJobObject(t.job, 1) }

func (t *tree) Kill() { _ = windows.TerminateJobObject(t.job, 1) }

func (t *tree) Cleanup() {
	_ = windows.TerminateJobObject(t.job, 1)
	select {
	case <-t.copied:
	case <-time.After(2 * time.Second):
	}
	_ = t.read.Close()
	_ = windows.CloseHandle(t.job)
}

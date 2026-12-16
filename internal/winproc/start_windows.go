package winproc

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsec"
)

type Command struct {
	Environment
	Dir         string
	Args        []string
	Limits      Limits
	Stdio       [3]*os.File
	ChromePipes [2]*os.File
}

func restricted(token windows.Token) (windows.Token, error) {
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return 0, err
	}
	disable := windows.SIDAndAttributes{Sid: admin}
	var child windows.Token
	const disableMaxPrivilege = 1
	proc := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")
	ok, _, err := proc.Call(uintptr(token), disableMaxPrivilege, 1, uintptr(unsafe.Pointer(&disable)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&child)))
	if ok == 0 {
		return 0, err
	}
	return child, nil
}

func (c Command) Start() (tree *Tree, err error) {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_IMPERSONATE|windows.TOKEN_ASSIGN_PRIMARY, &token); err != nil {
		return nil, err
	}
	defer token.Close()
	var elevation [4]byte
	var n uint32
	if windows.GetTokenInformation(token, windows.TokenElevation, &elevation[0], 4, &n) != nil || n != 4 || elevation != [4]byte{} {
		return nil, ErrLaunch
	}
	return c.start(token)
}

func (c Command) start(token windows.Token) (*Tree, error) {
	browser := c.ChromePipes[0] != nil
	if browser != (c.ChromePipes[1] != nil) || browser != (c.ConfigKey == "") || !localPath(c.Dir) {
		return nil, ErrLaunch
	}
	owner, err := winsec.UserSID(token)
	if err != nil {
		return nil, err
	}
	if err := (winsec.Private{Owner: owner}).CheckDir(c.Temp); err != nil {
		return nil, err
	}
	env, err := c.build(token)
	if err != nil {
		return nil, err
	}
	if !browser {
		token, err = restricted(token)
		if err != nil {
			return nil, err
		}
		defer token.Close()
	}
	job, err := newJob(c.Limits, browser)
	if err != nil {
		return nil, err
	}
	var tree *Tree
	err = winsec.WithProgram(c.Program, owner, func() error {
		var err error
		tree, err = c.launch(token, env, job, browser)
		return err
	})
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	go tree.reap()
	return tree, nil
}

func (c Command) launch(token windows.Token, env []uint16, job windows.Handle, browser bool) (*Tree, error) {
	files := c.Stdio[:]
	if browser {
		files = append(files, c.ChromePipes[:]...)
	}
	handles := make([]windows.Handle, len(files))
	current := windows.CurrentProcess()
	for i, f := range files {
		if f == nil {
			return nil, ErrLaunch
		}
		if err := windows.DuplicateHandle(current, windows.Handle(f.Fd()), current, &handles[i], 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return nil, err
		}
		defer closeHandle(handles[i])
	}
	runtime.KeepAlive(files)
	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return nil, err
	}
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), uintptr(len(handles))*unsafe.Sizeof(handles[0])); err != nil {
		return nil, err
	}
	const jobList = 0x0002000d
	if err := attrs.Update(jobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return nil, err
	}
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.ProcThreadAttributeList = attrs.List()
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = handles[0], handles[1], handles[2]
	args := append([]string{c.Program}, c.Args...)
	if browser {
		for _, arg := range c.Args {
			if strings.Contains(strings.ToLower(arg), "remote-debugging") {
				return nil, ErrLaunch
			}
		}
		args = append(args, "--remote-debugging-pipe", "--remote-debugging-io-pipes="+strconv.FormatUint(uint64(handles[3]), 10)+","+strconv.FormatUint(uint64(handles[4]), 10))
	}
	line, err := windows.UTF16FromString(windows.ComposeCommandLine(args))
	if err != nil || len(line) > 32767 {
		return nil, ErrLaunch
	}
	flags := uint32(windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_UNICODE_ENVIRONMENT | windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_SUSPENDED)
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(token, windows.StringToUTF16Ptr(c.Program), &line[0], nil, nil, true, flags, &env[0], windows.StringToUTF16Ptr(c.Dir), &si.StartupInfo, &pi); err != nil {
		return nil, err
	}
	defer closeHandle(pi.Thread)
	id, err := Identify(pi.Process, pi.ProcessId)
	if err == nil {
		var count uint32
		count, err = windows.ResumeThread(pi.Thread)
		if err == nil && count != 1 {
			err = ErrLaunch
		}
	}
	if err != nil {
		_ = windows.CloseHandle(pi.Process)
		return nil, err
	}
	return &Tree{process: pi.Process, id: id, job: job, done: make(chan struct{})}, nil
}

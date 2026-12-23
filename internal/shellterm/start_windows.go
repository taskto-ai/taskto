package shellterm

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/ptyio"
	"taskto.ai/taskto/internal/winproc"
	"taskto.ai/taskto/internal/winsec"
)

const (
	jobListAttribute = 0x0002000d
	folderHold       = 5 * time.Second
)

var setConsoleCtrlHandler = kernel32.NewProc("SetConsoleCtrlHandler")

func (Config) checkSystem() error { return nil }

func ordinaryUser() error {
	if privcheck.Ordinary(windows.GetCurrentProcessToken()) != nil || privcheck.CheckUAC() != nil {
		return ErrRoot
	}
	return nil
}

func (c Config) shell() (string, error) {
	if c.Shell == nil {
		return c.Account.Shell, nil
	}
	program, err := c.Shell()
	if err == nil && !cleanPath(program) {
		err = ErrAccount
	}
	return program, err
}

type contained struct {
	cfg      Config
	id       string
	job      windows.Handle
	shell    windows.Handle
	console  *console
	exited   chan struct{}
	released func()
}

func (e *Engine) start(ctx context.Context, id string, dir *os.File, command Command, size ptyio.Size) (*process, error) {
	if command.args() != nil {
		return nil, ErrKind
	}
	if err := e.guard(); err != nil {
		return nil, err
	}
	program, err := e.cfg.shell()
	if err != nil {
		return nil, ErrStart
	}
	folder, release, err := holdFolder(dir)
	if err != nil {
		return nil, ErrFolderGone
	}
	if e.cfg.begin(id) != nil {
		release()
		return nil, ErrStart
	}
	c := &contained{cfg: e.cfg, id: id, exited: make(chan struct{}), released: sync.OnceFunc(release)}
	if err := c.launch(program, folder, size); err != nil {
		c.abandon()
		if errors.Is(err, windows.ERROR_DIRECTORY) {
			return nil, ErrFolderGone
		}
		return nil, ErrStart
	}
	time.AfterFunc(folderHold, c.released)
	go func() {
		defer close(c.exited)
		_, _ = windows.WaitForSingleObject(c.shell, windows.INFINITE)
	}()
	if err := ctx.Err(); err != nil {
		c.end()
		_ = c.console.Close()
		return nil, err
	}
	return &process{screen: c.console, exited: c.exited, end: c.end}, nil
}

func holdFolder(dir *os.File) (string, func(), error) {
	path, err := winsec.FinalPathOf(windows.Handle(dir.Fd()))
	if err != nil {
		return "", nil, err
	}
	return holdPath(path, dir)
}

func holdPath(path string, dir *os.File) (string, func(), error) {
	if len(path) < 7 || path[:4] != `\\?\` || path[5:7] != `:\` {
		return "", nil, ErrFolderGone
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", nil, err
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
	const flags = windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT
	h, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY|windows.FILE_TRAVERSE, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return "", nil, err
	}
	held := os.NewFile(uintptr(h), path)
	want, err := dir.Stat()
	if err == nil {
		var got os.FileInfo
		if got, err = held.Stat(); err == nil && !os.SameFile(got, want) {
			err = ErrFolderGone
		}
	}
	if err != nil {
		_ = held.Close()
		return "", nil, err
	}
	return path[4:], func() { _ = held.Close() }, nil
}

func (c *contained) launch(program, folder string, size ptyio.Size) error {
	var own windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_IMPERSONATE|windows.TOKEN_ASSIGN_PRIMARY, &own); err != nil {
		return err
	}
	defer func() { _ = own.Close() }()
	owner, err := winsec.UserSID(own)
	if err != nil {
		return err
	}
	token, err := winproc.Restricted(own)
	if err != nil {
		return err
	}
	defer func() { _ = token.Close() }()
	env, err := accountEnvironment(token)
	if err != nil {
		return err
	}
	if c.job, err = newJob(c.id, owner); err != nil {
		return err
	}
	if c.console, err = openConsole(owner, size); err != nil {
		return err
	}
	return winsec.WithInstalledProgram(program, func() error {
		c.shell, err = c.create(token, program, folder, env)
		return err
	})
}

func accountEnvironment(token windows.Token) ([]uint16, error) {
	vars, err := token.Environ(false)
	if err != nil {
		return nil, err
	}
	var block []uint16
	for _, v := range vars {
		item, err := windows.UTF16FromString(v)
		if err != nil {
			return nil, err
		}
		block = append(block, item...)
	}
	return append(block, 0, 0), nil
}

func (c *contained) create(token windows.Token, program, folder string, env []uint16) (windows.Handle, error) {
	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return 0, err
	}
	defer attrs.Delete()
	if err := attrs.Update(jobListAttribute, unsafe.Pointer(&c.job), unsafe.Sizeof(c.job)); err != nil {
		return 0, err
	}
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&c.console.handle)), unsafe.Sizeof(c.console.handle)); err != nil {
		return 0, err
	}
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES
	si.ProcThreadAttributeList = attrs.List()
	name, err := windows.UTF16PtrFromString(program)
	if err != nil {
		return 0, err
	}
	line, err := windows.UTF16PtrFromString(commandLine(program))
	if err != nil {
		return 0, err
	}
	dir, err := windows.UTF16PtrFromString(folder)
	if err != nil {
		return 0, err
	}
	if ok, _, err := setConsoleCtrlHandler.Call(0, 0); ok == 0 {
		return 0, err
	}
	var pi windows.ProcessInformation
	const flags = windows.CREATE_UNICODE_ENVIRONMENT | windows.EXTENDED_STARTUPINFO_PRESENT
	if err := windows.CreateProcessAsUser(token, name, line, nil, nil, false, flags, &env[0], dir, &si.StartupInfo, &pi); err != nil {
		return 0, err
	}
	_ = windows.CloseHandle(pi.Thread)
	return pi.Process, nil
}

func (c *contained) abandon() {
	c.released()
	if c.job != 0 {
		_ = windows.CloseHandle(c.job)
	}
	if c.console != nil {
		_ = c.console.Close()
	}
	c.cfg.drop(c.id)
}

func (c *contained) end() bool {
	natural := false
	select {
	case <-c.exited:
		natural = true
	default:
	}
	c.released()
	c.console.hangUp()
	var left error
	if winproc.WaitEmpty(c.job, time.Now().Add(hangupGrace)) != nil {
		left = killJob(c.job)
	}
	_ = windows.CloseHandle(c.job)
	if left != nil {
		slog.Error("shellterm: a terminal's programs could not all be ended")
	} else {
		c.cfg.drop(c.id)
	}
	select {
	case <-c.exited:
		_ = windows.CloseHandle(c.shell)
	case <-time.After(killWait):
	}
	return natural
}

func RunHelper() int { return 2 }

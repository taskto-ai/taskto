package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const agentSuffix = ".exe"

var errAgentExit = errors.New("the agent's program exited with a failure status")

func agentDirs() []string {
	profile, err := windows.KnownFolderPath(windows.FOLDERID_Profile, 0)
	if err != nil {
		return withSearchPath(nil)
	}
	return withSearchPath([]string{filepath.Join(profile, ".local", "bin")})
}

func trustedAgent(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func onlyScript(path string) bool {
	info, err := os.Stat(path + ".cmd")
	return err == nil && info.Mode().IsRegular()
}

func aloneInGroup(cmd *exec.Cmd) { hideConsole(cmd) }

func runOnTerminal(ctx context.Context, a agentProgram, args []string) error {
	var theirIn, ourIn, ourOut, theirOut windows.Handle
	if err := windows.CreatePipe(&theirIn, &ourIn, nil, 0); err != nil {
		return err
	}
	typed := os.NewFile(uintptr(ourIn), "typed")
	defer func() { _ = typed.Close() }()
	if err := windows.CreatePipe(&ourOut, &theirOut, nil, 0); err != nil {
		_ = windows.CloseHandle(theirIn)
		return err
	}
	shown := os.NewFile(uintptr(ourOut), "shown")
	var console windows.Handle
	err := windows.CreatePseudoConsole(windows.Coord{X: 120, Y: 40}, theirIn, theirOut, 0, &console)
	_ = windows.CloseHandle(theirIn)
	_ = windows.CloseHandle(theirOut)
	if err != nil {
		_ = shown.Close()
		return err
	}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		_, _ = io.Copy(io.Discard, shown)
		_ = shown.Close()
	}()
	defer func() {
		windows.ClosePseudoConsole(console)
		<-drained
	}()
	process, err := startOnConsole(console, a, args)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(process) }()
	return waitForAgent(ctx, process)
}

func startOnConsole(console windows.Handle, a agentProgram, args []string) (windows.Handle, error) {
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return 0, err
	}
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&console)), unsafe.Sizeof(console)); err != nil {
		return 0, err
	}
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES
	si.ProcThreadAttributeList = attrs.List()
	program, err := windows.UTF16PtrFromString(a.path)
	if err != nil {
		return 0, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{a.path}, args...)))
	if err != nil {
		return 0, err
	}
	dir, err := windows.UTF16PtrFromString(a.dir)
	if err != nil {
		return 0, err
	}
	env, err := environmentBlock(a.env)
	if err != nil {
		return 0, err
	}
	var started windows.ProcessInformation
	const flags = windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT
	if err := windows.CreateProcess(program, line, nil, nil, false, flags, &env[0], dir, &si.StartupInfo, &started); err != nil {
		return 0, err
	}
	_ = windows.CloseHandle(started.Thread)
	return started.Process, nil
}

func environmentBlock(env []string) ([]uint16, error) {
	var block []uint16
	for _, entry := range env {
		if entry == "" || strings.HasPrefix(entry, "=") {
			continue
		}
		text, err := windows.UTF16FromString(entry)
		if err != nil {
			return nil, err
		}
		block = append(block, text...)
	}
	return append(block, 0, 0), nil
}

func waitForAgent(ctx context.Context, process windows.Handle) error {
	const look, end = 200, 2000
	for {
		event, err := windows.WaitForSingleObject(process, look)
		if err != nil {
			return err
		}
		if event == windows.WAIT_OBJECT_0 {
			break
		}
		if ctx.Err() != nil {
			_ = windows.TerminateProcess(process, 1)
			_, _ = windows.WaitForSingleObject(process, end)
			return ctx.Err()
		}
	}
	var code uint32
	if err := windows.GetExitCodeProcess(process, &code); err != nil {
		return err
	}
	if code != 0 {
		return errAgentExit
	}
	return nil
}

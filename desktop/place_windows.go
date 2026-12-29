package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"taskto.ai/taskto/internal/nodes/update"
)

const (
	uninstallKey  = `Software\Microsoft\Windows\CurrentVersion\Uninstall\ai.taskto.desktop`
	runOnceKey    = `Software\Microsoft\Windows\CurrentVersion\RunOnce`
	runOnceName   = "taskto-desktop-update"
	uninstaller   = "uninstall.exe"
	setupBusy     = 3
	setupRoom     = 256 << 20
	filesFreeWait = 40 * time.Second
	setupWait     = 3 * time.Minute
	fileFreeAgain = 250 * time.Millisecond
)

var (
	installedPrograms = []string{"taskto-desktop.exe", "taskto.exe"}
	installedFiles    = append([]string{"LICENSE.txt", uninstaller}, installedPrograms...)
)

func findPlace(self string, env func(string) string) place {
	local := env("LOCALAPPDATA")
	dir := filepath.Dir(self)
	if local == "" || !strings.EqualFold(dir, filepath.Join(local, "Programs", "taskto-desktop")) {
		return place{}
	}
	if _, err := os.Stat(filepath.Join(dir, uninstaller)); err != nil {
		return place{}
	}
	return place{kind: update.AppSetup, target: dir}
}

var (
	fullDisk    = []error{windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL}
	notPrograms = []error{windows.ERROR_BAD_EXE_FORMAT, windows.ERROR_EXE_MACHINE_TYPE_MISMATCH}
)

type systemPlatform struct{}

func prepareUpdate(_ context.Context, j journal, folder updateFolder) error {
	if err := os.RemoveAll(folder.previous()); err != nil {
		return err
	}
	if err := os.MkdirAll(folder.previous(), 0o700); err != nil {
		return err
	}
	for _, name := range installedFiles {
		if err := copyFile(filepath.Join(j.Target, name), filepath.Join(folder.previous(), name), 0o700); err != nil {
			return fmt.Errorf("%w: %w", reasonDisk, err)
		}
	}
	return nil
}

func waitUntilFree(dir string, within time.Duration) error {
	until := time.Now().Add(within)
	for _, name := range installedPrograms {
		for {
			file, err := os.OpenFile(filepath.Join(dir, name), os.O_RDWR, 0)
			if err == nil {
				_ = file.Close()
				break
			}
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			if time.Now().After(until) {
				return reasonFilesBusy
			}
			time.Sleep(fileFreeAgain)
		}
	}
	return nil
}

func (systemPlatform) replace(j journal, folder updateFolder) error {
	if err := waitUntilFree(j.Target, filesFreeWait); err != nil {
		return err
	}
	if err := setValue(runOnceKey, runOnceName, `"`+folder.helper()+`" -apply-update`); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), setupWait)
	defer cancel()
	err := exec.CommandContext(ctx, folder.pack(j.Kind), "/S").Run()
	if failure, ok := errors.AsType[*exec.ExitError](err); ok && failure.ExitCode() == setupBusy {
		return reasonFilesBusy
	}
	if err != nil && lacksRoom(j.Target, setupRoom) {
		return errors.Join(reasonDisk, err)
	}
	if err != nil {
		return err
	}
	for _, name := range installedPrograms {
		if err := saysVersion(context.Background(), filepath.Join(j.Target, name), j.To); err != nil {
			return err
		}
	}
	return nil
}

func (systemPlatform) restore(j journal, folder updateFolder) error {
	if j.Phase == phasePrepared {
		return nil
	}
	if err := waitUntilFree(j.Target, filesFreeWait); err != nil {
		log.Printf("update: %v", err)
	}
	if err := os.MkdirAll(j.Target, 0o700); err != nil {
		return err
	}
	for _, name := range installedFiles {
		from, to := filepath.Join(folder.previous(), name), filepath.Join(j.Target, name)
		if same, err := sameFile(from, to); err == nil && same {
			continue
		}
		if err := putInPlace(from, to, 0o755); err != nil {
			return err
		}
	}
	return setValue(uninstallKey, "DisplayVersion", j.From)
}

func lacksRoom(dir string, needed uint64) bool {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return false
	}
	var free uint64
	return windows.GetDiskFreeSpaceEx(path, &free, nil, nil) == nil && free < needed
}

func setValue(path, name, value string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	return errors.Join(key.SetStringValue(name, value), key.Close())
}

func (systemPlatform) launch(j journal, output io.Writer) (launched, error) {
	cmd := exec.CommandContext(context.Background(), filepath.Join(j.Target, installedPrograms[0]))
	cmd.Stdout, cmd.Stderr, cmd.Dir = output, output, j.Target
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return launched{}, err
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = cmd.Wait()
	}()
	return launched{ended: ended, end: func() {
		_ = cmd.Process.Kill()
		select {
		case <-ended:
		case <-time.After(outputWait):
		}
	}}, nil
}

func startCommand(_ place, self string) (string, []string) { return self, nil }

func (systemPlatform) settled(journal, updateFolder) { forgetNextSignIn() }

func (systemPlatform) left() { forgetNextSignIn() }

func forgetNextSignIn() {
	key, err := registry.OpenKey(registry.CURRENT_USER, runOnceKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer key.Close()
	_ = key.DeleteValue(runOnceName)
}

func detach(cmd *exec.Cmd) {
	flags := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP)
	if mayLeaveJob() {
		flags |= windows.CREATE_BREAKAWAY_FROM_JOB
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
}

func mayLeaveJob() bool {
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	err := windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)), nil)
	return err == nil && limits.BasicLimitInformation.LimitFlags&windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK != 0
}

func startDetached(cmd *exec.Cmd) error { return cmd.Start() }

func helperProgram(folder updateFolder) (string, error) { return copyOfSelf(folder) }

func cleanEnvironment(env []string) []string { return env }

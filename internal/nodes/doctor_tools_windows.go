package nodes

import (
	"errors"
	"path/filepath"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/winsec"
)

var (
	errNoGit     = errors.New("Git for Windows was not found")
	errNoDisplay = errors.New("this session has no window station")
)

func WindowsDisplayFound() error {
	if !browser.WindowsDisplay() {
		return errNoDisplay
	}
	return nil
}

func WindowsChromeFound() error {
	_, err := browser.WindowsChrome("")
	return err
}

func GitForWindows() error {
	sid, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		return errNoGit
	}
	var roots []string
	for _, folder := range []struct {
		id   *windows.KNOWNFOLDERID
		tail []string
	}{
		{windows.FOLDERID_ProgramFiles, []string{"Git"}},
		{windows.FOLDERID_ProgramFilesX86, []string{"Git"}},
		{windows.FOLDERID_LocalAppData, []string{"Programs", "Git"}},
	} {
		if dir, err := windows.KnownFolderPath(folder.id, 0); err == nil {
			roots = append(roots, filepath.Join(append([]string{dir}, folder.tail...)...))
		}
	}
	return gitIn(roots, func(path string) error {
		return winsec.WithProgram(path, sid, func() error { return nil })
	})
}

func gitIn(roots []string, trusted func(string) error) error {
	for _, root := range roots {
		if trusted(filepath.Join(root, "cmd", "git.exe")) == nil && trusted(filepath.Join(root, "bin", "bash.exe")) == nil {
			return nil
		}
	}
	return errNoGit
}

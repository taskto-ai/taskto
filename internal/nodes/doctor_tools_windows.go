package nodes

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/winsec"
)

var (
	errNoGit     = errors.New("no Git for Windows was found")
	errNoDisplay = errors.New("this session has no window station")
)

func WindowsDisplayFound() error {
	if !browser.WindowsDisplay() {
		return errNoDisplay
	}
	return nil
}

func WindowsChromeFound() error { return chromeAt("") }

func chromeAt(set string) error {
	_, err := browser.WindowsChrome(set)
	return err
}

func (i userInstaller) chromeFound() error {
	settings, err := LoadNodeSettings(i.state)
	if err != nil {
		return chromeAt("")
	}
	return chromeAt(settings.Browser.Chrome)
}

func (i userInstaller) notInstalled() bool {
	_, pointer := i.state.readPointer()
	_, launcher := os.Lstat(i.launcherPath())
	_, entry := i.entry.get()
	return notThere(pointer) && notThere(launcher) && errors.Is(entry, registry.ErrNotExist)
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

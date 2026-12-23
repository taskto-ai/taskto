package shellterm

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsec"
)

const DefaultShell = "powershell"

var Shells = []string{DefaultShell, "pwsh", "cmd"}

func ShellProgram(name string) (string, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", ErrAccount
	}
	var path string
	switch name {
	case DefaultShell:
		path = filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	case "cmd":
		path = filepath.Join(system, "cmd.exe")
	case "pwsh":
		programs, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
		if err != nil {
			return "", ErrAccount
		}
		path = filepath.Join(programs, "PowerShell", "7", "pwsh.exe")
	default:
		return "", ErrAccount
	}
	if winsec.WithInstalledProgram(path, func() error { return nil }) != nil {
		return "", ErrAccount
	}
	return path, nil
}

func commandLine(program string) string {
	line := `"` + program + `"`
	switch filepath.Base(program) {
	case "powershell.exe", "pwsh.exe":
		line += " -NoLogo"
	}
	return line
}

func LookupAccount(context.Context) (Account, error) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return Account{}, ErrAccount
	}
	name, _, _, err := user.User.Sid.LookupAccount("")
	if err != nil {
		return Account{}, ErrAccount
	}
	home, err := token.GetUserProfileDirectory()
	if err != nil {
		return Account{}, ErrAccount
	}
	shell, err := ShellProgram(DefaultShell)
	if err != nil {
		return Account{}, err
	}
	a := Account{Name: name, Home: home, Shell: shell}
	if !a.valid() {
		return Account{}, ErrAccount
	}
	return a, nil
}

func ownedBySelf(root *os.Root, _ fs.FileInfo) bool {
	owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		return false
	}
	return winsec.WaitShared(func() error {
		_, err := winsec.Profile(root.Name(), owner)
		return err
	}) == nil
}

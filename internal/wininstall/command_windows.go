package wininstall

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsec"
)

func Present() (bool, error) {
	data, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return false, ErrState
	}
	_, err = os.Lstat(filepath.Join(data, "taskto", "node"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, ErrState
	}
	return true, nil
}

func InstalledPerson() (*windows.SID, error) {
	r, err := Machine()
	if err != nil {
		return nil, err
	}
	i, a, err := r.Read()
	if err != nil || (i.Phase != "prepared" && i.Phase != "done") || !a.valid() {
		return nil, ErrState
	}
	sid, err := windows.StringToSid(a.Person.SID)
	if err != nil {
		return nil, ErrState
	}
	return sid, nil
}

func UpdateLocal(ctx context.Context, replacement string) error {
	r, err := Machine()
	if err != nil {
		return err
	}
	return Update(ctx, r, installedVersion, replacement)
}

func installedVersion(a Accounts) (string, error) {
	if err := localGate().verify(a.GateSID, false); err != nil {
		return "", err
	}
	path, err := programPath()
	if err != nil {
		return "", ErrState
	}
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return "", ErrState
	}
	dir := filepath.Dir(path)
	if err := checkOwnedAncestors(dir, admin); err != nil {
		return "", ErrConflict
	}
	file, err := winsec.OpenOwned(dir, filepath.Base(path), admin)
	if err != nil {
		return "", ErrState
	}
	_ = file.Close()
	root, err := windows.GetWindowsDirectory()
	if err != nil {
		return "", ErrState
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, path, "-version")
	command.Dir = dir
	command.Env = []string{"SystemRoot=" + root}
	out, err := command.Output()
	if err != nil {
		return "", ErrState
	}
	return strings.TrimSpace(string(out)), nil
}

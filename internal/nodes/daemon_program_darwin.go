package nodes

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

var errProgramChanged = errors.New("the copy of the program is not the one the install recorded, and it was left as it is")

var errProgramFile = errors.New("the copy of the program is not a regular file of root's with the expected mode")

type programReplacedError struct{ err error }

func (e *programReplacedError) Error() string {
	return "the installed program was replaced and could not be verified: " + e.err.Error()
}

func (e *programReplacedError) Unwrap() error { return e.err }

type stagedProgram struct {
	name   string
	cdhash string
	digest string
}

func (r daemonRecord) ownedPrograms() []string {
	var owned []string
	for _, digest := range []string{r.Program, r.UpdatingProgram} {
		if digest != "" {
			owned = append(owned, digest)
		}
	}
	return owned
}

func (p daemonPaths) stagedPath(s stagedProgram) string {
	return filepath.Join(canonicalInstallPath(p.copyDir), s.name)
}

func checkProgramFile(path string) error {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != installOwnerUID || st.Mode&07777 != programMode || st.Nlink != 1 {
		return errProgramFile
	}
	return checkPathACL(path)
}

func (p daemonPaths) stageProgram(codesign toolFunc, src *os.File) (stagedProgram, error) {
	info, err := src.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return stagedProgram{}, errors.New("the running program is not a regular file")
	}
	if err = ensureInstallDirectory(p.copyDir); err != nil {
		return stagedProgram{}, err
	}
	dirFD, err := openRootDirectory(p.copyDir)
	if err != nil {
		return stagedProgram{}, err
	}
	defer func() { _ = unix.Close(dirFD) }()
	var random [8]byte
	if _, err = rand.Read(random[:]); err != nil {
		return stagedProgram{}, err
	}
	staged := stagedProgram{name: stageNamePrefix + hex.EncodeToString(random[:])}
	fd, err := unix.Openat(dirFD, staged.name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return stagedProgram{}, err
	}
	file := os.NewFile(uintptr(fd), staged.name)
	err = unix.Fchown(fd, int(installOwnerUID), int(installOwnerGID))
	if err == nil {
		_, err = io.Copy(file, src)
	}
	if err == nil {
		err = unix.Fchmod(fd, programMode)
	}
	if err == nil {
		err = fullSync(fd)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		staged.cdhash, err = p.hardenStaged(codesign, staged)
	}
	if err == nil {
		err = p.syncStaged(staged)
	}
	if err == nil {
		staged.digest, err = p.stagedDigest(staged)
	}
	if err != nil {
		_ = unix.Unlinkat(dirFD, staged.name, 0)
		return stagedProgram{}, err
	}
	return staged, nil
}

func (p daemonPaths) hardenStaged(codesign toolFunc, staged stagedProgram) (string, error) {
	path := p.stagedPath(staged)
	cdhash, err := ensureHardenedProgram(codesign, path)
	if err != nil {
		return "", err
	}
	if err = p.releaseStagedQuarantine(staged); err != nil {
		return "", err
	}
	if err = checkProgramFile(path); err != nil {
		return "", err
	}
	return cdhash, nil
}

var syncStagedFile = fullSync

func (p daemonPaths) syncStaged(staged stagedProgram) error {
	dirFD, err := openRootDirectory(p.copyDir)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(dirFD) }()
	fd, err := unix.Openat(dirFD, staged.name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	return syncStagedFile(fd)
}

func (p daemonPaths) stagedDigest(staged stagedProgram) (string, error) {
	digest, found, err := fileDigest(p.copyDir, staged.name)
	if err == nil && !found {
		err = unix.ENOENT
	}
	return digest, err
}

func (p daemonPaths) releaseStagedQuarantine(staged stagedProgram) error {
	dirFD, err := openRootDirectory(p.copyDir)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(dirFD) }()
	fd, err := unix.Openat(dirFD, staged.name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	copied := os.NewFile(uintptr(fd), staged.name)
	err = releaseQuarantine(copied)
	if closeErr := copied.Close(); err == nil {
		err = closeErr
	}
	return err
}

func (p daemonPaths) commitProgram(codesign toolFunc, staged stagedProgram, owned []string) error {
	dirFD, err := openRootDirectory(p.copyDir)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(dirFD) }()
	have, found, err := fileDigest(p.copyDir, filepath.Base(p.program))
	if err != nil {
		return err
	}
	if found && !slices.Contains(owned, have) {
		return errUnrecorded
	}
	if err = publishRootFile(dirFD, staged.name, filepath.Base(p.program), found); errors.Is(err, unix.EEXIST) {
		return errUnrecorded
	} else if err != nil {
		return err
	}
	if err = p.verifyReplaced(codesign, dirFD, staged); err != nil {
		return &programReplacedError{err}
	}
	return nil
}

func (p daemonPaths) verifyReplaced(codesign toolFunc, dirFD int, staged stagedProgram) error {
	if err := fullSync(dirFD); err != nil {
		return err
	}
	final := canonicalInstallPath(p.program)
	sig, err := inspectProgram(codesign, final)
	if err != nil {
		return err
	}
	if sig.cdhash != staged.cdhash {
		return errProgramSignature
	}
	if err = sig.check(); err != nil {
		return err
	}
	return checkProgramFile(final)
}

func (p daemonPaths) installedCDHash(codesign toolFunc) (string, error) {
	final := canonicalInstallPath(p.program)
	sig, err := inspectProgram(codesign, final)
	if err != nil {
		return "", err
	}
	if err = sig.check(); err != nil {
		return "", err
	}
	if err = checkProgramFile(final); err != nil {
		return "", err
	}
	return sig.cdhash, nil
}

func (p daemonPaths) discardProgram(staged stagedProgram) {
	dirFD, err := openRootDirectory(p.copyDir)
	if err != nil {
		return
	}
	_ = unix.Unlinkat(dirFD, staged.name, 0)
	_ = unix.Close(dirFD)
}

func (p daemonPaths) removeProgram(r daemonRecord) error {
	dirFD, err := openRootDirectory(p.copyDir)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	names, listErr := func() ([]string, error) {
		dir := os.NewFile(uintptr(dirFD), "libexec")
		defer func() { _ = dir.Close() }()
		return dir.Readdirnames(-1)
	}()
	if listErr != nil {
		return listErr
	}
	for _, name := range names {
		if strings.HasPrefix(name, stageNamePrefix) {
			if _, err = removeRootFile(p.copyDir, name); err != nil {
				return err
			}
		}
	}
	return p.removeRecordedProgram(r)
}

func (p daemonPaths) installedProgramDigest() (string, bool, error) {
	return fileDigest(p.copyDir, filepath.Base(p.program))
}

func (p daemonPaths) removeRecordedProgram(r daemonRecord) error {
	name := filepath.Base(p.program)
	have, found, err := fileDigest(p.copyDir, name)
	if err != nil || !found {
		return err
	}
	if !slices.Contains(r.ownedPrograms(), have) {
		return errProgramChanged
	}
	_, err = removeRootFile(p.copyDir, name)
	return err
}

func (p daemonPaths) prepareState() error {
	if !strings.HasSuffix(p.state, ".noindex") {
		return errors.New("the gate's state directory must carry the .noindex suffix that keeps Spotlight out")
	}
	if err := provisionInstallerGateStateAt(p.metadata(), p.state); err != nil {
		return err
	}
	fd, err := openDirectoryNoLinks(p.state)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	if err = excludeFromBackup(fd); err != nil {
		return err
	}
	if err = checkBackupExclusion(fd); err != nil {
		return err
	}
	return fullSync(fd)
}

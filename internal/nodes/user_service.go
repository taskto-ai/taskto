//go:build linux || darwin

package nodes

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/nodes/update"
)

const (
	userProgramName = "taskto"
	installLockName = "install.lock"
)

var (
	errUserNeedsTerminal = errors.New("this needs a terminal")
	errUserRoot          = errors.New("this runs as yourself, not as root or with sudo: the protected install is the one that needs sudo")
	errUserCopyChanged   = errors.New("the copy of the program differs from the program that was copied")
	errUserNoSystemd     = errors.New("this computer does not run systemd: run taskto node install --no-service, then taskto node serve yourself or under your own supervisor")
	errUserOldMacOS      = errors.New("this needs macOS 13 or later on Apple silicon")
)

type userStep struct {
	name string
	run  func() error
}

func runUserSteps(steps []userStep) error {
	for _, step := range steps {
		if err := step.run(); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
	}
	return nil
}

type serviceFacts struct {
	loaded        bool
	active        bool
	disabled      bool
	dropIn        bool
	lingerApplies bool
	lingerOn      bool
}

type serviceBackend interface {
	programSteps() []nodeStateStep
	programPrune() int
	unitSteps() []nodeStateStep
	unitName() string
	unit(program string) []byte
	ready() error
	prepare(state *os.Root) error
	start(out io.Writer) error
	stop() error
	reload() error
	inspect() serviceFacts
}

type userServiceHost struct {
	euid       func() int
	terminal   func() bool
	privileges func() error
	marker     string
	home       string
	backend    serviceBackend
	openState  func() (*NodeState, error)
	program    func() (*os.File, error)
	out        io.Writer
}

func (h userServiceHost) programPath() string {
	parts := []string{h.home}
	for _, step := range h.backend.programSteps() {
		parts = append(parts, step.name)
	}
	return filepath.Join(append(parts, userProgramName)...)
}

func descendSteps(home *os.Root, steps []nodeStateStep, create bool) (*os.Root, error) {
	held, err := home.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for _, step := range steps {
		if !create {
			if _, err = held.Lstat(step.name); err != nil {
				_ = held.Close()
				return nil, err
			}
		}
		next, err := descendHeld(held, step.name, step.check)
		_ = held.Close()
		if err != nil {
			return nil, err
		}
		held = next
	}
	return held, nil
}

func (h userServiceHost) openSteps(steps []nodeStateStep, create bool) (*os.Root, error) {
	home, err := os.OpenRoot(h.home)
	if err != nil {
		return nil, err
	}
	defer func() { _ = home.Close() }()
	return descendSteps(home, steps, create)
}

func syncRoot(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return fullSync(int(dir.Fd()))
}

func replaceFile(root *os.Root, name string, mode os.FileMode, src io.Reader, verify func(temp string, sum []byte) error) error {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	temp := ".new-" + hex.EncodeToString(random[:])
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(file, hash), src)
	if err == nil {
		err = file.Chmod(mode)
	}
	if err == nil {
		err = fullSync(int(file.Fd()))
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil && verify != nil {
		err = verify(temp, hash.Sum(nil))
	}
	if err == nil {
		err = root.Rename(temp, name)
	}
	if err != nil {
		_ = root.Remove(temp)
		return err
	}
	return syncRoot(root)
}

func verifyProgramCopy(root *os.Root) func(string, []byte) error {
	return func(temp string, want []byte) error {
		file, err := root.Open(temp)
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		hash := sha256.New()
		if _, err = io.Copy(hash, file); err != nil {
			return err
		}
		if !bytes.Equal(hash.Sum(nil), want) {
			return errUserCopyChanged
		}
		return releaseQuarantine(file)
	}
}

func (h userServiceHost) copyProgram() error {
	src, err := h.program()
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	if info, err := src.Stat(); err != nil || !info.Mode().IsRegular() {
		return errors.New("the running program is not a regular file")
	}
	bin, err := h.openSteps(h.backend.programSteps(), true)
	if err != nil {
		return err
	}
	defer func() { _ = bin.Close() }()
	return replaceFile(bin, userProgramName, 0o700, src, verifyProgramCopy(bin))
}

func (h userServiceHost) writeUnit() error {
	dir, err := h.openSteps(h.backend.unitSteps(), true)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return replaceFile(dir, h.backend.unitName(), 0o644, bytes.NewReader(h.backend.unit(h.programPath())), nil)
}

func installUserOn(h userServiceHost, noService bool) error {
	if h.euid() == 0 {
		return errUserRoot
	}
	if !h.terminal() {
		return errUserNeedsTerminal
	}
	if !noService {
		if err := h.backend.ready(); err != nil {
			return err
		}
	}
	if err := h.privileges(); err != nil {
		return err
	}
	if err := refuseProtectedInstall(h.marker); err != nil {
		return err
	}
	state, err := h.openState()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	dir, err := state.Root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	unlock, err := lockNamed(dir, installLockName, errors.New("another install or uninstall is running"))
	if err != nil {
		return err
	}
	defer unlock()
	steps := []userStep{
		{"copy the program", h.copyProgram},
		{"make the settings file", func() error { return ensureNodeConfig(state.Root) }},
	}
	if !noService {
		steps = append(steps,
			userStep{"prepare the service", func() error { return h.backend.prepare(state.Root) }},
			userStep{"write the service", h.writeUnit},
			userStep{"start the service", func() error { return h.backend.start(h.out) }},
		)
	}
	if err := runUserSteps(steps); err != nil {
		return err
	}
	if noService {
		_, err = fmt.Fprintf(h.out, "Installed the program. No service was made: run %s node serve in a terminal, or under your own supervisor.\n", shellQuote(h.programPath()))
		if err == nil {
			_, err = fmt.Fprintln(h.out, "Next: taskto node pair --server <url>")
		}
		return err
	}
	_, err = fmt.Fprintln(h.out, "Installed. Next: taskto node pair --server <url>")
	return err
}

func isProgramFile(name string) bool {
	if name == userProgramName || name == update.PreviousName || name == updateStagedName {
		return true
	}
	for _, prefix := range []string{".new-", ".staging-", ".archive-"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func removeProgramFiles(bin *os.Root) error {
	entries, err := fs.ReadDir(bin.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !isProgramFile(entry.Name()) || entry.IsDir() {
			continue
		}
		if err := bin.Remove(entry.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (h userServiceHost) removeProgram() error {
	bin, err := h.openSteps(h.backend.programSteps(), false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	err = removeProgramFiles(bin)
	_ = bin.Close()
	if err != nil {
		return err
	}
	steps := h.backend.programSteps()
	home, err := os.OpenRoot(h.home)
	if err != nil {
		return err
	}
	defer func() { _ = home.Close() }()
	for depth := 0; depth < h.backend.programPrune(); depth++ {
		parts := make([]string, 0, len(steps))
		for _, step := range steps[:len(steps)-depth] {
			parts = append(parts, step.name)
		}
		if err := home.Remove(filepath.Join(parts...)); err != nil {
			break
		}
	}
	return nil
}

func (h userServiceHost) removeUnit() error {
	dir, err := h.openSteps(h.backend.unitSteps(), false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if err = dir.Remove(h.backend.unitName()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return syncRoot(dir)
}

func (h userServiceHost) unitPresent() bool {
	dir, err := h.openSteps(h.backend.unitSteps(), false)
	if err != nil {
		return false
	}
	defer func() { _ = dir.Close() }()
	_, err = dir.Lstat(h.backend.unitName())
	return err == nil
}

func isStateLock(name string) bool {
	return name == installLockName || name == serveLockName || name == gatePairLockName || name == nodeConfigLockFile
}

func removeStateEntries(dir *os.File, keep []string, top bool) error {
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, name := range names {
		if top && isStateLock(name) {
			continue
		}
		if len(keep) > 0 && name == keep[0] {
			if len(keep) == 1 {
				continue
			}
			if err = removeBelow(dir, name, keep[1:]); err != nil {
				return err
			}
			continue
		}
		var st unix.Stat_t
		if err = unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return err
		}
		if st.Mode&unix.S_IFMT == unix.S_IFDIR {
			err = removeDirectoryEntry(int(dir.Fd()), name)
		} else {
			err = unix.Unlinkat(int(dir.Fd()), name, 0)
		}
		if err != nil && !errors.Is(err, unix.ENOENT) {
			return err
		}
	}
	return fullSync(int(dir.Fd()))
}

func removeBelow(parent *os.File, name string, keep []string) error {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	child := os.NewFile(uintptr(fd), name)
	defer func() { _ = child.Close() }()
	return removeStateEntries(child, keep, false)
}

func keptWorkDir(statePath, workdir string) (keep []string, everything bool) {
	if workdir == "" {
		return nil, false
	}
	rel, err := filepath.Rel(statePath, workdir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, false
	}
	if rel == "." {
		return nil, true
	}
	return strings.Split(rel, string(filepath.Separator)), false
}

func uninstallUserOn(h userServiceHost, forget bool) error {
	if h.euid() == 0 {
		return errUserRoot
	}
	if err := refuseProtectedInstall(h.marker); err != nil {
		return err
	}
	state, err := h.openState()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	dir, err := state.Root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	unlock, err := lockNamed(dir, installLockName, errors.New("another install or uninstall is running"))
	if err != nil {
		return err
	}
	defer unlock()
	var keep []string
	keepAll := false
	if forget {
		settings, found, err := readNodeConfig(state.Root)
		if err != nil {
			return fmt.Errorf("read the settings file: %w", err)
		}
		if found {
			keep, keepAll = keptWorkDir(state.Path, settings.CLI.WorkDir)
		}
	}
	hadUnit := h.unitPresent()
	var releases []func()
	steps := []userStep{
		{"stop the service", func() error {
			if hadUnit {
				return h.backend.stop()
			}
			return nil
		}},
		{"remove the service", func() error {
			if err := h.removeUnit(); err != nil {
				return err
			}
			if hadUnit {
				return h.backend.reload()
			}
			return nil
		}},
		{"make sure no node runs", func() error {
			release, err := lockServe(dir)
			if err == nil {
				releases = append(releases, release)
			}
			return err
		}},
		{"remove the credential", func() error {
			release, err := removeCredential(dir)
			if err == nil {
				releases = append(releases, release)
			}
			return err
		}},
		{"switch terminals and the model off", func() error {
			if err := clearPairedSwitches(state.Root); err != nil {
				_, err = fmt.Fprintln(h.out, "Terminals and the model could not be switched off; the next pairing switches them off:", err)
				return err
			}
			return nil
		}},
		{"remove the copy of the program", h.removeProgram},
	}
	if forget && !keepAll {
		steps = append(steps, userStep{"forget the node's files", func() error { return removeStateEntries(dir, keep, true) }})
	}
	err = runUserSteps(steps)
	for _, release := range releases {
		release()
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(h.out, uninstallNote(forget))
	return err
}

func uninstallNote(forget bool) string {
	if forget {
		return "Removed the service, the credential, the program and the node's files. Remove the computer in Settings too if it is still listed."
	}
	return "Removed the service, the credential and the program. The CLIs' sign-ins, the browser profile and the working folders were left: run taskto node uninstall --forget to remove the node's files. Remove the computer in Settings too if it is still listed."
}

func removeCredential(dir *os.File) (func(), error) {
	credentials := gateCredentials{dir}
	unlock, err := lockWithin(context.Background(), credentials, pairLockWait)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{gateCredentialName, gateStatusName} {
		if err := unix.Unlinkat(int(dir.Fd()), name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
			unlock()
			return nil, err
		}
	}
	return unlock, nil
}

func InstallUserService(noService bool, out io.Writer) error {
	h, err := productionUserServiceHost(out)
	if err != nil {
		return err
	}
	return installUserOn(h, noService)
}

func UninstallUserService(forget bool, out io.Writer) error {
	h, err := productionUserServiceHost(out)
	if err != nil {
		return err
	}
	return uninstallUserOn(h, forget)
}

func DoctorUserService(server string, asJSON bool, out io.Writer) error {
	h, err := productionUserDoctorHost(out)
	if err != nil {
		return err
	}
	return userDoctorOn(h, server, asJSON, out)
}

func shellQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

func ensureNodeConfig(state *os.Root) error {
	unlock, err := lockNodeConfig(state)
	if err != nil {
		return err
	}
	defer unlock()
	settings, err := loadNodeSettingsLocked(state)
	if err != nil {
		return err
	}
	if _, found, err := readNodeConfig(state); err != nil || found {
		return err
	}
	return SaveNodeSettings(state, settings)
}

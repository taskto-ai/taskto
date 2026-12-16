package browser

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/winsec"
)

type windowsProfile struct {
	paths     Paths
	downloads string
	private   winsec.Private
	lock      *os.File
	held      []func()
	cleanup   func() error
}

func (p *windowsProfile) close() error {
	for i := len(p.held) - 1; i >= 0; i-- {
		p.held[i]()
	}
	var err error
	if p.cleanup != nil {
		err = p.cleanup()
	}
	if p.lock != nil {
		err = errors.Join(err, p.lock.Close())
	}
	return err
}

func (p *windowsProfile) hold(dir string, create bool) error {
	if create {
		if err := p.private.EnsureDir(dir); err != nil {
			return err
		}
	}
	release, err := p.private.HoldDir(dir)
	if err != nil {
		return err
	}
	p.held = append(p.held, release)
	return nil
}

func (p *windowsProfile) temporary() error {
	root, err := os.OpenRoot(p.paths.Root)
	if err != nil {
		return err
	}
	if err := clearTestProfiles(root, p.private); err != nil {
		_ = root.Close()
		return err
	}
	run := "test-" + rand.Text()
	p.paths.Root = filepath.Join(p.paths.Root, run)
	if err := p.hold(p.paths.Root, true); err != nil {
		_ = root.Close()
		return err
	}
	p.cleanup = func() error {
		defer root.Close()
		if err := p.private.CheckDir(p.paths.Root); err != nil {
			return err
		}
		return root.RemoveAll(run)
	}
	return nil
}

func (p *windowsProfile) bind(pin cliowner.Account) error {
	dir := p.paths.Profile()
	const binding = "taskto-account"
	want := sha256.Sum256([]byte(strconv.FormatInt(pin.User, 10) + " " + pin.Identity))
	f, err := p.private.Open(dir, binding)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			return ErrProfileInUse
		}
		return p.private.WriteNew(dir, binding, want[:])
	}
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := readLimited(f, sha256.Size, binding)
	if err != nil || !bytes.Equal(data, want[:]) {
		return ErrProfileInUse
	}
	return nil
}

func (p *windowsProfile) preferences(dir string) error {
	const file = "Preferences"
	var raw []byte
	f, err := p.private.Open(dir, file)
	if err == nil {
		raw, err = readLimited(f, maxPreferences, file)
		if closeErr := f.Close(); err != nil || closeErr != nil {
			return errors.Join(err, closeErr)
		}
	} else if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return err
	}
	out, err := desktopPreferences(raw, p.downloads)
	if err != nil {
		return err
	}
	return p.private.Replace(dir, file, out)
}

func (p *windowsProfile) prepare(state string, kind Kind, pin cliowner.Account) error {
	if !kind.Valid() || kind == Personal && !pin.Valid() {
		return ErrUnavailable
	}
	if err := p.hold(state, false); err != nil {
		return err
	}
	p.paths.Root = filepath.Join(state, "browser")
	if err := p.hold(p.paths.Root, true); err != nil {
		return err
	}
	lock, err := p.private.Lock(p.paths.Root, string(kind)+".lock")
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return ErrBrowserInUse
	}
	if err != nil {
		return err
	}
	p.lock = lock
	if kind == Testing {
		if err := p.temporary(); err != nil {
			return err
		}
	}
	profile := p.paths.Profile()
	if kind == Testing {
		profile = p.paths.Testing()
	}
	if err := p.hold(profile, true); err != nil {
		return err
	}
	if kind == Personal {
		if err := p.bind(pin); err != nil {
			return err
		}
	}
	prefs := filepath.Join(profile, "Default")
	p.downloads = filepath.Join(p.paths.Root, "downloads", string(kind))
	for _, dir := range []string{prefs, p.paths.Tmp(), filepath.Dir(p.downloads), p.downloads} {
		if err := p.hold(dir, true); err != nil {
			return err
		}
	}
	return p.preferences(prefs)
}

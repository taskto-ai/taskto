package browser

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maxRunDir         = 57
	maxPreferences    = 8 << 20
	downloadRetention = 7 * 24 * time.Hour
)

var processUID = os.Getuid

var betweenListingAndRemoval = func(*os.Root, string) {}

var afterHold = func(*os.Root, string) {}

var betweenCheckAndOpen = func(*os.Root, string) {}

var syncFile = func(f *os.File) error { return f.Sync() }

func DesktopPaths(state string) Paths {
	p := HomePaths(state)
	if len(p.Short) > maxRunDir {
		p.Short = filepath.Join(os.TempDir(), "taskto-"+strconv.Itoa(processUID()))
	}
	return p
}

func privateInfo(fi fs.FileInfo) bool {
	uid, known := ownerOf(fi)
	return fi.IsDir() && fi.Mode().Perm() == 0o700 && known && int(uid) == processUID()
}

func privateDir(root *os.Root, rel string) error {
	parts := strings.Split(rel, "/")
	for i := range parts {
		sub := strings.Join(parts[:i+1], "/")
		fi, err := root.Lstat(sub)
		if errors.Is(err, fs.ErrNotExist) {
			if err = root.Mkdir(sub, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			fi, err = root.Lstat(sub)
		}
		if err != nil {
			return err
		}
		if !privateInfo(fi) {
			return fmt.Errorf("%s is not a private directory of this user", sub)
		}
	}
	return nil
}

func openHeldPrivate(parent *os.Root, rel string) (*os.Root, error) {
	seen, err := parent.Lstat(rel)
	if err != nil {
		return nil, err
	}
	betweenCheckAndOpen(parent, rel)
	child, err := parent.OpenRoot(rel)
	if err != nil {
		return nil, err
	}
	held, err := child.Stat(".")
	if err != nil || !privateInfo(held) || !os.SameFile(seen, held) {
		child.Close()
		return nil, fmt.Errorf("%s changed while it was opened", rel)
	}
	return child, nil
}

func openPrivate(parent, rel string) (*os.Root, error) {
	base, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	if err := privateDir(base, rel); err != nil {
		return nil, err
	}
	return openHeldPrivate(base, rel)
}

func (d *DesktopHost) stateRoot() (*os.Root, func(), error) {
	if d.StateRoot != nil {
		if err := ownedRoot(d.StateRoot, d.State); err != nil {
			return nil, nil, err
		}
		return d.StateRoot, func() {}, nil
	}
	root, err := os.OpenRoot(d.State)
	if err != nil {
		return nil, nil, err
	}
	if err := ownedRoot(root, d.State); err != nil {
		root.Close()
		return nil, nil, err
	}
	return root, func() { root.Close() }, nil
}

func ownedRoot(root *os.Root, name string) error {
	fi, err := root.Stat(".")
	if err != nil {
		return err
	}
	if uid, known := ownerOf(fi); !fi.IsDir() || !known || int(uid) != processUID() {
		return fmt.Errorf("%s is not a directory of this user", name)
	}
	return nil
}

func (d *DesktopHost) openBase() (*os.Root, error) {
	state, release, err := d.stateRoot()
	if err != nil {
		return nil, err
	}
	defer release()
	if err := privateDir(state, "browser"); err != nil {
		return nil, err
	}
	return openHeldPrivate(state, "browser")
}

func (d *DesktopHost) checkRunDir(p Paths) error {
	if filepath.Dir(p.Short) != d.State {
		run, err := openPrivate(filepath.Dir(p.Short), filepath.Base(p.Short))
		if err == nil {
			run.Close()
		}
		return err
	}
	state, release, err := d.stateRoot()
	if err != nil {
		return err
	}
	defer release()
	return privateDir(state, filepath.Base(p.Short))
}

func (d *DesktopHost) openState(kind Kind) (*os.Root, Paths, error) {
	p := DesktopPaths(d.State)
	br, err := d.openBase()
	if err != nil {
		return nil, p, err
	}
	if err := d.checkRunDir(p); err != nil {
		br.Close()
		return nil, p, err
	}
	dirs := []string{"home", "downloads", "downloads/" + string(kind)}
	if kind == Personal {
		dirs = append(dirs, "profile", "profile/Default")
	}
	for _, rel := range dirs {
		if err := privateDir(br, rel); err != nil {
			br.Close()
			return nil, p, err
		}
	}
	return br, p, nil
}

func atomicWrite(root *os.Root, rel string, data []byte) error {
	tmp := rel + ".tmp"
	if err := root.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = syncFile(f)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = root.Remove(tmp)
		return err
	}
	if err := root.Rename(tmp, rel); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	dir, err := root.Open(filepath.Dir(rel))
	if err != nil {
		return err
	}
	defer dir.Close()
	return syncFile(dir)
}

func readRegular(root *os.Root, rel string, limit int64) ([]byte, error) {
	fi, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", rel)
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readLimited(f, limit, rel)
}

func readLimited(r io.Reader, limit int64, name string) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("%s is larger than %d bytes", name, limit)
	}
	return b, err
}

func setPreference(prefs map[string]any, value any, keys ...string) {
	for _, k := range keys[:len(keys)-1] {
		next, ok := prefs[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			prefs[k] = next
		}
		prefs = next
	}
	prefs[keys[len(keys)-1]] = value
}

func decodePreferences(raw []byte, prefs *map[string]any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(prefs) != nil || *prefs == nil {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}

func writePreferences(profile *os.Root) error {
	raw, err := readRegular(profile, "Default/Preferences", maxPreferences)
	if err != nil {
		return err
	}
	out, err := desktopPreferences(raw, "")
	if err != nil {
		return err
	}
	return atomicWrite(profile, "Default/Preferences", out)
}

func desktopPreferences(raw []byte, downloads string) ([]byte, error) {
	prefs := map[string]any{}
	if !decodePreferences(raw, &prefs) {
		prefs = map[string]any{}
	}
	setPreference(prefs, false, "credentials_enable_service")
	setPreference(prefs, false, "profile", "password_manager_enabled")
	setPreference(prefs, false, "autofill", "profile_enabled")
	setPreference(prefs, false, "autofill", "credit_card_enabled")
	if downloads != "" {
		setPreference(prefs, downloads, "download", "default_directory")
		setPreference(prefs, downloads, "savefile", "default_directory")
	}
	out, err := json.Marshal(prefs)
	if err != nil {
		return nil, err
	}
	if len(out) > maxPreferences {
		return nil, fmt.Errorf("the preferences would be larger than %d bytes", maxPreferences)
	}
	return out, nil
}

func requireNamed(held *os.Root, p Paths) error {
	here, err := held.Stat(".")
	if err != nil {
		return err
	}
	named, err := os.Stat(p.Root)
	if err != nil || !os.SameFile(here, named) {
		return errors.New("the browser's folder is no longer the one this node opened: restart the node")
	}
	return nil
}

func (d *DesktopHost) DownloadDir(kind Kind) (string, error) {
	br, p, err := d.openState(kind)
	if err != nil {
		return "", err
	}
	defer br.Close()
	if err := requireNamed(br, p); err != nil {
		return "", err
	}
	return filepath.Join(p.Root, "downloads", string(kind)), nil
}

func removeUnchanged(dir *os.Root, name string, seen fs.FileInfo) error {
	held := fmt.Sprintf(".sweeping-%d", time.Now().UnixNano())
	if err := dir.Rename(name, held); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	afterHold(dir, name)
	now, err := dir.Lstat(held)
	if err == nil && os.SameFile(seen, now) && seen.ModTime().Equal(now.ModTime()) {
		return dir.Remove(held)
	}
	return errors.Join(err, putBack(dir, held, name))
}

func putBack(dir *os.Root, held, name string) error {
	for i := 0; i < 8; i++ {
		target := name
		if i > 0 {
			target = fmt.Sprintf("%s.restored-%d", name, i)
		}
		err := dir.Link(held, target)
		if err == nil {
			return dir.Remove(held)
		}
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return fmt.Errorf("could not put %s back", name)
}

func (d *DesktopHost) SweepDownloads(now time.Time) error {
	var failed error
	for _, kind := range []Kind{Personal, Testing} {
		failed = errors.Join(failed, d.sweepDownloads(kind, now))
	}
	return failed
}

func (d *DesktopHost) sweepDownloads(kind Kind, now time.Time) error {
	br, _, err := d.openState(kind)
	if err != nil {
		return err
	}
	dir, err := br.OpenRoot("downloads/" + string(kind))
	br.Close()
	if err != nil {
		return err
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	for _, e := range entries {
		fi, lerr := dir.Lstat(e.Name())
		if lerr == nil && fi.Mode().IsRegular() && now.Sub(fi.ModTime()) > downloadRetention {
			betweenListingAndRemoval(dir, e.Name())
			err = errors.Join(err, removeUnchanged(dir, e.Name(), fi))
		}
	}
	return err
}

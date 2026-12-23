//go:build linux || darwin

package shellterm

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"regexp"
	"strings"
)

const (
	recordSuffix = ".json"
	recordLimit  = 8 << 10
)

var idPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

type record struct {
	Boot        string `json:"boot"`
	Cgroup      string `json:"cgroup"`
	Helper      int    `json:"helper"`
	HelperStart string `json:"helper_start"`
	Shell       int    `json:"shell"`
	ShellStart  string `json:"shell_start"`
}

func (c Config) openRecords() (*os.Root, error) {
	if err := os.MkdirAll(c.Records, 0o700); err != nil {
		return nil, err
	}
	return os.OpenRoot(c.Records)
}

func (c Config) keep(id string, r record) error {
	if c.Records == "" {
		return nil
	}
	dir, err := c.openRecords()
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	fresh := id + ".new"
	if err := dir.WriteFile(fresh, data, 0o600); err != nil {
		return err
	}
	return dir.Rename(fresh, id+recordSuffix)
}

func (c Config) drop(id string) {
	if c.Records == "" {
		return
	}
	dir, err := c.openRecords()
	if err != nil {
		return
	}
	defer func() { _ = dir.Close() }()
	_ = dir.Remove(id + ".new")
	_ = dir.Remove(id + recordSuffix)
}

func Sweep(records string) error {
	dir, err := os.OpenRoot(records)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	var failed error
	for _, entry := range entries {
		id, isRecord := strings.CutSuffix(entry.Name(), recordSuffix)
		if isRecord && idPattern.MatchString(id) && entry.Type().IsRegular() {
			if err := sweepRecord(dir, id); err != nil {
				failed = errors.Join(failed, err)
				continue
			}
		}
		_ = dir.Remove(entry.Name())
	}
	return failed
}

func sweepRecord(dir *os.Root, id string) error {
	info, err := dir.Lstat(id + recordSuffix)
	if err != nil {
		return err
	}
	if info.Size() > recordLimit {
		return nil
	}
	data, err := dir.ReadFile(id + recordSuffix)
	if err != nil {
		return err
	}
	var r record
	if json.Unmarshal(data, &r) != nil || r.Boot != bootID() {
		return nil
	}
	slog.Warn("shellterm: ending a terminal an earlier run left")
	helper := r.Helper
	if helper <= 1 || r.HelperStart == "" || startOf(helper) != r.HelperStart {
		helper = 0
	}
	left := newTree(r.Shell, r.ShellStart, helper)
	left.hangUp()
	return errors.Join(left.kill(), killScope(id, r.Cgroup))
}

//go:build linux || darwin || windows

package shellterm

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"regexp"
	"strings"
)

const (
	recordSuffix = ".json"
)

var errRecords = errors.New("shellterm: the records are not in a folder of their own")

var idPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (c Config) openRecords() (*os.Root, error) {
	if err := os.MkdirAll(c.Records, 0o700); err != nil {
		return nil, err
	}
	return openRecordsAt(c.Records)
}

func openRecordsAt(path string) (*os.Root, error) {
	if info, err := os.Lstat(path); err != nil {
		return nil, err
	} else if !info.IsDir() {
		return nil, errRecords
	}
	return os.OpenRoot(path)
}

func (c Config) keep(id string, r any) error {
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
	dir, err := openRecordsAt(records)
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

func Live(records string) (int, error) {
	dir, err := openRecordsAt(records)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer func() { _ = dir.Close() }()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return 0, err
	}
	live := 0
	for _, entry := range entries {
		id, isRecord := strings.CutSuffix(entry.Name(), recordSuffix)
		if isRecord && idPattern.MatchString(id) && entry.Type().IsRegular() && liveRecord(dir, id) {
			live++
		}
	}
	return live, nil
}

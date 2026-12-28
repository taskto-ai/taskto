//go:build unix

package nodes

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

type nodeStateDir = *os.Root

var errLegacyBeside = errors.New("an old settings file is beside node.json")

func nodeSettingAvailable(string) bool { return true }

func nodeShellAvailable(string) bool { return false }

func LoadNodeBrowserSettings(state *os.Root) (NodeBrowserSettings, error) {
	settings, err := LoadNodeSettings(state)
	return settings.Browser, err
}

func LoadNodeCLISettings(state *os.Root) (NodeCLISettings, error) {
	settings, err := LoadNodeSettings(state)
	return settings.CLI, err
}

func LoadNodeFilesSettings(state *os.Root) (NodeFilesSettings, error) {
	settings, err := LoadNodeSettings(state)
	return settings.Files, err
}

func loadHomeConnectionSettings(state *os.Root) (homeConnectionSettings, error) {
	settings, err := LoadNodeSettings(state)
	return settings.Home, err
}

var readNodeConfigUnlocked = readNodeConfig

func LoadNodeSettings(state *os.Root) (NodeSettings, error) {
	if settings, found, err := readNodeConfigUnlocked(state); found && err == nil {
		return settings, nil
	}
	unlock, err := lockNodeConfig(state)
	if err != nil {
		return NodeSettings{}, err
	}
	defer unlock()
	return loadNodeSettingsLocked(state)
}

func lockNodeConfig(state *os.Root) (func(), error) {
	file, err := state.OpenFile(nodeConfigLockFile, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, homeConnectionMode)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !homeConnectionFileOK(info) {
		_ = file.Close()
		return nil, fmt.Errorf("%s must be a regular file of this user, with mode 0600", nodeConfigLockFile)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() { _ = file.Close() }, nil
}

func loadNodeSettingsLocked(state *os.Root) (NodeSettings, error) {
	settings, found, err := readNodeConfig(state)
	if err != nil || found {
		return settings, err
	}
	return migrateNodeSettings(state)
}

func readNodeConfig(state *os.Root) (NodeSettings, bool, error) {
	data, found, err := readStateFile(state, nodeConfigFile, nodeConfigFile, nodeConfigMaxBytes)
	if err != nil || !found {
		return NodeSettings{}, false, err
	}
	for _, old := range legacyNodeFiles {
		if _, err := state.Lstat(old.name); err == nil {
			return NodeSettings{}, false, fmt.Errorf("%s is still there beside %s: its settings belong in %s, so remove it: %w", old.name, nodeConfigFile, nodeConfigFile, errLegacyBeside)
		}
	}
	settings, err := parseNodeConfig(data)
	if err != nil {
		return NodeSettings{}, false, fmt.Errorf("%s is not valid: %w", nodeConfigFile, err)
	}
	return settings, true, nil
}

type legacyNodeFile struct {
	name     string
	max      int
	section  string
	validate func(*NodeSettings, []byte) error
}

var legacyNodeFiles = []legacyNodeFile{
	{nodeSettingsFile, nodeSettingsMaxBytes, "browser", func(s *NodeSettings, raw []byte) (err error) {
		s.Browser, err = parseBrowserSection(raw)
		return err
	}},
	{nodeCLISettingsFile, nodeCLISettingsMaxBytes, "cli", func(s *NodeSettings, raw []byte) (err error) {
		s.CLI, err = parseCLISection(raw)
		return err
	}},
	{homeConnectionFile, homeConnectionMaxBytes, "home", func(s *NodeSettings, raw []byte) (err error) {
		s.Home, err = parseHomeSection(raw)
		return err
	}},
}

func migrateNodeSettings(state *os.Root) (NodeSettings, error) {
	var settings NodeSettings
	var present []string
	for _, old := range legacyNodeFiles {
		data, found, err := readStateFile(state, old.name, old.name, old.max)
		if err != nil {
			return NodeSettings{}, err
		}
		if !found {
			continue
		}
		if err := old.validate(&settings, data); err != nil {
			return NodeSettings{}, fmt.Errorf("%s is not valid: %w", old.name, err)
		}
		present = append(present, old.name)
	}
	if len(present) == 0 {
		return settings, nil
	}
	if err := SaveNodeSettings(state, settings); err != nil {
		return NodeSettings{}, err
	}
	for _, name := range present {
		if err := state.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return NodeSettings{}, fmt.Errorf("%s was moved into %s but could not be removed: %w", name, nodeConfigFile, err)
		}
	}
	return settings, nil
}

func SaveNodeSettings(state *os.Root, settings NodeSettings) error {
	data, err := renderNodeConfig(settings)
	if err != nil {
		return err
	}
	return saveStateFile(state, nodeConfigFile, data)
}

func saveStateFile(state *os.Root, name string, data []byte) error {
	tmp := "." + name + "." + rand.Text() + ".tmp"
	file, err := state.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, homeConnectionMode)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = state.Rename(tmp, name)
	}
	if err != nil {
		_ = state.Remove(tmp)
		return err
	}
	dir, err := state.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

func removeStateFile(state *os.Root, name string) error {
	if err := state.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func ChangeNodeSetting(state *os.Root, key, value string, unset bool) error {
	if _, err := lookupNodeSetting(key); err != nil {
		return err
	}
	unlock, err := lockNodeConfig(state)
	if err != nil {
		return err
	}
	defer unlock()
	settings, err := loadNodeSettingsLocked(state)
	if err != nil {
		return err
	}
	if err := applyNodeSetting(&settings, key, value, unset); err != nil {
		return err
	}
	return SaveNodeSettings(state, settings)
}

//go:build unix

package nodes

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/cliworker"
)

const (
	nodeConfigFile          = "node.json"
	nodeConfigMaxBytes      = 16 << 10
	nodeConfigLockFile      = ".node.lock"
	nodeValueMaxBytes       = 4096
	nodeSettingsFile        = "browser.json"
	nodeCLISettingsFile     = "cli.json"
	nodeSettingsMaxBytes    = 4 << 10
	nodeCLISettingsMaxBytes = 4 << 10
)

type NodeBrowserSettings struct {
	Chrome   string
	AllowLAN bool
}

type NodeCLISettings struct {
	WorkDir         string
	AllowUnprompted bool
	TunnelGrace     int
	KeepAwakeOff    bool
}

type NodeFilesSettings struct {
	MaxUpload  int64
	MaxStaging int64
}

type NodeSettings struct {
	Browser NodeBrowserSettings
	CLI     NodeCLISettings
	Files   NodeFilesSettings
	Home    homeConnectionSettings
	Updates string
}

var (
	errNodeSettings    = errors.New("browser holds one object with only \"chrome\" (an absolute path) and \"allow_lan\" (true or false)")
	errNodeCLISettings = errors.New("cli holds one object with only \"workdir\" (an absolute path), \"allow_unprompted\" (true or false), \"tunnel_grace\" (1 to 30 minutes) and \"keep_awake\" (\"on\" or \"off\")")
	errNodeFilesShape  = errors.New("files holds one object with only \"max_upload\" and \"max_staging\" (a number of bytes, at least 1 MiB)")
	errNodeConfigShape = errors.New("node.json holds one object with only \"browser\", \"cli\", \"files\", \"home\" and \"updates\"")
	errNodeUpdates     = errors.New("updates is \"auto\", \"notify\" or \"off\"")
	errLegacyBeside    = errors.New("an old settings file is beside node.json")
	errNodeHomeShape   = errors.New("home holds one object with only \"allow_lan\" (true or false) and \"allow_ports\" (a list of ports)")
)

func ValidNodeChrome(path string) error {
	if path == "" {
		return nil
	}
	if len(path) > nodeValueMaxBytes || !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return errors.New("--chrome takes an absolute, clean path")
	}
	return nil
}

func ValidNodeWorkDir(path string) error {
	if path == "" {
		return nil
	}
	if len(path) > nodeValueMaxBytes || !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) || path == "/" {
		return errors.New("--workdir takes an absolute, clean path below the root")
	}
	return nil
}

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

func parseNodeConfig(data []byte) (NodeSettings, error) {
	fields, err := strictObject(data, errNodeConfigShape)
	if err != nil {
		return NodeSettings{}, err
	}
	var settings NodeSettings
	for name, raw := range fields {
		switch name {
		case "browser":
			settings.Browser, err = parseBrowserSection(raw)
		case "cli":
			settings.CLI, err = parseCLISection(raw)
		case "files":
			settings.Files, err = parseFilesSection(raw)
		case "home":
			settings.Home, err = parseHomeSection(raw)
		case "updates":
			settings.Updates, err = parseUpdatesSetting(raw)
		default:
			err = errNodeConfigShape
		}
		if err != nil {
			return NodeSettings{}, err
		}
	}
	return settings, nil
}

func validUpdates(value string) bool {
	return value == UpdateAuto || value == UpdateNotify || value == UpdateOff
}

func parseUpdatesSetting(raw []byte) (string, error) {
	var value string
	if json.Unmarshal(raw, &value) != nil || !validUpdates(value) {
		return "", errNodeUpdates
	}
	return value, nil
}

func parseBrowserSection(data []byte) (NodeBrowserSettings, error) {
	fields, err := strictObject(data, errNodeSettings)
	if err != nil {
		return NodeBrowserSettings{}, err
	}
	var settings NodeBrowserSettings
	for name, raw := range fields {
		switch name {
		case "chrome":
			if json.Unmarshal(raw, &settings.Chrome) != nil || settings.Chrome == "" {
				return NodeBrowserSettings{}, errNodeSettings
			}
			if err := ValidNodeChrome(settings.Chrome); err != nil {
				return NodeBrowserSettings{}, err
			}
		case "allow_lan":
			if settings.AllowLAN, err = strictBool(raw, errNodeSettings); err != nil {
				return NodeBrowserSettings{}, err
			}
		default:
			return NodeBrowserSettings{}, errNodeSettings
		}
	}
	return settings, nil
}

func parseCLISection(data []byte) (NodeCLISettings, error) {
	fields, err := strictObject(data, errNodeCLISettings)
	if err != nil {
		return NodeCLISettings{}, err
	}
	var settings NodeCLISettings
	for name, raw := range fields {
		switch name {
		case "workdir":
			if json.Unmarshal(raw, &settings.WorkDir) != nil || settings.WorkDir == "" {
				return NodeCLISettings{}, errNodeCLISettings
			}
			if err := ValidNodeWorkDir(settings.WorkDir); err != nil {
				return NodeCLISettings{}, err
			}
		case "allow_unprompted":
			if settings.AllowUnprompted, err = strictBool(raw, errNodeCLISettings); err != nil {
				return NodeCLISettings{}, err
			}
		case "tunnel_grace":
			if settings.TunnelGrace, err = strictMinutes(raw); err != nil {
				return NodeCLISettings{}, err
			}
		case "keep_awake":
			var mode string
			if json.Unmarshal(raw, &mode) != nil || mode != "on" && mode != "off" {
				return NodeCLISettings{}, errNodeCLISettings
			}
			settings.KeepAwakeOff = mode == "off"
		default:
			return NodeCLISettings{}, errNodeCLISettings
		}
	}
	return settings, nil
}

const (
	minFilesBytes = 1 << 20
	maxFilesBytes = 1 << 50
)

func validFilesBytes(n int64) bool { return n >= minFilesBytes && n <= maxFilesBytes }

func parseFilesSection(data []byte) (NodeFilesSettings, error) {
	fields, err := strictObject(data, errNodeFilesShape)
	if err != nil {
		return NodeFilesSettings{}, err
	}
	var settings NodeFilesSettings
	for name, raw := range fields {
		var n int64
		if json.Unmarshal(raw, &n) != nil || strconv.FormatInt(n, 10) != string(raw) || !validFilesBytes(n) {
			return NodeFilesSettings{}, errNodeFilesShape
		}
		switch name {
		case "max_upload":
			settings.MaxUpload = n
		case "max_staging":
			settings.MaxStaging = n
		default:
			return NodeFilesSettings{}, errNodeFilesShape
		}
	}
	return settings, nil
}

func parseHomeSection(data []byte) (homeConnectionSettings, error) {
	fields, err := strictObject(data, errNodeHomeShape)
	if err != nil {
		return homeConnectionSettings{}, err
	}
	var settings homeConnectionSettings
	for name, raw := range fields {
		switch name {
		case "allow_lan":
			if settings.AllowLAN, err = strictBool(raw, errNodeHomeShape); err != nil {
				return homeConnectionSettings{}, err
			}
		case "allow_ports":
			if string(raw) == "null" || json.Unmarshal(raw, &settings.AllowPorts) != nil {
				return homeConnectionSettings{}, errNodeHomeShape
			}
		default:
			return homeConnectionSettings{}, errNodeHomeShape
		}
	}
	if _, err := settings.portSet(); err != nil {
		return homeConnectionSettings{}, err
	}
	return settings, nil
}

func strictMinutes(raw []byte) (int, error) {
	minutes, err := strconv.Atoi(string(raw))
	if err != nil || strconv.Itoa(minutes) != string(raw) || minutes < int(MinTunnelGrace/time.Minute) || minutes > int(MaxTunnelGrace/time.Minute) {
		return 0, errNodeCLISettings
	}
	return minutes, nil
}

func strictBool(raw []byte, shape error) (bool, error) {
	switch string(raw) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, shape
}

func strictObject(data []byte, shape error) (map[string]json.RawMessage, error) {
	if !utf8.Valid(data) {
		return nil, shape
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return nil, shape
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		key, err := dec.Token()
		name, isString := key.(string)
		if err != nil || !isString {
			return nil, shape
		}
		if _, repeated := fields[name]; repeated {
			return nil, shape
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, shape
		}
		fields[name] = raw
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return nil, shape
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, shape
	}
	return fields, nil
}

func (s NodeSettings) document() map[string]any {
	doc := map[string]any{}
	browser := map[string]any{}
	if s.Browser.Chrome != "" {
		browser["chrome"] = s.Browser.Chrome
	}
	if s.Browser.AllowLAN {
		browser["allow_lan"] = true
	}
	cli := map[string]any{}
	if s.CLI.WorkDir != "" {
		cli["workdir"] = s.CLI.WorkDir
	}
	if s.CLI.AllowUnprompted {
		cli["allow_unprompted"] = true
	}
	if s.CLI.TunnelGrace != 0 {
		cli["tunnel_grace"] = s.CLI.TunnelGrace
	}
	if s.CLI.KeepAwakeOff {
		cli["keep_awake"] = "off"
	}
	files := map[string]any{}
	if s.Files.MaxUpload != 0 {
		files["max_upload"] = s.Files.MaxUpload
	}
	if s.Files.MaxStaging != 0 {
		files["max_staging"] = s.Files.MaxStaging
	}
	home := map[string]any{}
	if s.Home.AllowLAN {
		home["allow_lan"] = true
	}
	if len(s.Home.AllowPorts) > 0 {
		home["allow_ports"] = s.Home.AllowPorts
	}
	if s.Updates != "" {
		doc["updates"] = s.Updates
	}
	for name, section := range map[string]map[string]any{"browser": browser, "cli": cli, "files": files, "home": home} {
		if len(section) > 0 {
			doc[name] = section
		}
	}
	return doc
}

func SaveNodeSettings(state *os.Root, settings NodeSettings) error {
	data, err := json.MarshalIndent(settings.document(), "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if len(data) > nodeConfigMaxBytes {
		return fmt.Errorf("the settings would be larger than %d bytes", nodeConfigMaxBytes)
	}
	if _, err := parseNodeConfig(data); err != nil {
		return err
	}
	tmp := ".node.json." + rand.Text() + ".tmp"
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
		err = state.Rename(tmp, nodeConfigFile)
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

type NodeSettingLine struct {
	Key   string
	Value string
}

type nodeSettingKey struct {
	name  string
	set   func(*NodeSettings, string) error
	unset func(*NodeSettings)
	show  func(NodeSettings) string
}

func textOrNotSet(value string) string {
	if value == "" {
		return "not set"
	}
	return value
}

func boolSetting(value string) (bool, error) {
	switch value {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, errors.New("the value is true or false")
}

func filesBytesSetting(value string) (int64, error) {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != value || !validFilesBytes(n) {
		return 0, errors.New("the value is a number of bytes, at least 1048576")
	}
	return n, nil
}

func bytesOrDefault(n, fallback int64) string {
	if n == 0 {
		return strconv.FormatInt(fallback, 10) + " (the default)"
	}
	return strconv.FormatInt(n, 10)
}

func portsText(ports []int) string {
	if len(ports) == 0 {
		return "not set"
	}
	text := make([]string, len(ports))
	for i, port := range ports {
		text[i] = strconv.Itoa(port)
	}
	return strings.Join(text, ",")
}

var nodeSettingKeys = []nodeSettingKey{
	{"browser.chrome", func(s *NodeSettings, v string) error {
		if v == "" {
			return errors.New("the value is an absolute, clean path")
		}
		s.Browser.Chrome = v
		return ValidNodeChrome(v)
	}, func(s *NodeSettings) { s.Browser.Chrome = "" }, func(s NodeSettings) string { return textOrNotSet(s.Browser.Chrome) }},
	{"browser.allow_lan", func(s *NodeSettings, v string) (err error) {
		s.Browser.AllowLAN, err = boolSetting(v)
		return err
	}, func(s *NodeSettings) { s.Browser.AllowLAN = false }, func(s NodeSettings) string { return strconv.FormatBool(s.Browser.AllowLAN) }},
	{"cli.workdir", func(s *NodeSettings, v string) error {
		if v == "" {
			return errors.New("the value is an absolute, clean path below the root")
		}
		s.CLI.WorkDir = v
		return ValidNodeWorkDir(v)
	}, func(s *NodeSettings) { s.CLI.WorkDir = "" }, func(s NodeSettings) string { return textOrNotSet(s.CLI.WorkDir) }},
	{"cli.allow_unprompted", func(s *NodeSettings, v string) (err error) {
		s.CLI.AllowUnprompted, err = boolSetting(v)
		return err
	}, func(s *NodeSettings) { s.CLI.AllowUnprompted = false }, func(s NodeSettings) string { return strconv.FormatBool(s.CLI.AllowUnprompted) }},
	{"cli.tunnel_grace", func(s *NodeSettings, v string) (err error) {
		s.CLI.TunnelGrace, err = strictMinutes([]byte(v))
		if err != nil {
			return errors.New("the value is a whole number of minutes from 1 to 30")
		}
		return nil
	}, func(s *NodeSettings) { s.CLI.TunnelGrace = 0 }, func(s NodeSettings) string {
		if s.CLI.TunnelGrace == 0 {
			return "10 (default)"
		}
		return strconv.Itoa(s.CLI.TunnelGrace)
	}},
	{"cli.keep_awake", func(s *NodeSettings, v string) error {
		if v != "on" && v != "off" {
			return errors.New("the value is on or off")
		}
		s.CLI.KeepAwakeOff = v == "off"
		return nil
	}, func(s *NodeSettings) { s.CLI.KeepAwakeOff = false }, func(s NodeSettings) string {
		if s.CLI.KeepAwakeOff {
			return "off"
		}
		return "on"
	}},
	{"files.max_upload", func(s *NodeSettings, v string) (err error) {
		s.Files.MaxUpload, err = filesBytesSetting(v)
		return err
	}, func(s *NodeSettings) { s.Files.MaxUpload = 0 }, func(s NodeSettings) string { return bytesOrDefault(s.Files.MaxUpload, cliworker.DefaultMaxUpload) }},
	{"files.max_staging", func(s *NodeSettings, v string) (err error) {
		s.Files.MaxStaging, err = filesBytesSetting(v)
		return err
	}, func(s *NodeSettings) { s.Files.MaxStaging = 0 }, func(s NodeSettings) string { return bytesOrDefault(s.Files.MaxStaging, cliworker.DefaultMaxStaging) }},
	{"home.allow_lan", func(s *NodeSettings, v string) (err error) {
		s.Home.AllowLAN, err = boolSetting(v)
		return err
	}, func(s *NodeSettings) { s.Home.AllowLAN = false }, func(s NodeSettings) string { return strconv.FormatBool(s.Home.AllowLAN) }},
	{"home.allow_ports", func(s *NodeSettings, v string) error {
		var ports []int
		for _, part := range strings.Split(v, ",") {
			port, err := strconv.Atoi(part)
			if err != nil || strconv.Itoa(port) != part {
				return errors.New("the value is ports separated by commas, such as 8080,8443")
			}
			ports = append(ports, port)
		}
		s.Home.AllowPorts = ports
		_, err := s.Home.portSet()
		return err
	}, func(s *NodeSettings) { s.Home.AllowPorts = nil }, func(s NodeSettings) string { return portsText(s.Home.AllowPorts) }},
	{"updates", func(s *NodeSettings, v string) error {
		if !validUpdates(v) {
			return errNodeUpdates
		}
		s.Updates = v
		return nil
	}, func(s *NodeSettings) { s.Updates = "" }, func(s NodeSettings) string {
		if s.Updates == "" {
			return UpdateAuto + " (the default)"
		}
		return s.Updates
	}},
}

func NodeSettingKeys() []string {
	keys := make([]string, len(nodeSettingKeys))
	for i, key := range nodeSettingKeys {
		keys[i] = key.name
	}
	return keys
}

func (s NodeSettings) Lines() []NodeSettingLine {
	lines := make([]NodeSettingLine, len(nodeSettingKeys))
	for i, key := range nodeSettingKeys {
		lines[i] = NodeSettingLine{Key: key.name, Value: key.show(s)}
	}
	return lines
}

func ChangeNodeSetting(state *os.Root, key, value string, unset bool) error {
	index := slices.IndexFunc(nodeSettingKeys, func(k nodeSettingKey) bool { return k.name == key })
	if index < 0 {
		return fmt.Errorf("%q is not a setting; the settings are %s", key, strings.Join(NodeSettingKeys(), ", "))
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
	if unset {
		nodeSettingKeys[index].unset(&settings)
	} else if err := nodeSettingKeys[index].set(&settings, value); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return SaveNodeSettings(state, settings)
}

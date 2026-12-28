package nodes

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodefolders"
	"taskto.ai/taskto/internal/nodereport"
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
	Folders []nodefolders.Folder

	Terminals bool
	Shell     string
	Paused    bool
	Model     nodeModelAddress
}

var (
	errNodeSettings    = errors.New("browser holds one object with only \"chrome\" (an absolute path) and \"allow_lan\" (true or false)")
	errNodeCLISettings = errors.New("cli holds one object with only \"workdir\" (an absolute path), \"allow_unprompted\" (true or false), \"tunnel_grace\" (1 to 30 minutes) and \"keep_awake\" (\"on\" or \"off\")")
	errNodeFilesShape  = errors.New("files holds one object with only \"max_upload\" and \"max_staging\" (a number of bytes, at least 1 MiB)")
	errNodeConfigShape = errors.New("node.json holds one object with only \"browser\", \"cli\", \"files\", \"folders\", \"home\", \"model\", \"paused\", \"terminal\" and \"updates\"")
	errNodeTerminal    = errors.New("terminal holds one object with only \"on\" (true or false) and, on Windows, \"shell\"")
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
		case "folders":
			settings.Folders, err = parseFoldersSection(raw)
		case "home":
			settings.Home, err = parseHomeSection(raw)
		case "model":
			settings.Model, err = parseModelSection(raw)
		case "paused":
			settings.Paused, err = strictBool(raw, errNodeConfigShape)
		case "terminal":
			settings.Terminals, settings.Shell, err = parseTerminalSection(raw)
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

func parseTerminalSection(data []byte) (bool, string, error) {
	fields, err := strictObject(data, errNodeTerminal)
	if err != nil {
		return false, "", err
	}
	on, err := strictBool(fields["on"], errNodeTerminal)
	if err != nil {
		return false, "", err
	}
	delete(fields, "on")
	var shell string
	if raw, given := fields["shell"]; given {
		if json.Unmarshal(raw, &shell) != nil || !nodeShellAvailable(shell) {
			return false, "", errNodeTerminal
		}
		delete(fields, "shell")
	}
	if len(fields) != 0 {
		return false, "", errNodeTerminal
	}
	return on, shell, nil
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
	if len(s.Folders) > 0 {
		doc["folders"] = foldersDocument(s.Folders)
	}
	if s.Paused {
		doc["paused"] = true
	}
	if s.Model.set() {
		doc["model"] = map[string]any{"program": string(s.Model.Program), "address": s.Model.Address.String()}
	}
	if s.Terminals {
		terminal := map[string]any{"on": true}
		if s.Shell != "" {
			terminal["shell"] = s.Shell
		}
		doc["terminal"] = terminal
	}
	for name, section := range map[string]map[string]any{"browser": browser, "cli": cli, "files": files, "home": home} {
		if len(section) > 0 {
			doc[name] = section
		}
	}
	return doc
}

type nodeSettingKey struct {
	name     string
	set      func(*NodeSettings, string) error
	unset    func(*NodeSettings)
	value    func(NodeSettings) string
	fallback string
}

func (k nodeSettingKey) show(s NodeSettings) string {
	if value := k.value(s); value != "" {
		return value
	}
	return k.fallback
}

const settingNotSet = "not set"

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

func numberText(n int64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

func portsText(ports []int) string {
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
	}, func(s *NodeSettings) { s.Browser.Chrome = "" }, func(s NodeSettings) string { return s.Browser.Chrome }, settingNotSet},
	{"browser.allow_lan", func(s *NodeSettings, v string) (err error) {
		s.Browser.AllowLAN, err = boolSetting(v)
		return err
	}, func(s *NodeSettings) { s.Browser.AllowLAN = false }, func(s NodeSettings) string { return strconv.FormatBool(s.Browser.AllowLAN) }, ""},
	{"cli.workdir", func(s *NodeSettings, v string) error {
		if v == "" {
			return errors.New("the value is an absolute, clean path below the root")
		}
		s.CLI.WorkDir = v
		return ValidNodeWorkDir(v)
	}, func(s *NodeSettings) { s.CLI.WorkDir = "" }, func(s NodeSettings) string { return s.CLI.WorkDir }, settingNotSet},
	{"cli.allow_unprompted", func(s *NodeSettings, v string) (err error) {
		s.CLI.AllowUnprompted, err = boolSetting(v)
		return err
	}, func(s *NodeSettings) { s.CLI.AllowUnprompted = false }, func(s NodeSettings) string { return strconv.FormatBool(s.CLI.AllowUnprompted) }, ""},
	{"cli.tunnel_grace", func(s *NodeSettings, v string) (err error) {
		s.CLI.TunnelGrace, err = strictMinutes([]byte(v))
		if err != nil {
			return errors.New("the value is a whole number of minutes from 1 to 30")
		}
		return nil
	}, func(s *NodeSettings) { s.CLI.TunnelGrace = 0 }, func(s NodeSettings) string { return numberText(int64(s.CLI.TunnelGrace)) }, "10 (default)"},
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
	}, ""},
	{"files.max_upload", func(s *NodeSettings, v string) (err error) {
		s.Files.MaxUpload, err = filesBytesSetting(v)
		return err
	}, func(s *NodeSettings) { s.Files.MaxUpload = 0 }, func(s NodeSettings) string { return numberText(s.Files.MaxUpload) }, strconv.FormatInt(cliworker.DefaultMaxUpload, 10) + " (the default)"},
	{"files.max_staging", func(s *NodeSettings, v string) (err error) {
		s.Files.MaxStaging, err = filesBytesSetting(v)
		return err
	}, func(s *NodeSettings) { s.Files.MaxStaging = 0 }, func(s NodeSettings) string { return numberText(s.Files.MaxStaging) }, strconv.FormatInt(cliworker.DefaultMaxStaging, 10) + " (the default)"},
	{"home.allow_lan", func(s *NodeSettings, v string) (err error) {
		s.Home.AllowLAN, err = boolSetting(v)
		return err
	}, func(s *NodeSettings) { s.Home.AllowLAN = false }, func(s NodeSettings) string { return strconv.FormatBool(s.Home.AllowLAN) }, ""},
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
	}, func(s *NodeSettings) { s.Home.AllowPorts = nil }, func(s NodeSettings) string { return portsText(s.Home.AllowPorts) }, settingNotSet},
	{"updates", func(s *NodeSettings, v string) error {
		if !validUpdates(v) {
			return errNodeUpdates
		}
		s.Updates = v
		return nil
	}, func(s *NodeSettings) { s.Updates = "" }, func(s NodeSettings) string { return s.Updates }, UpdateAuto + " (the default)"},
}

func availableNodeSettingKeys() []nodeSettingKey {
	return slices.DeleteFunc(slices.Clone(nodeSettingKeys), func(k nodeSettingKey) bool { return !nodeSettingAvailable(k.name) })
}

func NodeSettingKeys() []string {
	keys := availableNodeSettingKeys()
	names := make([]string, len(keys))
	for i, key := range keys {
		names[i] = key.name
	}
	return names
}

func (s NodeSettings) Lines() []NodeSettingLine {
	keys := availableNodeSettingKeys()
	lines := make([]NodeSettingLine, len(keys))
	for i, key := range keys {
		lines[i] = NodeSettingLine{Key: key.name, Value: key.show(s)}
	}
	return lines
}

func (s NodeSettings) Report() nodereport.Settings {
	keys := availableNodeSettingKeys()
	report := nodereport.Settings{Settings: make([]nodereport.Setting, len(keys))}
	for i, key := range keys {
		report.Settings[i] = nodereport.Setting{Key: key.name, Value: key.value(s)}
	}
	return report
}

func lookupNodeSetting(key string) (nodeSettingKey, error) {
	keys := availableNodeSettingKeys()
	index := slices.IndexFunc(keys, func(k nodeSettingKey) bool { return k.name == key })
	if index < 0 {
		return nodeSettingKey{}, fmt.Errorf("%q is not a setting; the settings are %s", key, strings.Join(NodeSettingKeys(), ", "))
	}
	return keys[index], nil
}

func applyNodeSetting(settings *NodeSettings, key, value string, unset bool) error {
	setting, err := lookupNodeSetting(key)
	if err != nil {
		return err
	}
	if unset {
		setting.unset(settings)
		return nil
	}
	if err := setting.set(settings, value); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

func renderNodeConfig(settings NodeSettings) ([]byte, error) {
	data, err := json.MarshalIndent(settings.document(), "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if len(data) > nodeConfigMaxBytes {
		return nil, fmt.Errorf("the settings would be larger than %d bytes", nodeConfigMaxBytes)
	}
	if _, err := parseNodeConfig(data); err != nil {
		return nil, err
	}
	return data, nil
}

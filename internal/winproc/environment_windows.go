package winproc

import (
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/windows"
)

func localPath(path string) bool {
	return len(path) > 3 && path[1:3] == `:\` && filepath.IsAbs(path) && filepath.Clean(path) == path && !strings.ContainsAny(path, ";\x00\"") && utf8.ValidString(path)
}

type Environment struct {
	Program, Temp, Config, ConfigKey string
	LocalRelayToken                  string
}

func (e Environment) build(token windows.Token) ([]uint16, error) {
	if !localPath(e.Program) || !localPath(e.Temp) {
		return nil, ErrLaunch
	}
	switch e.ConfigKey {
	case "CLAUDE_CONFIG_DIR", "CODEX_HOME", "GROK_HOME":
		if !localPath(e.Config) {
			return nil, ErrLaunch
		}
	case "":
		if e.Config != "" {
			return nil, ErrLaunch
		}
	default:
		return nil, ErrLaunch
	}
	root, err := windows.GetWindowsDirectory()
	if err != nil || !localPath(root) {
		return nil, ErrLaunch
	}
	sys, err := windows.GetSystemDirectory()
	if err != nil || !localPath(sys) {
		return nil, ErrLaunch
	}
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	account, _, _, err := user.User.Sid.LookupAccount("")
	if err != nil {
		return nil, err
	}
	dirs := map[string]*windows.KNOWNFOLDERID{
		"USERPROFILE": windows.FOLDERID_Profile, "LOCALAPPDATA": windows.FOLDERID_LocalAppData, "APPDATA": windows.FOLDERID_RoamingAppData,
		"ProgramFiles": windows.FOLDERID_ProgramFiles, "ProgramFiles(x86)": windows.FOLDERID_ProgramFilesX86, "ProgramData": windows.FOLDERID_ProgramData,
	}
	vars := map[string]string{
		"SystemRoot": root, "windir": root, "SystemDrive": root[:2], "ComSpec": filepath.Join(sys, "cmd.exe"), "PATHEXT": ".COM;.EXE;.BAT;.CMD",
		"USERNAME": account, "TEMP": e.Temp, "TMP": e.Temp,
	}
	for name, id := range dirs {
		path, err := token.KnownFolderPath(id, 0)
		if err != nil || !localPath(path) {
			return nil, ErrLaunch
		}
		vars[name] = path
	}
	vars["HOMEDRIVE"] = vars["USERPROFILE"][:2]
	vars["HOMEPATH"] = vars["USERPROFILE"][2:]
	vars["PATH"] = strings.Join([]string{sys, root, filepath.Dir(e.Program), filepath.Join(vars["ProgramFiles"], "Git", "cmd")}, ";")
	if e.ConfigKey != "" {
		vars[e.ConfigKey] = e.Config
	}
	if e.ConfigKey == "GROK_HOME" {
		vars["GROK_DISABLE_AUTOUPDATER"] = "1"
	}
	if e.LocalRelayToken != "" {
		if _, err := hex.DecodeString(e.LocalRelayToken); err != nil || len(e.LocalRelayToken) != 64 || e.ConfigKey == "" {
			return nil, ErrLaunch
		}
		vars["TASKTO_TOOLS_TOKEN"] = e.LocalRelayToken
	}
	var entries []string
	for name := range vars {
		entries = append(entries, name)
	}
	slices.SortFunc(entries, func(a, b string) int { return strings.Compare(strings.ToUpper(a), strings.ToUpper(b)) })
	var block []uint16
	for _, entry := range entries {
		item, err := windows.UTF16FromString(entry + "=" + vars[entry])
		if err != nil {
			return nil, ErrLaunch
		}
		block = append(block, item...)
	}
	return append(block, 0), nil
}

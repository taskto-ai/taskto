package nodes

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	nodeCLISettingsFile     = "cli.json"
	nodeCLISettingsMaxBytes = 4 << 10
)

type NodeCLISettings struct {
	WorkDir         string
	AllowUnprompted bool
}

var errNodeCLISettings = errors.New("cli.json is not valid: it holds one object with only \"workdir\" (an absolute path) and \"allow_unprompted\" (true or false)")

func ValidNodeWorkDir(path string) error {
	if path == "" {
		return nil
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) || path == "/" {
		return errors.New("--workdir takes an absolute, clean path below the root")
	}
	return nil
}

func LoadNodeCLISettings(state *os.Root) (NodeCLISettings, error) {
	data, found, err := readStateFile(state, nodeCLISettingsFile, "cli.json", nodeCLISettingsMaxBytes)
	if err != nil || !found {
		return NodeCLISettings{}, err
	}
	fields, err := strictObject(data)
	if err != nil {
		return NodeCLISettings{}, errNodeCLISettings
	}
	var settings NodeCLISettings
	for name, raw := range fields {
		switch name {
		case "workdir":
			if json.Unmarshal(raw, &settings.WorkDir) != nil || settings.WorkDir == "" {
				return NodeCLISettings{}, errNodeCLISettings
			}
			if err := ValidNodeWorkDir(settings.WorkDir); err != nil {
				return NodeCLISettings{}, fmt.Errorf("cli.json: %w", err)
			}
		case "allow_unprompted":
			switch string(raw) {
			case "true":
				settings.AllowUnprompted = true
			case "false":
			default:
				return NodeCLISettings{}, errNodeCLISettings
			}
		default:
			return NodeCLISettings{}, errNodeCLISettings
		}
	}
	return settings, nil
}

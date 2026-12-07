package nodes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"unicode/utf8"
)

const (
	nodeSettingsFile     = "browser.json"
	nodeSettingsMaxBytes = 4 << 10
)

type NodeBrowserSettings struct {
	Chrome   string
	AllowLAN bool
}

var errNodeSettings = errors.New("browser.json is not valid: it holds one object with only \"chrome\" (an absolute path) and \"allow_lan\" (true or false)")

func LoadNodeBrowserSettings(state *os.Root) (NodeBrowserSettings, error) {
	data, found, err := readStateFile(state, nodeSettingsFile, "browser.json", nodeSettingsMaxBytes)
	if err != nil || !found {
		return NodeBrowserSettings{}, err
	}
	fields, err := strictObject(data)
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
				return NodeBrowserSettings{}, fmt.Errorf("browser.json: %w", err)
			}
		case "allow_lan":
			switch string(raw) {
			case "true":
				settings.AllowLAN = true
			case "false":
			default:
				return NodeBrowserSettings{}, errNodeSettings
			}
		default:
			return NodeBrowserSettings{}, errNodeSettings
		}
	}
	return settings, nil
}

func strictObject(data []byte) (map[string]json.RawMessage, error) {
	if !utf8.Valid(data) {
		return nil, errNodeSettings
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return nil, errNodeSettings
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		key, err := dec.Token()
		name, isString := key.(string)
		if err != nil || !isString {
			return nil, errNodeSettings
		}
		if _, repeated := fields[name]; repeated {
			return nil, errNodeSettings
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, errNodeSettings
		}
		fields[name] = raw
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return nil, errNodeSettings
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errNodeSettings
	}
	return fields, nil
}

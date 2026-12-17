package nodes

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

var errNodeUpdates = errors.New("updates is \"auto\", \"notify\" or \"off\"")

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

type NodeSettingLine struct {
	Key   string
	Value string
}

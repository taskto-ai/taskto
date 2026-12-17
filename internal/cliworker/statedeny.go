package cliworker

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

var stateDenyFields = []string{"file_path", "path", "notebook_path", "pattern", "glob"}

func literalPrefix(value string) string {
	cut := strings.IndexAny(value, "*?[{")
	if cut < 0 {
		return value
	}
	return filepath.Dir(value[:cut] + "x")
}

func touchesState(tool string, input json.RawMessage, work, state string) bool {
	if state == "" {
		return false
	}
	if kind := hookActionKind(tool); kind != ActionRead && kind != ActionEdit {
		return false
	}
	var fields map[string]any
	if json.Unmarshal(input, &fields) != nil {
		return true
	}
	for _, key := range stateDenyFields {
		value, present := fields[key]
		if !present {
			continue
		}
		text, ok := value.(string)
		if !ok {
			return true
		}
		if text == "" {
			continue
		}
		path := literalPrefix(text)
		if !filepath.IsAbs(path) {
			path = filepath.Join(work, path)
		}
		candidates := []string{filepath.Clean(path)}
		if real, err := resolveExisting(candidates[0]); err == nil {
			candidates = append(candidates, real)
		}
		for _, candidate := range candidates {
			if within(candidate, state) && !within(candidate, work) {
				return true
			}
		}
	}
	return false
}

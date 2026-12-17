package nodes

import (
	"bytes"
	"encoding/xml"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const plutilProgram = "/usr/bin/plutil"

var (
	jobPathLine       = regexp.MustCompile(`(?m)^\tpath = (.+)$`)
	jobArgumentsBlock = regexp.MustCompile(`(?m)^\targuments = \{\n((?:\t\t[^\n]+\n)+)\t\}$`)
)

func runPlutil(args ...string) (string, error) {
	if len(args) != 6 || strings.Join(args[:5], " ") != "-convert xml1 -o - --" || !filepath.IsAbs(args[5]) || strings.ContainsAny(args[5], "\x00\n") {
		return "", errToolRefused
	}
	return runClosedTool(plutilProgram, args)
}

func nextPlistStart(d *xml.Decoder) (xml.StartElement, bool, error) {
	for {
		token, err := d.Token()
		if err != nil {
			return xml.StartElement{}, false, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			return t, true, nil
		case xml.EndElement:
			return xml.StartElement{}, false, nil
		}
	}
}

func plistValue(d *xml.Decoder, start xml.StartElement) (any, error) {
	switch start.Name.Local {
	case "string":
		var text string
		err := d.DecodeElement(&text, &start)
		return text, err
	case "array":
		var items []any
		for {
			child, found, err := nextPlistStart(d)
			if err != nil || !found {
				return items, err
			}
			item, err := plistValue(d, child)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
	case "dict":
		entries := map[string]any{}
		for {
			key, found, err := nextPlistStart(d)
			if err != nil || !found {
				return entries, err
			}
			var name string
			if key.Name.Local != "key" || d.DecodeElement(&name, &key) != nil {
				return nil, errDoctorCheck
			}
			value, found, err := nextPlistStart(d)
			if err != nil || !found {
				return nil, errDoctorCheck
			}
			if _, twice := entries[name]; twice {
				return nil, errDoctorCheck
			}
			if entries[name], err = plistValue(d, value); err != nil {
				return nil, err
			}
		}
	}
	return nil, d.Skip()
}

func plistExecutable(data []byte) (string, bool, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	root, found, err := nextPlistStart(d)
	if err != nil || !found || root.Name.Local != "plist" {
		return "", false, errDoctorCheck
	}
	top, found, err := nextPlistStart(d)
	if err != nil || !found {
		return "", false, errDoctorCheck
	}
	value, err := plistValue(d, top)
	if err != nil {
		return "", false, errDoctorCheck
	}
	job, _ := value.(map[string]any)
	if program, ok := job["Program"].(string); ok {
		return program, true, nil
	}
	if arguments, ok := job["ProgramArguments"].([]any); ok && len(arguments) > 0 {
		if program, ok := arguments[0].(string); ok {
			return program, true, nil
		}
	}
	return "", false, nil
}

func (h macDoctorHost) sessionJobIsInstalled(printed string) bool {
	paths := jobPathLine.FindAllStringSubmatch(printed, -1)
	programs := jobProgramLine.FindAllStringSubmatch(printed, -1)
	blocks := jobArgumentsBlock.FindAllStringSubmatch(printed, -1)
	if len(paths) != 1 || len(programs) != 1 || len(blocks) != 1 {
		return false
	}
	var arguments []string
	for _, line := range strings.Split(strings.TrimSuffix(blocks[0][1], "\n"), "\n") {
		arguments = append(arguments, strings.TrimPrefix(line, "\t\t"))
	}
	plist := paths[0][1]
	return (plist == h.paths.sessionPlist || plist == canonicalInstallPath(h.paths.sessionPlist)) && programs[0][1] == h.paths.program &&
		slices.Equal(arguments, []string{h.paths.program, "node", "run"})
}

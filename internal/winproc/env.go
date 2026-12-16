package winproc

import (
	"slices"
	"strings"
)

var inherited = []string{
	"SystemRoot", "windir", "SystemDrive", "ComSpec", "PATHEXT", "USERNAME", "USERPROFILE",
	"HOMEDRIVE", "HOMEPATH", "LOCALAPPDATA", "APPDATA", "ProgramFiles", "ProgramFiles(x86)", "ProgramData",
}

func InheritedNames() []string { return slices.Clone(inherited) }

type EnvSpec struct {
	Temp  string
	Path  []string
	Extra []string
}

func BuildEnv(get func(string) string, spec EnvSpec) []string {
	vars := map[string]string{}
	set := func(name, value string) {
		for existing := range vars {
			if strings.EqualFold(existing, name) {
				delete(vars, existing)
			}
		}
		vars[name] = value
	}
	for _, name := range inherited {
		if value := get(name); value != "" {
			set(name, value)
		}
	}
	if spec.Temp != "" {
		set("TEMP", spec.Temp)
		set("TMP", spec.Temp)
	}
	if len(spec.Path) > 0 {
		set("PATH", strings.Join(spec.Path, ";"))
	}
	for _, kv := range spec.Extra {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || name == "" || strings.ContainsRune(name, 0) {
			continue
		}
		if reserved(name) {
			continue
		}
		set(name, value)
	}
	out := make([]string, 0, len(vars))
	for name, value := range vars {
		out = append(out, name+"="+value)
	}
	slices.SortFunc(out, func(a, b string) int {
		return strings.Compare(strings.ToUpper(a), strings.ToUpper(b))
	})
	return out
}

func reserved(name string) bool {
	for _, fixed := range []string{"TEMP", "TMP", "PATH"} {
		if strings.EqualFold(name, fixed) {
			return true
		}
	}
	return false
}

func FixedPath(get func(string) string) []string {
	var dirs []string
	root := get("SystemRoot")
	if root != "" {
		dirs = append(dirs, root+`\System32`, root, root+`\System32\Wbem`)
	}
	if files := get("ProgramFiles"); files != "" {
		dirs = append(dirs, files+`\Git\cmd`)
	}
	return dirs
}

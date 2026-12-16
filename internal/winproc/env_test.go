package winproc_test

import (
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/winproc"
)

func fakeHost() map[string]string {
	return map[string]string{
		"SystemRoot": `C:\Windows`, "windir": `C:\Windows`, "SystemDrive": "C:", "ComSpec": `C:\Windows\System32\cmd.exe`,
		"PATHEXT": ".EXE;.CMD", "USERNAME": "person", "USERPROFILE": `C:\Users\person`, "HOMEDRIVE": "C:",
		"HOMEPATH": `\Users\person`, "LOCALAPPDATA": `C:\Users\person\AppData\Local`, "APPDATA": `C:\Users\person\AppData\Roaming`,
		"ProgramFiles": `C:\Program Files`, "ProgramFiles(x86)": `C:\Program Files (x86)`, "ProgramData": `C:\ProgramData`,
		"TASKTO_TOOLS_TOKEN": "secret", "AWS_SECRET_ACCESS_KEY": "secret", "PATH": `C:\evil`, "TEMP": `C:\Users\person\Temp`,
		"TMP": `C:\Users\person\Temp`, "GITHUB_TOKEN": "secret", "SESSIONNAME": "Console",
	}
}

func lookup(host map[string]string) func(string) string {
	return func(name string) string {
		for k, v := range host {
			if strings.EqualFold(k, name) {
				return v
			}
		}
		return ""
	}
}

func names(env []string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func TestTheEnvironmentIsExactlyTheClosedList(t *testing.T) {
	host := fakeHost()
	env := winproc.BuildEnv(lookup(host), winproc.EnvSpec{Temp: `C:\turn\tmp`, Path: winproc.FixedPath(lookup(host))})
	want := append(winproc.InheritedNames(), "PATH", "TEMP", "TMP")
	slices.Sort(want)
	if got := names(env); !slices.Equal(got, want) {
		t.Fatalf("names = %q, want %q", got, want)
	}
	for _, kv := range env {
		if strings.Contains(kv, "secret") || strings.Contains(kv, `C:\evil`) || strings.Contains(kv, `Users\person\Temp`) {
			t.Errorf("the environment carries %q", kv)
		}
	}
}

func TestTheClosedListIsFixed(t *testing.T) {
	want := []string{"SystemRoot", "windir", "SystemDrive", "ComSpec", "PATHEXT", "USERNAME", "USERPROFILE", "HOMEDRIVE",
		"HOMEPATH", "LOCALAPPDATA", "APPDATA", "ProgramFiles", "ProgramFiles(x86)", "ProgramData"}
	if got := winproc.InheritedNames(); !slices.Equal(got, want) {
		t.Fatalf("inherited = %q", got)
	}
}

func TestADuplicateThatDiffersOnlyInCaseNeverSurvives(t *testing.T) {
	host := fakeHost()
	host["SYSTEMROOT"] = `C:\Other`
	delete(host, "windir")
	env := winproc.BuildEnv(lookup(host), winproc.EnvSpec{Extra: []string{"claude_config_dir=one", "CLAUDE_CONFIG_DIR=two", "temp=elsewhere", "Path=elsewhere"}})
	seen := map[string]int{}
	for _, name := range names(env) {
		seen[strings.ToUpper(name)]++
	}
	for name, n := range seen {
		if n != 1 {
			t.Errorf("%s appears %d times", name, n)
		}
	}
	for _, kv := range env {
		if strings.HasPrefix(strings.ToUpper(kv), "CLAUDE_CONFIG_DIR=") && !strings.HasSuffix(kv, "=two") {
			t.Errorf("the last extra must win: %q", kv)
		}
		if strings.HasPrefix(strings.ToUpper(kv), "TEMP=") || strings.HasPrefix(strings.ToUpper(kv), "PATH=") {
			t.Errorf("an extra changed %q", kv)
		}
	}
}

func TestOnlyTheTurnsTempAndTheFixedPathAreSet(t *testing.T) {
	host := fakeHost()
	env := winproc.BuildEnv(lookup(host), winproc.EnvSpec{Temp: `C:\turn\tmp`, Path: []string{`C:\a`, `C:\b`}})
	if !slices.Contains(env, `TEMP=C:\turn\tmp`) || !slices.Contains(env, `TMP=C:\turn\tmp`) || !slices.Contains(env, `PATH=C:\a;C:\b`) {
		t.Fatalf("env = %q", env)
	}
	if got := winproc.FixedPath(lookup(host)); len(got) != 4 || got[0] != `C:\Windows\System32` || got[3] != `C:\Program Files\Git\cmd` {
		t.Fatalf("fixed path = %q", got)
	}
	if got := winproc.FixedPath(func(string) string { return "" }); len(got) != 0 {
		t.Fatalf("fixed path with nothing = %q", got)
	}
}

func TestExtrasWithoutAnEqualsSignOrAName(t *testing.T) {
	env := winproc.BuildEnv(lookup(nil), winproc.EnvSpec{Extra: []string{"NOEQUALS", "=x", "OK=1"}})
	if !slices.Equal(env, []string{"OK=1"}) {
		t.Fatalf("env = %q", env)
	}
}

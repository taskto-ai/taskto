package mail

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

type webLocale struct {
	sections []string
	pages    []string
}

func readJSON(t *testing.T, path string, into any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func loadWebLocale(t *testing.T, tag string) webLocale {
	t.Helper()
	dir := filepath.Join("..", "..", "web", "src", "i18n", "locales", tag)
	var shell struct {
		Shell struct {
			Sections map[string]string `json:"sections"`
		} `json:"shell"`
	}
	readJSON(t, filepath.Join(dir, "shell.json"), &shell)
	var tabs struct {
		Settings struct {
			Tabs map[string]string `json:"tabs"`
		} `json:"settings"`
	}
	readJSON(t, filepath.Join(dir, "settings", "tabs.json"), &tabs)
	var groups struct {
		Settings struct {
			Groups map[string]string `json:"groups"`
		} `json:"settings"`
	}
	readJSON(t, filepath.Join(dir, "settings", "groups.json"), &groups)
	var scope struct {
		Settings struct {
			Scope map[string]string `json:"scope"`
		} `json:"settings"`
	}
	readJSON(t, filepath.Join(dir, "settings", "scope.json"), &scope)
	var server struct {
		Settings struct {
			Server struct {
				Groups map[string]string `json:"groups"`
			} `json:"server"`
		} `json:"settings"`
	}
	readJSON(t, filepath.Join(dir, "settings", "server.json"), &server)

	var out webLocale
	for _, key := range []string{"settings", "admin", "server"} {
		label := shell.Shell.Sections[key]
		if label == "" {
			t.Fatalf("%s: no section %q", tag, key)
		}
		out.sections = append(out.sections, label)
	}
	for _, m := range []map[string]string{tabs.Settings.Tabs, groups.Settings.Groups, server.Settings.Server.Groups} {
		for _, label := range m {
			out.pages = append(out.pages, label)
		}
	}
	named := regexp.MustCompile(`^(your|workspace)[A-Z]`)
	for key, label := range scope.Settings.Scope {
		if named.MatchString(key) {
			out.pages = append(out.pages, label)
		}
	}
	return out
}

func startsWithAny(s string, labels []string) bool {
	for _, label := range labels {
		after, ok := strings.CutPrefix(s, label)
		if !ok {
			continue
		}
		if r, _ := utf8.DecodeRuneInString(after); after == "" || !unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

func pathProblems(l webLocale, text string) []string {
	var problems []string
	for _, section := range l.sections {
		rest := text
		for {
			i := strings.Index(rest, section)
			if i < 0 {
				break
			}
			rest = rest[i+len(section):]
			if after, ok := strings.CutPrefix(rest, " → "); ok {
				if !startsWithAny(after, l.pages) {
					problems = append(problems, section+" → "+after[:min(len(after), 30)])
				}
				continue
			}
			if after, ok := strings.CutPrefix(rest, ", "); ok {
				if r, _ := utf8.DecodeRuneInString(after); unicode.IsUpper(r) {
					problems = append(problems, section+", "+after[:min(len(after), 30)])
				}
			}
			for _, lead := range []string{" under ", ", in ", ", em "} {
				if after, ok := strings.CutPrefix(rest, lead); ok && startsWithAny(after, l.pages) {
					problems = append(problems, section+lead+after[:min(len(after), 30)])
				}
			}
		}
	}
	return problems
}

func TestMailPathsNameAPageOfThatSection(t *testing.T) {
	c := DefaultCatalog()
	checked := 0
	for _, tag := range []string{"en", "pt-BR"} {
		l := loadWebLocale(t, tag)
		f := c.langs[tag]
		for name, m := range f.Messages {
			texts := append([]string{m.Subject, m.Title, m.Action}, m.Paragraphs...)
			for _, text := range texts {
				if strings.Contains(text, " → ") {
					checked++
				}
				for _, problem := range pathProblems(l, text) {
					t.Errorf("%s %s: %q", tag, name, problem)
				}
			}
		}
	}
	if checked < 20 {
		t.Fatalf("only %d paths in the mail templates", checked)
	}
}

func TestPathProblemsFindsWhatIsWrong(t *testing.T) {
	l := loadWebLocale(t, "en")
	for _, text := range []string{
		"Open Settings → Notifications.",
		"Turned on in Settings, Notifications.",
		"Turned on in Settings under Your computers.",
	} {
		if len(pathProblems(l, text)) == 0 {
			t.Errorf("%q isn't refused", text)
		}
	}
	for _, text := range []string{
		"Turned on in Settings → Notification settings.",
		"Review it in Workspace admin → App requests.",
		"Set it in Server admin → Address and email.",
	} {
		if p := pathProblems(l, text); len(p) != 0 {
			t.Errorf("%q: %v", text, p)
		}
	}
}

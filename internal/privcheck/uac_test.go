package privcheck_test

import (
	"errors"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/privcheck"
)

type fakeRegistry struct {
	values map[string]uint32
	fail   string
}

func (r fakeRegistry) DWord(path, name string) (uint32, bool, error) {
	if r.fail == name {
		return 0, false, errors.New("access denied")
	}
	if path != `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System` {
		return 0, false, nil
	}
	v, ok := r.values[name]
	return v, ok, nil
}

func TestUACSettings(t *testing.T) {
	cases := []struct {
		name   string
		values map[string]uint32
		admin  bool
		want   string
	}{
		{"the defaults", map[string]uint32{"EnableLUA": 1, "ConsentPromptBehaviorAdmin": 5}, true, ""},
		{"nothing set", nil, true, ""},
		{"secure desktop prompts", map[string]uint32{"EnableLUA": 1, "ConsentPromptBehaviorAdmin": 2}, true, ""},
		{"credentials prompt", map[string]uint32{"EnableLUA": 1, "ConsentPromptBehaviorAdmin": 1}, true, ""},
		{"UAC off", map[string]uint32{"EnableLUA": 0, "ConsentPromptBehaviorAdmin": 5}, true, "EnableLUA"},
		{"silent elevation", map[string]uint32{"EnableLUA": 1, "ConsentPromptBehaviorAdmin": 0}, true, "ConsentPromptBehaviorAdmin"},
		{"UAC off for a standard user", map[string]uint32{"EnableLUA": 0}, false, ""},
		{"silent elevation for a standard user", map[string]uint32{"ConsentPromptBehaviorAdmin": 0}, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, err := privcheck.ReadUAC(fakeRegistry{values: c.values})
			if err != nil {
				t.Fatal(err)
			}
			got := privcheck.UACProblems(s, c.admin)
			if c.want == "" && len(got) != 0 {
				t.Fatalf("problems = %q", got)
			}
			if c.want != "" && (len(got) != 1 || !strings.Contains(got[0], c.want)) {
				t.Fatalf("problems = %q, want one mentioning %q", got, c.want)
			}
		})
	}
}

func TestUACSettingsThatCannotBeReadFailClosed(t *testing.T) {
	for _, name := range []string{"EnableLUA", "ConsentPromptBehaviorAdmin"} {
		if _, err := privcheck.ReadUAC(fakeRegistry{fail: name}); !errors.Is(err, privcheck.ErrUACUnreadable) {
			t.Errorf("reading with %s failing = %v", name, err)
		}
	}
}

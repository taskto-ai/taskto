package nodeactivity

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAReportHoldsKindsNamesAndTimesOnly(t *testing.T) {
	fields := func(v any) []string {
		var names []string
		for f := range reflect.TypeOf(v).Fields() {
			names = append(names, f.Tag.Get("json"))
		}
		return names
	}
	if got := fields(Report{}); !slices.Equal(got, []string{"paused", "running"}) {
		t.Errorf("a report holds %q", got)
	}
	if got := fields(Item{}); !slices.Equal(got, []string{"kind", "name,omitempty", "since,omitempty"}) {
		t.Errorf("an item holds %q", got)
	}
	began := time.UnixMilli(5000)
	report := New(true, []Item{{Kind: Browser, Name: "personal"}, At(Turn, "codex", began), At(Turn, "claude", began.Add(-time.Second)), {Kind: Turn, Name: "Fix the salary table"}, {Kind: "secret"}})
	line, err := report.Line()
	if err != nil {
		t.Fatal(err)
	}
	want := `taskto-activity {"paused":true,"running":[{"kind":"turn","name":"claude","since":4000},{"kind":"turn","name":"codex","since":5000},{"kind":"browser","name":"personal"}]}` + "\n"
	if string(line) != want {
		t.Fatalf("%s", line)
	}
	back, ok := Parse(strings.TrimSuffix(string(line), "\n"))
	if !ok || !reflect.DeepEqual(back, report) {
		t.Fatalf("%+v %v", back, ok)
	}
}

func TestTheLongestReportIsOneLine(t *testing.T) {
	report := New(false, slices.Repeat([]Item{{Kind: Terminal, Name: strings.Repeat("a", 16), Since: 1 << 53}}, 3*MaxItems))
	line, err := report.Line()
	if err != nil || len(report.Running) != MaxItems || len(line) > MaxLine {
		t.Fatalf("%d items in %d bytes: %v", len(report.Running), len(line), err)
	}
}

func TestOtherOutputIsNotAReport(t *testing.T) {
	many, _ := json.Marshal(Report{Running: slices.Repeat([]Item{{Kind: Turn}}, MaxItems+1)})
	for _, line := range []string{
		"", "taskto node: connected", `{"paused":true,"running":[]}`, prefix, prefix + "null x", prefix + `{"paused":true} {}`,
		prefix + `{"paused":true,"prompt":"x"}`, prefix + `{"running":[{"kind":"other"}]}`,
		prefix + `{"running":[{"kind":"turn","name":"A title"}]}`, prefix + `{"running":[{"kind":"turn","since":-1}]}`,
		prefix + string(many), prefix + strings.Repeat(" ", MaxLine) + `{}`,
	} {
		if r, ok := Parse(line); ok {
			t.Errorf("%.60q was read as %+v", line, r)
		}
	}
}

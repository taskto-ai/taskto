package nodereport

import (
	"bytes"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodeactivity"
)

func names(v any) []string {
	var tags []string
	for f := range reflect.TypeOf(v).Fields() {
		tags = append(tags, f.Tag.Get("json"))
	}
	return tags
}

func TestEveryReplyHoldsOnlyTheFieldsOfItsList(t *testing.T) {
	for _, c := range []struct {
		shape any
		want  string
	}{
		{Pairing{}, "phrase"},
		{PairingAccount{}, "state account"},
		{Doctor{}, "ok checks status"},
		{Check{}, "code result what note fix"},
		{Status{}, "state tunnel,omitempty written,omitempty"},
		{Folders{}, "folders"},
		{Folder{}, "id mode label path"},
		{Terminal{}, "on shell"},
		{Model{}, "on program address key context,omitempty tools,omitempty images,omitempty"},
		{ModelCheck{}, "state models"},
		{Settings{}, "settings"},
		{Setting{}, "key value"},
		{SignIns{}, "clis"},
		{SignIn{}, "cli installed state"},
		{Service{}, "state active running"},
		{Work{}, "running"},
		{SudoRules{}, "state list rules defaults docker reasons"},
	} {
		if got := names(c.shape); !slices.Equal(got, strings.Fields(c.want)) {
			t.Errorf("%T holds %q, want %q", c.shape, got, c.want)
		}
	}
}

func same[T Reply](t *testing.T, reply T, want string) {
	t.Helper()
	var out bytes.Buffer
	if err := Write(&out, reply); err != nil || out.String() != want+"\n" {
		t.Errorf("%T was written as %q: %v", reply, out.String(), err)
	}
	for _, end := range []string{"\n", "\r\n", ""} {
		if back, err := Read[T](want + end); err != nil || !reflect.DeepEqual(back, reply) {
			t.Errorf("%T was read back as %+v: %v", reply, back, err)
		}
	}
}

func TestWhatIsWrittenIsReadBack(t *testing.T) {
	same(t, Pairing{"one two three"}, `{"phrase":"one two three"}`)
	same(t, PairingAccount{CodeValid, "a+b@example.com"}, `{"state":"valid","account":"a+b@example.com"}`)
	same(t, PairingAccount{State: CodeRefused}, `{"state":"refused","account":""}`)
	same(t, PairingAccount{State: CodeUnsupported}, `{"state":"unsupported","account":""}`)
	same(t, Doctor{true, []Check{{"program", "ok", "it is yours", "", ""}}, Status{State: "missing"}},
		`{"ok":true,"checks":[{"code":"program","result":"ok","what":"it is yours","note":"","fix":""}],"status":{"state":"missing"}}`)
	same(t, Folders{[]Folder{}}, `{"folders":[]}`)
	same(t, Folders{[]Folder{{"f1", ReadWrite, "A\tB", "/home/x/<a>"}}}, `{"folders":[{"id":"f1","mode":"read-write","label":"A\tB","path":"/home/x/\u003ca\u003e"}]}`)
	same(t, Terminal{true, "pwsh"}, `{"on":true,"shell":"pwsh"}`)
	same(t, Model{}, `{"on":false,"program":"","address":"","key":false}`)
	same(t, Model{On: true, Program: "lmstudio", Address: "127.0.0.1:1234", Key: true}, `{"on":true,"program":"lmstudio","address":"127.0.0.1:1234","key":true}`)
	same(t, Model{On: true, Program: "other", Address: "127.0.0.1:8080", Context: 65536, Tools: true}, `{"on":true,"program":"other","address":"127.0.0.1:8080","key":false,"context":65536,"tools":true}`)
	same(t, ModelCheck{ModelAnswers, 0}, `{"state":"answers","models":0}`)
	same(t, ModelCheck{ModelSilent, 0}, `{"state":"unreachable","models":0}`)
	same(t, Settings{[]Setting{{"updates", ""}}}, `{"settings":[{"key":"updates","value":""}]}`)
	same(t, SignIns{[]SignIn{{"claude", true, SignedIn}}}, `{"clis":[{"cli":"claude","installed":true,"state":"signed_in"}]}`)
}

func TestTheServiceAnswerIsReadStrictly(t *testing.T) {
	same(t, Service{ServiceNone, false, []nodeactivity.Item{}}, `{"state":"none","active":false,"running":[]}`)
	same(t, Service{ServiceUser, true, []nodeactivity.Item{{Kind: nodeactivity.Turn, Name: "claude"}}}, `{"state":"user","active":true,"running":[{"kind":"turn","name":"claude"}]}`)
	refused[Service](t, `{"state":"user"}`, `{"state":"other","active":false,"running":[]}`, `{"state":"user","active":true,"running":null}`,
		`{"state":"none","active":true,"running":[]}`, `{"state":"protected","active":false,"running":[{"kind":"turn"}]}`,
		`{"state":"user","active":true,"running":[{"kind":"other"}]}`, `{"state":"user","active":true,"running":[],"path":"/x"}`)
}

func TestTheRunningWorkIsReadStrictly(t *testing.T) {
	same(t, Work{[]nodeactivity.Item{}}, `{"running":[]}`)
	same(t, Work{[]nodeactivity.Item{{Kind: nodeactivity.Job}}}, `{"running":[{"kind":"job"}]}`)
	refused[Work](t, ``, `{}`, `[]`, `{"running":null}`, `{"running":[{"kind":"other"}]}`, `{"running":[],"state":"none"}`)
}

func refused[T Reply](t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if reply, err := Read[T](text); !errors.Is(err, ErrReply) {
			t.Errorf("%.80q was read as %+v", text, reply)
		}
	}
}

func TestAnythingElseIsRefused(t *testing.T) {
	refused[Pairing](t, "", "null", "{}", "one two three", `{"phrase":""}`, `{"phrase":"one"}`, `{"phrase":"one two three","code":"x"}`,
		`{"phrase":"one two three"} {}`, `{"phrase":"one two three","phrase":"four five six"}`, `{"PHRASE":"one two three"}`,
		`{"phrase":"<b>one</b> two"}`, "Paired.\n"+`{"phrase":"one two three"}`, `{"phrase":"one two three"}`+strings.Repeat("\n", MaxReply))
	refused[PairingAccount](t, "{}", `{"account":"a@example.com"}`, `{"state":"valid","account":""}`, `{"state":"refused","account":"a@example.com"}`,
		`{"state":"used","account":""}`, `{"state":"valid","account":"a@example.com","name":"A"}`, "{\"state\":\"valid\",\"account\":\"a\u202e@example.com\"}",
		`{"state":"valid","account":"a@example.com (yours)"}`, `{"state":"valid","account":"`+strings.Repeat("a", 321)+`"}`)
	refused[Doctor](t, `{"ok":true}`, `{"ok":true,"checks":[],"status":{"state":"missing"}}`,
		`{"ok":true,"checks":[{"code":"a","result":"fine","what":"x","note":"","fix":""}],"status":{"state":"missing"}}`,
		`{"ok":true,"checks":[{"code":"a","result":"ok","what":"x","note":""}],"status":{"state":"missing"}}`,
		`{"ok":true,"checks":[{"code":"a","result":"ok","what":"x\u001b[2J","note":"","fix":""}],"status":{"state":"missing"}}`,
		`{"ok":true,"checks":[{"code":"a","result":"ok","what":"x","note":"","fix":""},{"code":"a","result":"ok","what":"x","note":"","fix":""}],"status":{"state":"missing"}}`)
	refused[Folders](t, `{"folders":null}`, `{}`, `[]`, `{"folders":[{"id":"","mode":"read-only","label":"","path":"/a"}]}`,
		`{"folders":[{"id":"a","mode":"write","label":"","path":"/a"}]}`, `{"folders":[{"id":"a","mode":"read-only","path":"/a"}]}`)
	refused[Terminal](t, "on", `{"on":"true","shell":""}`, `{"on":true}`, `{"on":false,"shell":"cmd"}`, `{"on":true,"shell":"cmd /k"}`)
	refused[ModelCheck](t, "answers", `{"state":"answers"}`, `{"state":"answers","models":-1}`, `{"state":"off","models":1}`, `{"state":"new","models":0}`)
	refused[Model](t, "on", `{"on":false}`, `{"on":true,"program":"","address":"127.0.0.1:1","key":false}`, `{"on":true,"program":"ollama","address":"","key":false}`,
		`{"on":false,"program":"ollama","address":"","key":false}`, `{"on":true,"program":"ollama","address":"127.0.0.1:1","key":"secret"}`, `{"on":true,"program":"a b","address":"127.0.0.1:1","key":false}`,
		`{"on":true,"program":"other","address":"127.0.0.1:1","key":false,"context":-1}`, `{"on":true,"program":"other","address":"127.0.0.1:1","key":false,"tools":false}`, `{"on":false,"program":"","address":"","key":false,"tools":true}`)
	refused[Settings](t, `{"settings":[]}`, `{"settings":[{"key":"updates"}]}`, `{"settings":[{"key":"updates","value":true}]}`, `{"settings":[{"key":"UP DATES","value":""}]}`)
	refused[SignIns](t, `{"clis":[]}`, `{"clis":[{"cli":"claude","installed":true,"state":"signed in"}]}`,
		`{"clis":[{"cli":"claude","installed":true,"state":"signed_in","account":"x"}]}`, `{"clis":[{"cli":"claude","installed":null,"state":"unknown"}]}`)
}

func TestAReplyTheAppWouldRefuseIsNotWritten(t *testing.T) {
	var out bytes.Buffer
	if err := Write(&out, Pairing{}); !errors.Is(err, ErrReply) || out.Len() != 0 {
		t.Fatalf("%v %q", err, out.String())
	}
}

func TestAListOfSudoRulesIsWholeOrRefused(t *testing.T) {
	mark := strings.Repeat("0a", 32)
	none := []string{}
	same(t, SudoRules{State: SudoNew, List: mark, Rules: []string{"(root) NOPASSWD: /usr/bin/x"}, Defaults: none, Docker: true, Reasons: none},
		`{"state":"new","list":"`+mark+`","rules":["(root) NOPASSWD: /usr/bin/x"],"defaults":[],"docker":true,"reasons":[]}`)
	same(t, SudoRules{State: SudoNew, List: mark, Rules: none, Defaults: none, Docker: true, Reasons: none},
		`{"state":"new","list":"`+mark+`","rules":[],"defaults":[],"docker":true,"reasons":[]}`)
	for name, reply := range map[string]SudoRules{
		"new with no rules":       {State: SudoNew, List: mark, Rules: none, Defaults: none, Reasons: none},
		"new with no mark":        {State: SudoNew, Rules: []string{"x"}, Defaults: none, Reasons: none},
		"refused with a mark":     {State: SudoRefused, List: mark, Rules: none, Defaults: none, Reasons: []string{"wide"}},
		"refused without a cause": {State: SudoRefused, Rules: none, Defaults: none, Reasons: none},
		"none with docker":        {State: SudoNone, Rules: none, Defaults: none, Reasons: none, Docker: true},
		"a rule on two lines":     {State: SudoNew, List: mark, Rules: []string{"x\ny"}, Defaults: none, Reasons: none},
		"no list of rules":        {State: SudoNone, Defaults: none, Reasons: none},
		"another state":           {State: "fine", Rules: none, Defaults: none, Reasons: none},
	} {
		if err := Write(&bytes.Buffer{}, reply); err == nil {
			t.Errorf("%s was written", name)
		}
	}
}

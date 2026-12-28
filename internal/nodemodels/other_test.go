package nodemodels

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
)

const otherList = `{"object":"list","data":[
	{"id":"llama-server","object":"model","owned_by":"llamacpp","architecture":{"input_modalities":["text","image"],"output_modalities":["text"]},"meta":{"n_ctx":40960,"n_ctx_train":131072}},
	{"id":"router-loaded","status":{"value":"loaded","args":["llama-server"]},"context_length":65536,"architecture":{"input_modalities":["text"],"output_modalities":["text"]},"meta":null},
	{"id":"router-resting","status":{"value":"unloaded"},"context_length":131072},
	{"id":"vllm","owned_by":"vllm","max_model_len":48000},
	{"id":"jan-local","object":"model","created":1,"owned_by":"llama.cpp"},
	{"id":"odd","status":"ready","meta":[],"context_length":"large","max_model_len":-1,"architecture":7},
	{"id":"unclear-length","context_length":200000},
	{"id":"half-there","status":{"value":"incomplete"}},
	{"id":"arriving","status":{"value":"downloading"}},
	{"id":"speech","architecture":{"output_modalities":["audio"]}},
	{"id":"far-away","owned_by":"remote"},
	{"id":"both","owned_by":"llama.cpp"},{"id":"both","owned_by":"remote"},
	{"id":"big:cloud"},{"id":"renamed","remote_host":"https://models.example"},
	{"id":7},{}]}`

func otherRig(t *testing.T, stated Stated) (*fakeProgram, *rig) {
	t.Helper()
	f := startFake(t)
	f.on("GET /v1/models", say(200, "application/json", otherList))
	key, err := ParseKey(testKey)
	if err != nil {
		t.Fatal(err)
	}
	return f, newRig(t, Declared{Program: Other, Address: f.address(), Key: key, Stated: stated}, quickLimits())
}

func TestAnotherProgramsListHasOnlyTheFactsItGives(t *testing.T) {
	_, r := otherRig(t, Stated{})
	want := `{"program":"other","models":[` + strings.Join([]string{
		`{"id":"llama-server","name":"llama-server","context":40960,"context_max":131072,"tools":null,"images":true}`,
		`{"id":"router-loaded","name":"router-loaded","context":65536,"context_max":null,"tools":null,"images":false}`,
		`{"id":"router-resting","name":"router-resting","context":null,"context_max":131072,"tools":null,"images":null}`,
		`{"id":"vllm","name":"vllm","context":48000,"context_max":null,"tools":null,"images":null}`,
		`{"id":"jan-local","name":"jan-local","context":null,"context_max":null,"tools":null,"images":null}`,
		`{"id":"odd","name":"odd","context":null,"context_max":null,"tools":null,"images":null}`,
		`{"id":"unclear-length","name":"unclear-length","context":null,"context_max":200000,"tools":null,"images":null}`,
	}, ",") + "]}\n"
	if g := r.list(); g.status != 200 || g.body != want {
		t.Fatalf("%d %s", g.status, g.body)
	}
	list, err := clientOf(t, r.srv.URL, ClientLimits).List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range list.Models {
		if m.ToolsOff() == ToolsOn {
			t.Errorf("%s has tools nobody stated", m.ID)
		}
	}
}

func TestWhatThePersonStatesFillsOnlyWhatTheProgramLeavesOut(t *testing.T) {
	_, r := otherRig(t, Stated{Context: 150_000, Tools: true, Images: true})
	list, err := clientOf(t, r.srv.URL, ClientLimits).List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]struct {
		context int64
		images  bool
	}{"llama-server": {40_960, true}, "router-loaded": {65_536, false}, "router-resting": {131_072, true}, "vllm": {48_000, true}, "jan-local": {150_000, true}, "odd": {150_000, true}, "unclear-length": {150_000, true}}
	for _, m := range list.Models {
		w := want[m.ID]
		if m.Context == nil || *m.Context != w.context || m.Images == nil || *m.Images != w.images || m.ToolsOff() != ToolsOn {
			t.Errorf("%s: %+v", m.ID, m)
		}
	}
	if len(list.Models) != len(want) {
		t.Errorf("%d models", len(list.Models))
	}
	_, r = otherRig(t, Stated{Context: MinToolContext - 1, Tools: true})
	if list, err = clientOf(t, r.srv.URL, ClientLimits).List(t.Context()); err != nil || list.Models[4].ToolsOff() != ToolsContextSmall {
		t.Errorf("a small context as stated: %+v %v", list.Models[4], err)
	}
}

func TestStatementsAreForAnotherProgramOnly(t *testing.T) {
	address := Ollama.DefaultAddress()
	for _, stated := range []Stated{{Context: 1}, {Tools: true}, {Images: true}} {
		if !(Declared{Program: Other, Address: address, Stated: stated}).valid() {
			t.Errorf("%+v is refused", stated)
		}
		for _, p := range []Program{Ollama, LMStudio} {
			if (Declared{Program: p, Address: address, Stated: stated}).valid() {
				t.Errorf("%s takes %+v", p, stated)
			}
		}
	}
	for _, size := range []int64{-1, 1<<40 + 1} {
		if (Stated{Context: size}).Fits(Other) {
			t.Errorf("a context of %d is accepted", size)
		}
	}
	if Other.DefaultAddress().IsValid() {
		t.Error("another program has a usual address")
	}
}

func TestAnotherProgramIsAskedTheTwoPathsOnlyWithItsKey(t *testing.T) {
	f, r := otherRig(t, Stated{})
	hi := strings.Replace(hello, "llama3.2:latest", "vllm", 1)
	if g := r.list(); g.status != 200 {
		t.Fatalf("%+v", g)
	}
	if g := r.chat(hi); g.status != 200 || !strings.HasSuffix(g.body, "data: [DONE]\n\n") {
		t.Fatalf("%+v", g)
	}
	for _, id := range []string{"far-away", "both", "big:cloud", "renamed", "half-there", "arriving", "speech", "not-there"} {
		r.refuses(id, r.chat(strings.Replace(hello, "llama3.2:latest", id, 1)), 404, "model_unknown")
	}
	chats := 0
	for _, call := range f.saw() {
		asked := call.method + " " + call.path
		if !slices.Contains([]string{"GET /v1/models", "POST /v1/chat/completions"}, asked) || call.query != "" || call.header.Get("Authorization") != "Bearer "+testKey {
			t.Errorf("the program was asked %s?%s with %v", asked, call.query, call.header)
		}
		if call.path == chatPath {
			chats++
		}
	}
	if chats != 1 {
		t.Errorf("%d calls for one allowed model", chats)
	}
	if strings.Contains(r.log.String(), testKey) {
		t.Error("the key is in the log")
	}
}

func TestAnotherProgramsFailuresAreClosedCodes(t *testing.T) {
	f, r := otherRig(t, Stated{})
	for name, tc := range map[string]struct {
		reply  http.HandlerFunc
		status int
		code   string
	}{
		"no such path": {http.NotFound, 502, "program_reply"},
		"no list":      {say(200, "application/json", `{"models":[]}`), 502, "program_reply"},
		"no JSON":      {say(200, "text/html", `<html>private words</html>`), 502, "program_reply"},
		"loading":      {say(503, "application/json", `{"error":"private words"}`), 502, "program_failed"},
		"a key":        {say(401, "application/json", `{}`), 502, "program_key"},
		"a redirect": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://192.0.2.1/v1/models", http.StatusTemporaryRedirect)
		}, 502, "program_redirect"},
	} {
		f.on("GET /v1/models", tc.reply)
		g := r.list()
		r.refuses(name, g, tc.status, tc.code)
		if strings.Contains(g.body, "private") {
			t.Errorf("%s: the program's words are sent on: %s", name, g.body)
		}
	}
}

type listOfAnOlderServer struct {
	Program string `json:"program"`
	Models  []struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Context    *int64 `json:"context"`
		ContextMax *int64 `json:"context_max"`
		Tools      *bool  `json:"tools"`
		Images     *bool  `json:"images"`
	} `json:"models"`
}

func TestAnOlderServerReadsTheTwoKnownProgramsAndRefusesTheThird(t *testing.T) {
	older := func(body string) error {
		var list listOfAnOlderServer
		if err := cliworker.DecodeStrict(strings.NewReader(body), listReplyLimit, &list); err != nil {
			return err
		}
		if list.Program != "ollama" && list.Program != "lmstudio" {
			return errors.New("another program")
		}
		return nil
	}
	_, ollama := ollamaRig(t)
	_, studio := studioRig(t)
	for _, r := range []*rig{ollama, studio} {
		if err := older(r.list().body); err != nil {
			t.Error(err)
		}
	}
	_, other := otherRig(t, Stated{Context: 40_000, Tools: true})
	if err := older(other.list().body); err == nil || err.Error() != "another program" {
		t.Errorf("an older server reads the third program as %v", err)
	}
}

func TestLoadingAModelSendsOneWordForOneToken(t *testing.T) {
	f, r := otherRig(t, Stated{})
	chat, err := LoadChat("vllm")
	if err != nil {
		t.Fatal(err)
	}
	f.chats(stream(word("x"), `data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`, "data: [DONE]"))
	if _, err := collect(t.Context(), clientOf(t, r.srv.URL, ClientLimits), chat); err != nil {
		t.Fatal(err)
	}
	calls := f.saw()
	if got, want := calls[len(calls)-1].body, `{"model":"vllm","messages":[{"role":"user","content":"hi"}],"stream":true,"max_tokens":1}`; got != want {
		t.Errorf("the program was sent %s", got)
	}
	if _, err := LoadChat("a b"); err == nil {
		t.Error("a name no model has is accepted")
	}
}

package nodemodels

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/ownport"
)

func listed(t *testing.T, g got) List {
	t.Helper()
	var list List
	if g.err != nil || g.status != 200 || json.Unmarshal([]byte(g.body), &list) != nil {
		t.Fatalf("%d %q %v", g.status, g.body, g.err)
	}
	return list
}

func TestOnlyALoopbackAddressInNumbersCanBeDeclared(t *testing.T) {
	for _, good := range []string{"127.0.0.1:11434", "[::1]:1234", "127.0.0.1:1"} {
		if got, err := ParseAddress(good); err != nil || got.String() != good {
			t.Errorf("%s: %v %v", good, got, err)
		}
	}
	for _, bad := range []string{
		"", "127.0.0.1", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:011434", "127.0.0.2:11434", "0.0.0.0:11434", "[::]:11434", "10.0.0.1:11434", "192.0.2.1:80",
		"localhost:11434", "ollama.example:11434", "http://127.0.0.1:11434", "127.0.0.1:11434/", "127.0.0.1:11434/api", "user@127.0.0.1:11434",
		"[::ffff:127.0.0.1]:11434", "[::1%lo]:11434", "[0:0:0:0:0:0:0:1]:11434", " 127.0.0.1:11434", "127.1:11434", "2130706433:11434",
	} {
		if got, err := ParseAddress(bad); err == nil {
			t.Errorf("%q is accepted as %v", bad, got)
		}
	}
}

func TestADeclaredAddressThatIsNotLoopbackIsNeverDialled(t *testing.T) {
	f := startFake(t)
	for _, address := range []string{"127.0.0.2", "0.0.0.0", "192.0.2.1", "::"} {
		r := newRig(t, Declared{Program: Ollama, Address: netip.AddrPortFrom(netip.MustParseAddr(address), f.address().Port())}, quickLimits())
		r.refuses(address, r.list(), 403, "model_off")
		r.refuses(address, r.chat(hello), 403, "model_off")
	}
	if calls := f.saw(); len(calls) != 0 {
		t.Fatalf("the program was asked %v", calls)
	}
}

func TestOnlyTheDeclaredPortIsDialledWhateverTheProxySays(t *testing.T) {
	other := startFake(t)
	for _, name := range []string{"HTTP_PROXY", "http_proxy", "ALL_PROXY", "HTTPS_PROXY"} {
		t.Setenv(name, other.URL)
	}
	f, r := ollamaRig(t)
	listed(t, r.list())
	if g := r.chat(hello); g.status != 200 || g.err != nil {
		t.Fatalf("%+v", g)
	}
	if calls := other.saw(); len(calls) != 0 {
		t.Fatalf("a listener on another port saw %v", calls)
	}
	for _, call := range f.saw() {
		if call.host != f.address().String() {
			t.Errorf("the program saw the host %q", call.host)
		}
	}
	free, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	empty := netip.MustParseAddrPort(free.Addr().String())
	_ = free.Close()
	r.change(func() { r.declared.Address = empty })
	r.refuses("nothing listens", r.chat(hello), 502, "program_unreachable")
}

func TestTheNodesOwnPortsAreNeverAsked(t *testing.T) {
	own, err := ownport.Listen(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeProgram{Server: httptest.NewUnstartedServer(nil), replies: map[string]http.HandlerFunc{}}
	_ = f.Listener.Close()
	f.Listener, f.Config.Handler = own, f
	f.Start()
	defer f.Close()
	r := newRig(t, Declared{Program: Ollama, Address: netip.MustParseAddrPort(own.Addr().String())}, quickLimits())
	r.refuses("list", r.list(), 403, "model_address")
	r.refuses("chat", r.chat(hello), 403, "model_address")
	if calls := f.saw(); len(calls) != 0 {
		t.Fatalf("the node's own port was asked %v", calls)
	}
}

func TestOllamasListHasItsLocalChatModelsAndTheirFactsOnly(t *testing.T) {
	_, r := ollamaRig(t)
	g := r.list()
	want := `{"program":"ollama","models":[{"id":"llama3.2:latest","name":"llama3.2:latest","context":8192,"context_max":131072,"tools":true,"images":false}]}` + "\n"
	if g.status != 200 || g.body != want {
		t.Fatalf("%d %s", g.status, g.body)
	}
}

func TestLMStudiosListHasItsChatModelsAndTheSmallestContextInUse(t *testing.T) {
	f, r := studioRig(t)
	want := `{"program":"lmstudio","models":[` +
		`{"id":"qwen","name":"Qwen 3","context":8192,"context_max":131072,"tools":true,"images":false},` +
		`{"id":"plain","name":"Plain","context":null,"context_max":4096,"tools":null,"images":null}]}` + "\n"
	if g := r.list(); g.status != 200 || g.body != want {
		t.Fatalf("%d %s", g.status, g.body)
	}
	f.on("GET /api/v1/models", http.NotFound)
	f.on("GET /v1/models", say(200, "application/json", `{"data":[{"id":"qwen"},{"id":"text-embedding-x"}]}`))
	want = `{"program":"lmstudio","models":[{"id":"qwen","name":"qwen","context":null,"context_max":null,"tools":null,"images":null}]}` + "\n"
	if g := r.list(); g.status != 200 || g.body != want {
		t.Fatalf("an older LM Studio: %d %s", g.status, g.body)
	}
}

func TestACloudModelIsNeitherListedNorCalled(t *testing.T) {
	f, r := ollamaRig(t)
	for _, name := range []string{"big:cloud", "big:120b-Cloud", "renamed:latest", "quiet:latest", "embedder:latest", "not-there"} {
		r.refuses(name, r.chat(strings.Replace(hello, "llama3.2:latest", name, 1)), 404, "model_unknown")
	}
	for _, call := range f.saw() {
		if call.path == chatPath {
			t.Fatalf("the program was asked to answer: %+v", call)
		}
	}
}

func TestAModelThatCannotBeCheckedForACloudIsNotCalled(t *testing.T) {
	f, r := ollamaRig(t)
	for name, tc := range map[string]struct {
		reply  http.HandlerFunc
		status int
		code   string
	}{
		"404":      {http.NotFound, 404, "model_unknown"},
		"500":      {say(500, "text/plain", "no"), 502, "program_failed"},
		"not JSON": {say(200, "application/json", "no"), 502, "program_reply"},
	} {
		f.on("POST /api/show", tc.reply)
		r.refuses(name, r.chat(hello), tc.status, tc.code)
	}
	for _, call := range f.saw() {
		if call.path == chatPath {
			t.Fatalf("the program was asked to answer: %+v", call)
		}
	}
}

func TestAListKeepsAHundredModelsAndNoStrangeName(t *testing.T) {
	f, r := studioRig(t)
	entries := []string{`{"type":"llm","key":"with space"}`, `{"type":"llm","key":""}`, `{"type":"llm","key":"` + strings.Repeat("a", maxModelName+1) + `"}`, `{"type":"llm","key":"new\nline"}`}
	entries = append(entries, `{"type":"llm","key":"m0","display_name":"two\nlines"}`, `{"type":"llm","key":"m0"}`)
	for i := 1; i < 150; i++ {
		entries = append(entries, fmt.Sprintf(`{"type":"llm","key":"m%d"}`, i))
	}
	f.on("GET /api/v1/models", say(200, "application/json", `{"models":[`+strings.Join(entries, ",")+`]}`))
	list := listed(t, r.list())
	if len(list.Models) != maxModels || list.Models[0].ID != "m0" || list.Models[0].Name != "m0" || list.Models[1].ID != "m1" {
		t.Fatalf("%d models, the first %+v", len(list.Models), list.Models[0])
	}
}

func TestAListThatIsTooLargeOrNotJSONIsRefused(t *testing.T) {
	f, r := ollamaRig(t)
	for name, tc := range map[string]struct {
		reply http.HandlerFunc
		code  string
	}{
		"too large": {say(200, "application/json", `{"models":[],"x":"`+strings.Repeat("a", metadataLimit)+`"}`), "program_too_large"},
		"not JSON":  {say(200, "text/html", `<html>`), "program_reply"},
		"missing":   {http.NotFound, "program_reply"},
		"failing":   {say(500, "text/plain", "broken"), "program_failed"},
	} {
		f.on("GET /api/tags", tc.reply)
		r.refuses(name, r.list(), 502, tc.code)
		r.refuses(name, r.chat(hello), 502, tc.code)
	}
}

func TestARedirectIsNeverFollowed(t *testing.T) {
	other := startFake(t)
	for _, status := range []int{301, 302, 303, 307, 308} {
		f, r := ollamaRig(t)
		for _, target := range []string{f.URL + "/api/pull", "/api/pull", other.URL + "/v1/chat/completions", "http://192.0.2.1/"} {
			redirect := func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", target)
				w.WriteHeader(status)
			}
			f.chats(redirect)
			r.refuses(target, r.chat(hello), 502, "program_redirect")
			f.on("GET /api/tags", redirect)
			r.refuses(target, r.list(), 502, "program_redirect")
			f.on("GET /api/tags", say(200, "application/json", tagsReply))
		}
		onlyKnownPaths(t, f)
	}
	if calls := other.saw(); len(calls) != 0 {
		t.Fatalf("the target of a redirect saw %v", calls)
	}
}

func onlyKnownPaths(t *testing.T, f *fakeProgram) {
	t.Helper()
	known := map[string]bool{"GET /api/tags": true, "GET /api/ps": true, "POST /api/show": true, "GET /api/v1/models": true, "GET /v1/models": true, "POST /v1/chat/completions": true}
	for _, call := range f.saw() {
		if !known[call.method+" "+call.path] || call.query != "" {
			t.Errorf("the program was asked %s %s?%s", call.method, call.path, call.query)
		}
	}
}

func TestNoOtherPathOfTheProgramCanBeReached(t *testing.T) {
	for _, start := range []func(*testing.T) (*fakeProgram, *rig){ollamaRig, studioRig} {
		f, r := start(t)
		for _, path := range []string{
			"api/pull", "api/push", "api/create", "api/copy", "api/delete", "api/generate", "api/chat", "api/embed", "api/blobs/sha256:0", "api/tags", "api/show", "v1/responses", "v1/embeddings", "v1/models",
			"v1/chat/completions", "api/v1/chat", "api/v1/models/load", "api/v1/models/unload", "api/v1/models/download",
		} {
			for _, prefix := range []string{"/", "/models/", "/models/users/7/", "/models/users/7/chat/", "/models/users/7/chat/../../../../", "/models/users/7/chat%2F..%2F", "/models/users/7/chat?path=/", "//"} {
				for _, form := range []string{path, strings.ReplaceAll(path, "/", "%2F"), strings.ReplaceAll(path, "/", "%2f..%2f")} {
					for _, method := range []string{"GET", "POST", "DELETE", "PUT", "HEAD"} {
						if g := r.do(method, prefix+form, hello); g.err == nil && g.status == 200 {
							t.Errorf("%s %s%s answers %q", method, prefix, form, g.body)
						}
					}
				}
			}
		}
		if calls := f.saw(); len(calls) != 0 {
			t.Fatalf("the program was asked %v", calls)
		}
	}
}

func TestTheProgramGetsAFixedSetOfHeadersAndTheRequestRebuilt(t *testing.T) {
	f, r := studioRig(t)
	body := strings.Replace(hello, "llama3.2:latest", "qwen", 1)
	g := r.with("POST", "/models/users/7/chat", body, http.Header{
		"Authorization": {"Bearer from-the-server"}, "Cookie": {"a=b"}, "X-Forwarded-Host": {"192.0.2.1"}, "X-Address": {"192.0.2.1:80"}, "Origin": {"https://page.example"},
	})
	if g.status != 200 || g.err != nil {
		t.Fatalf("%+v", g)
	}
	calls := f.saw()
	last := calls[len(calls)-1]
	want := http.Header{
		"Accept": {"text/event-stream"}, "Authorization": {"Bearer " + testKey}, "Connection": {"close"}, "Content-Length": last.header["Content-Length"],
		"Content-Type": {"application/json"}, "User-Agent": {"taskto-node"},
	}
	if !reflect.DeepEqual(last.header, want) {
		t.Errorf("the program saw the headers %v", last.header)
	}
	if last.body != `{"model":"qwen","messages":[{"role":"user","content":"hi"}],"stream":true}` {
		t.Errorf("the program saw %s", last.body)
	}
	onlyKnownPaths(t, f)
}

func TestTheKeyGoesToTheProgramOnly(t *testing.T) {
	f, r := studioRig(t)
	chat := strings.Replace(hello, "llama3.2:latest", "qwen", 1)
	var answers []string
	keep := func(g got) { answers = append(answers, g.body) }
	for _, status := range []int{400, 401, 403, 500} {
		f.chats(say(status, "text/plain", "you sent "+testKey))
		keep(r.chat(chat))
	}
	for _, event := range []string{`data: {"error":"you sent ` + testKey + `"}`, word(testKey), "data: " + testKey} {
		f.chats(stream(event, "data: [DONE]"))
		keep(r.chat(chat))
	}
	f.on("GET /api/v1/models", say(200, "application/json", `{"models":[{"type":"llm","key":"`+testKey+`"},{"type":"llm","key":"m","display_name":"`+testKey+`"}]}`))
	keep(r.list())
	f.on("GET /api/v1/models", say(500, "text/plain", strings.Repeat("a", loggedWords-10)+testKey))
	keep(r.list())
	r.mu.Lock()
	said := []string{r.log.String(), fmt.Sprintf("%v %+v %#v %s", r.declared, r.declared, r.declared, r.declared.Key)}
	r.mu.Unlock()
	for _, text := range append(said, answers...) {
		if strings.Contains(text, testKey) || strings.Contains(text, testKey[:10]) {
			t.Errorf("the key is in %q", text)
		}
	}
	if !strings.Contains(r.log.String(), "status=500") {
		t.Fatalf("the program's refusals are not in the log: %q", r.log)
	}
}
